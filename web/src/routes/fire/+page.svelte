<script lang="ts">
  // « /fire » = LE NAVIGATION DISPLAY — la route vers le waypoint LIBERTÉ.
  // Les scénarios sont des PLANS DE VOL commutables (FPL1, FPL2…) : le plan
  // affiché est solide magenta, les autres divergent en pointillé éteint
  // avec leur propre ETA. Distance restante en années ET en euros, date
  // d'atteinte, projections honnêtes conservées (rampe magenta ordinale
  // validée dataviz). L'éditeur de plan est un tiroir latéral.
  import { onMount } from 'svelte';
  import {
    fetchFireScenarios,
    fetchFireProjection,
    createFireScenario,
    updateFireScenario,
    deleteFireScenario,
    type FireScenario,
    type FireScenarioDraft,
    type ProjectionResponse
  } from '$lib/api';
  import LineChart, { type LineSeries } from '$lib/charts/LineChart.svelte';
  import Gauge from '$lib/charts/Gauge.svelte';
  import Amount from '$lib/Amount.svelte';
  import Drawer from '$lib/cockpit/Drawer.svelte';
  import NavDisplay, { type NDAlternate } from '$lib/cockpit/NavDisplay.svelte';
  import { formatEUR, plural } from '$lib/format';

  let scenarios = $state<FireScenario[]>([]);
  let projections = $state<Map<string, ProjectionResponse>>(new Map());
  let loading = $state(true);
  let loadError = $state<string | null>(null);

  /** Le plan AFFICHÉ (commutation locale FPL) — indépendant du plan par
   * défaut (is_default, persisté côté serveur via l'éditeur). */
  let selectedId = $state<string | null>(null);

  const emptyDraft = (): FireScenarioDraft => ({
    name: '',
    is_default: false,
    annual_expenses: '30000',
    withdrawal_rate: '0.04',
    expected_return: '0.05',
    inflation: '0.02'
  });
  let formOpen = $state(false);
  let editingId = $state<string | null>(null);
  let draft = $state<FireScenarioDraft>(emptyDraft());
  let saving = $state(false);
  let formError = $state<string | null>(null);
  let confirmDelete = $state(false);

  function formatDate(iso?: string): string {
    if (!iso) return '—';
    return new Date(iso).toLocaleDateString('fr-FR');
  }

  /** etaLabel : « mars 2034 » — le mois suffit à une échéance à des années. */
  function etaLabel(iso?: string | null): string | null {
    if (!iso) return null;
    return new Date(iso + 'T00:00:00').toLocaleDateString('fr-FR', {
      month: 'short',
      year: 'numeric'
    });
  }

  async function loadAll() {
    loading = true;
    loadError = null;
    const scRes = await fetchFireScenarios();
    if (!scRes.ok) {
      loadError = scRes.error;
      loading = false;
      return;
    }
    scenarios = scRes.data;

    const entries = await Promise.all(
      scenarios.map(async (sc) => {
        const res = await fetchFireProjection(sc.id);
        return [sc.id, res] as const;
      })
    );
    const map = new Map<string, ProjectionResponse>();
    for (const [id, res] of entries) {
      if (res.ok) map.set(id, res.data);
    }
    projections = map;
    // Le plan affiché par défaut = le plan par défaut, sinon le premier.
    if (!selectedId || !scenarios.some((s) => s.id === selectedId)) {
      selectedId = (scenarios.find((s) => s.is_default) ?? scenarios[0])?.id ?? null;
    }
    loading = false;
  }

  onMount(loadAll);

  const selected = $derived(scenarios.find((s) => s.id === selectedId) ?? null);
  const selectedProjection = $derived(selectedId ? projections.get(selectedId) : undefined);

  const alternates = $derived.by((): NDAlternate[] =>
    scenarios
      .filter((sc) => sc.id !== selectedId && projections.has(sc.id))
      .map((sc) => {
        const reached = projections.get(sc.id)!.reached_date ?? null;
        return {
          id: sc.id,
          name: sc.name,
          etaLabel: etaLabel(reached) ?? '> 30 ans',
          reached: Boolean(reached)
        };
      })
  );

  /** Distance restante : années (relatif, visible sous occultation). */
  const distanceYears = $derived.by(() => {
    const reached = selectedProjection?.reached_date;
    if (!reached) return null;
    const years = (new Date(reached + 'T00:00:00').getTime() - Date.now()) / (1000 * 60 * 60 * 24 * 365.25);
    if (years <= 0) return 'objectif atteint';
    return `${years.toLocaleString('fr-FR', { maximumFractionDigits: 1, minimumFractionDigits: 1 })} ans`;
  });

  /** Distance restante : euros (nombre FIRE − capital actuel, plancher 0). */
  const remainingEUR = $derived.by(() => {
    if (!selectedProjection) return null;
    const fn = parseFloat(selectedProjection.fire_number);
    const cc = parseFloat(selectedProjection.current_capital);
    if (Number.isNaN(fn) || Number.isNaN(cc)) return null;
    return Math.max(0, fn - cc);
  });

  // Projections de capital : le plan affiché en magenta plein, les autres
  // en rampe magenta éteinte, pointillés (rampe ordinale validée dataviz).
  const planRamp = ['var(--plan-1)', 'var(--plan-3)', 'var(--plan-4)'];

  const projectionSeries = $derived.by((): { series: LineSeries[]; colors: string[] } => {
    const series: LineSeries[] = [];
    const colors: string[] = [];
    const ordered = [
      ...scenarios.filter((s) => s.id === selectedId),
      ...scenarios.filter((s) => s.id !== selectedId)
    ];
    let alt = 0;
    for (const sc of ordered) {
      const proj = projections.get(sc.id);
      if (!proj) continue;
      const isSel = sc.id === selectedId;
      series.push({
        label: sc.name,
        points: proj.years.map((y) => ({ x: y.year, y: parseFloat(y.capital) })),
        dashed: !isSel
      });
      colors.push(isSel ? 'var(--plan-2)' : planRamp[Math.min(alt++, planRamp.length - 1)]);
    }
    return { series, colors };
  });

  function openNewForm() {
    editingId = null;
    draft = emptyDraft();
    formError = null;
    confirmDelete = false;
    formOpen = true;
  }
  function openEditForm(sc: FireScenario) {
    editingId = sc.id;
    draft = {
      name: sc.name,
      is_default: sc.is_default,
      annual_expenses: sc.annual_expenses,
      withdrawal_rate: sc.withdrawal_rate,
      expected_return: sc.expected_return,
      inflation: sc.inflation,
      monthly_savings_override: sc.monthly_savings_override
    };
    formError = null;
    confirmDelete = false;
    formOpen = true;
  }

  async function saveForm() {
    if (!draft.name.trim()) {
      formError = 'Nom requis';
      return;
    }
    saving = true;
    formError = null;
    const payload: FireScenarioDraft = {
      ...draft,
      monthly_savings_override: draft.monthly_savings_override?.trim() || undefined
    };
    const res = editingId ? await updateFireScenario(editingId, payload) : await createFireScenario(payload);
    saving = false;
    if (res.ok) {
      formOpen = false;
      if (!editingId) selectedId = res.data.id;
      await loadAll();
    } else {
      formError = res.error;
    }
  }

  async function deleteNow() {
    if (!editingId) return;
    const res = await deleteFireScenario(editingId);
    if (res.ok) {
      formOpen = false;
      if (selectedId === editingId) selectedId = null;
      await loadAll();
    } else {
      formError = res.error;
    }
  }
</script>

<svelte:head>
  <title>FIRE — FireBudget</title>
</svelte:head>

<h1>FIRE — la route vers l’indépendance</h1>

{#if loading}
  <p class="loading-note">Initialisation de l’instrument…</p>
{:else if loadError}
  <div class="banner error">{loadError}</div>
{:else if scenarios.length === 0}
  <!-- État vide = le cadre du ND, route fantôme en pointillé : l'instrument
       attend son plan, il n'est pas éteint (revue Cockpit). -->
  <section class="instr nd-empty" aria-label="Aucun plan de vol">
    <svg viewBox="0 0 700 300" class="nd-empty-svg" aria-hidden="true">
      <path d="M 133 254 A 250 250 0 0 1 567 254" class="nde-arc" />
      <line x1="350" y1="270" x2="350" y2="80" class="nde-route" />
      <path
        d="M 350 47 L 353.5 54.5 L 361 58 L 353.5 61.5 L 350 69 L 346.5 61.5 L 339 58 L 346.5 54.5 Z"
        class="nde-wp"
      />
      <path d="M 350 261 L 358 278 L 350 273 L 342 278 Z" class="nde-ship" />
    </svg>
    <div class="nd-empty-text">
      <h2>Aucun plan de vol</h2>
      <p>
        Définir un premier plan (dépenses annuelles, taux de retrait, rendement) pour tracer la
        route et dater le waypoint LIBERTÉ.
      </p>
      <button onclick={openNewForm}>Entrer le plan</button>
    </div>
  </section>
{:else}
  <div class="nd-layout">
    <!-- L'instrument : la route. -->
    <section class="instr nd-instr" aria-label="Route vers l'indépendance financière">
      <div class="nd-head">
        <div class="fpl-tabs" role="group" aria-label="Plan de vol affiché">
          {#each scenarios as sc, i (sc.id)}
            <button
              type="button"
              class="tab"
              class:active={sc.id === selectedId}
              onclick={() => (selectedId = sc.id)}
            >
              FPL{i + 1} · {sc.name}
              {#if sc.is_default}<span class="visually-hidden">(plan par défaut)</span>{/if}
            </button>
          {/each}
        </div>
        <button type="button" class="btn-ghost btn-small" onclick={openNewForm}>Nouveau plan</button>
      </div>

      {#if selected && selectedProjection}
        <NavDisplay
          name={selected.name}
          etaLabel={etaLabel(selectedProjection.reached_date)}
          progression={selectedProjection.progression}
          {alternates}
        />
        <!-- Readouts d'instrument : distance restante (années ET euros), ETA. -->
        <dl class="nd-readouts">
          <div class="nd-readout">
            <dt class="placard">Restant</dt>
            <dd class="mono">
              {#if distanceYears}{distanceYears}{:else}> 30 ans{/if}
              {#if remainingEUR !== null}
                · <Amount value={formatEUR(remainingEUR)} />
              {/if}
            </dd>
          </div>
          <div class="nd-readout">
            <dt class="placard">Arrivée</dt>
            <dd class="mono">
              {selectedProjection.reached_date ? formatDate(selectedProjection.reached_date) : 'non atteinte sous 30 ans'}
            </dd>
          </div>
          <div class="nd-readout">
            <dt class="placard">Objectif</dt>
            <dd class="mono"><Amount value={formatEUR(selectedProjection.fire_number)} /></dd>
          </div>
          <div class="nd-readout">
            <dt class="placard">Capital liquide</dt>
            <dd class="mono"><Amount value={formatEUR(selectedProjection.current_capital)} /></dd>
          </div>
        </dl>
      {:else if selected}
        <p class="placeholder-note">Projection indisponible pour ce plan.</p>
      {/if}
    </section>

    <!-- Le poste : préparation du plan affiché. -->
    <aside class="instr nd-panel" aria-label="Paramètres du plan affiché">
      {#if selected}
        <h2>Plan « {selected.name} »</h2>
        {#if selected.is_default}
          <p><span class="status-badge ok">plan par défaut</span></p>
        {/if}
        {#if selectedProjection}
          <Gauge ratio={selectedProjection.progression} label="de l'objectif atteint" />
        {/if}
        <dl class="status-list nd-params">
          <dt>Dépenses/an</dt>
          <dd><Amount value={formatEUR(selected.annual_expenses)} /></dd>
          <dt>Taux de retrait</dt>
          <dd>{(parseFloat(selected.withdrawal_rate) * 100).toFixed(1).replace('.', ',')} %</dd>
          <dt>Rendement</dt>
          <dd>{(parseFloat(selected.expected_return) * 100).toFixed(1).replace('.', ',')} %</dd>
          <dt>Inflation</dt>
          <dd>{(parseFloat(selected.inflation) * 100).toFixed(1).replace('.', ',')} %</dd>
          <dt>Épargne mensuelle</dt>
          <dd>
            {#if selected.monthly_savings_override}
              <Amount value={formatEUR(selected.monthly_savings_override)} /> (forcée)
            {:else}
              moyenne 12 mois observée
            {/if}
          </dd>
        </dl>
        {#if selectedProjection && selectedProjection.savings_excluded_count > 0}
          <p class="placeholder-note">
            {plural(
              selectedProjection.savings_excluded_count,
              'transaction non convertie exclue',
              'transactions non converties exclues'
            )} du calcul de l'épargne mensuelle (devise sans taux de change).
          </p>
        {/if}
        <div class="form-row">
          <button class="btn-ghost" onclick={() => selected && openEditForm(selected)}>Modifier le plan</button>
        </div>
      {/if}
    </aside>
  </div>

  <section class="instr" aria-label="Projections de capital">
    <h2>Projections de capital — 30 ans</h2>
    {#if projectionSeries.series.length > 0}
      <!-- draw=false : le moment de /fire est le tracé de la route (ND). -->
      <LineChart
        series={projectionSeries.series}
        colors={projectionSeries.colors}
        formatY={(v) => formatEUR(v)}
        formatX={(v) => `+${v} ${v > 1 ? 'ans' : 'an'}`}
        draw={false}
      />
    {/if}
  </section>
{/if}

{#if formOpen}
  <Drawer title={editingId ? 'Modifier le plan de vol' : 'Nouveau plan de vol'} onclose={() => (formOpen = false)}>
    <label>
      Nom
      <input type="text" bind:value={draft.name} placeholder="ex. Optimiste" />
    </label>
    <label>
      Dépenses annuelles (€)
      <input type="text" bind:value={draft.annual_expenses} />
    </label>
    <label>
      Taux de retrait (ex. 0.04)
      <input type="text" bind:value={draft.withdrawal_rate} />
    </label>
    <label>
      Rendement attendu (ex. 0.05)
      <input type="text" bind:value={draft.expected_return} />
    </label>
    <label>
      Inflation (ex. 0.02)
      <input type="text" bind:value={draft.inflation} />
    </label>
    <label>
      Épargne mensuelle forcée (€, optionnel — sinon moyenne 12 mois observée)
      <input type="text" bind:value={draft.monthly_savings_override} placeholder="ex. 2000.00" />
    </label>
    <label>
      <input type="checkbox" bind:checked={draft.is_default} /> Plan par défaut
    </label>
    {#if formError}
      <p><span class="status-badge error">Erreur</span> {formError}</p>
    {/if}
    <div class="form-row">
      <button onclick={saveForm} disabled={saving || !draft.name.trim()}>
        {saving ? 'Enregistrement…' : 'Enregistrer'}
      </button>
      <button class="btn-ghost" onclick={() => (formOpen = false)}>Annuler</button>
    </div>
    {#if editingId}
      <div class="form-row">
        {#if confirmDelete}
          <span class="confirm-text">Supprimer ce plan de vol ?</span>
          <button class="btn-danger" onclick={deleteNow}>Confirmer</button>
          <button class="btn-ghost" onclick={() => (confirmDelete = false)}>Annuler</button>
        {:else}
          <button class="btn-danger-ghost" onclick={() => (confirmDelete = true)}>Supprimer le plan</button>
        {/if}
      </div>
    {/if}
  </Drawer>
{/if}

<style>
  .nd-layout {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 320px;
    gap: 0.9rem;
    align-items: stretch;
  }

  .nd-instr {
    display: flex;
    flex-direction: column;
  }

  .nd-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.5rem;
    margin-bottom: 0.4rem;
  }

  .fpl-tabs {
    display: flex;
    flex-wrap: wrap;
    gap: 0.3rem;
  }

  .nd-readouts {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem 2rem;
    margin: 0.6rem 0 0;
    padding-top: 0.7rem;
    border-top: 1px solid var(--hairline);
  }

  .nd-readout {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
  }

  .nd-readout dt {
    color: var(--ink-3);
  }

  .nd-readout dd {
    margin: 0;
    font-size: 0.9375rem;
    color: var(--ink);
  }

  .nd-params {
    margin-top: 0.8rem;
  }

  .nd-layout + :global(.instr) {
    margin-top: 0.9rem;
  }

  /* ------ État vide : le cadre ND, route fantôme ------ */
  .nd-empty {
    position: relative;
    min-height: 22rem;
    display: flex;
    align-items: center;
    justify-content: center;
    text-align: center;
  }

  .nd-empty-svg {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
  }

  .nde-arc {
    fill: none;
    stroke: var(--hairline-strong);
    stroke-width: 1;
  }

  /* La route fantôme : le plan n'existe pas encore — pointillé éteint. */
  .nde-route {
    stroke: var(--plan-4);
    stroke-width: 2;
    stroke-dasharray: 6 7;
    stroke-linecap: round;
  }

  .nde-wp {
    fill: none;
    stroke: var(--plan-3);
    stroke-width: 1.5;
  }

  .nde-ship {
    fill: var(--ink-3);
  }

  .nd-empty-text {
    position: relative;
    max-width: 46ch;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.55rem;
    padding: 1rem;
    background: color-mix(in srgb, var(--instr) 82%, transparent);
  }

  .nd-empty-text h2 {
    margin: 0;
    font-size: 0.9375rem;
    letter-spacing: 0.06em;
    color: var(--ink);
  }

  .nd-empty-text p {
    margin: 0 0 0.3rem;
    color: var(--ink-2);
  }

  @media (max-width: 1050px) {
    .nd-layout {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
