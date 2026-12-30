<script lang="ts">
  import { onMount } from 'svelte';
  import { fetchEntities, fetchProSummary, type ProSummary } from '$lib/api';
  import Amount from '$lib/Amount.svelte';
  import Accounting from '$lib/components/Accounting.svelte';
  import { formatMoney, frDate } from '$lib/format';
  import { compareProvisions, provisionLabels, toPercent } from '$lib/fiscalite';

  let summary = $state<ProSummary | null>(null);
  let loading = $state(true);
  let loadError = $state<string | null>(null);
  let year = $state(new Date().getFullYear());

  const provisions = $derived([...(summary?.provisions ?? [])].sort(compareProvisions));
  const month = new Intl.DateTimeFormat('fr-FR', { month: 'short', year: 'numeric', timeZone: 'UTC' });
  const today = new Date().toLocaleDateString('sv-SE', { timeZone: 'Europe/Paris' });

  function euros(amount: string) {
    return formatMoney(amount, 'EUR');
  }

  let request = 0;
  async function load() {
    const current = ++request;
    loading = summary?.year !== year;
    loadError = null;
    const res = await fetchProSummary(year);
    if (current !== request) return false;
    if (res.ok) summary = res.data;
    else if (loading) loadError = res.error;
    loading = false;
    return res.ok;
  }

  let company = $state('');
  onMount(() => {
    void load();
    void fetchEntities().then((res) => {
      if (res.ok) company = res.data.find((e) => e.slug === 'sasu')?.name.trim() ?? '';
    });
  });
</script>

{#snippet figure(metric: string, estimate: string, suffix = '')}
  {@const snapshot = summary?.accounting}
  {@const value = snapshot?.extracted_at.startsWith(String(summary?.year) + '-')
    ? summary?.ecarts.find((row) => row.metric === metric)?.accounting : undefined}
  <span class="readout-value"><Amount value={euros(value ?? estimate)} />{suffix}</span>
  {#if value != null && snapshot}
    <span class="readout-note">chiffres du comptable du {frDate(snapshot.extracted_at)}</span>
    <span class="readout-note">estimation FireBudget : <Amount value={euros(estimate)} />{suffix}</span>
  {/if}
{/snippet}

<svelte:head>
  <title>Pro | FireBudget</title>
</svelte:head>

<div class="tabs-row">
  <h1 style="margin: 0">Pro{company ? ` (${company})` : ''}</h1>
  <label class="year-select">
    Année
    <input type="number" bind:value={year} onchange={load} />
  </label>
</div>

{#if loading}
  <p class="loading-note">Chargement…</p>
{:else if loadError}
  <div class="banner error">{loadError}</div>
{:else if summary}
  <div class="fms-grid pro-grid">
    <div class="readout-stack">
      <div class="readout">
        <span class="readout-label">Chiffre d’affaires (CA) {summary.year}</span>
        {@render figure('ca_ht', summary.revenue_ca_ht, ' HT')}
        <span class="readout-note"><Amount value={euros(summary.revenue_ca_ttc)} /> TTC</span>
        <span class="readout-note">TVA {toPercent(summary.vat_rate).replace('.', ',')} % (taxe sur la valeur ajoutée)</span>
        <span class="readout-note">HT (hors taxes), TTC (toutes taxes comprises)</span>
      </div>
      <div class="readout">
        <span class="readout-label">Trésorerie Swan actuelle</span>
        <span class="readout-value"><Amount value={euros(summary.swan_treasury)} /></span>
      </div>
      <div class="readout">
        <span class="readout-label">Rémunérations versées {summary.year}</span>
        <span class="readout-value"><Amount value={euros(summary.remunerations)} /></span>
      </div>
      <div class="readout">
        <span class="readout-label">BNC (bénéfices non commerciaux) {summary.year}</span>
        {@render figure('bnc', summary.remuneration_bnc)}
      </div>
      <div class="readout">
        <span class="readout-label">Indemnités kilométriques {summary.year}</span>
        {@render figure('ik', summary.remuneration_ik)}
      </div>
      <div class="readout">
        <span class="readout-label">Frais professionnels {summary.year}</span>
        <span class="readout-value"><Amount value={euros(summary.expenses_pro)} /></span>
      </div>
      <div class="banner notice">{summary.estimation_notice.replace(' — ', ', ')}</div>
    </div>

    <section class="instr">
      <h2>Provisions fiscales {summary.year}</h2>
      <p>Régime {summary.tax_regime === 'ir' ? 'IR (impôt sur le revenu)' : 'IS (impôt sur les sociétés)'}</p>
      {#if !provisions.length}
        <p class="placeholder-note">Aucune provision pour cette année.</p>
      {:else}
        <div class="scroll">
          <table class="data-table">
            <thead>
              <tr>
                <th>Période</th>
                <th>Nature</th>
                <th class="num">Montant</th>
                <th>Échéance</th>
                <th>Statut</th>
              </tr>
            </thead>
            <tbody>
              {#each provisions as p (p.id)}
                {@const due = p.due_date.slice(0, 10)}
                <tr>
                  <td class="mono">{p.kind === 'vat' ? month.format(new Date(p.period_start.slice(0, 10))) : p.period_start.slice(0, 4)}</td>
                  <td>{provisionLabels[p.kind]}</td>
                  <td class="num"><Amount value={euros(p.amount)} /></td>
                  <td class="mono">{frDate(due)}</td>
                  <td>
                    {#if p.status === 'paid'}
                      payée{p.paid_at ? ' le ' + frDate(p.paid_at.slice(0, 10)).slice(0, 5) : ''}
                      {#if p.paid_amount != null}<Amount value={euros(p.paid_amount)} />{/if}
                    {:else}
                      ouverte
                      {#if due < today}<span class="status-badge degraded">en retard</span>{/if}
                    {/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        {#if provisions.some(p => p.kind === 'urssaf')}<p class="readout-note">L’URSSAF collecte les cotisations sociales.</p>{/if}
        {#if provisions.some(p => p.kind === 'cfe')}<p class="readout-note">La CFE est la cotisation foncière des entreprises.</p>{/if}
      {/if}
      <p class="readout-note">CSG signifie contribution sociale généralisée.</p>
    </section>
  </div>
  <Accounting {summary} reload={load} />
{/if}

<style>
  .scroll { overflow-x: auto; }

  /* Deux colonnes suffisent au poste Pro : cartouches | provisions. */
  .pro-grid {
    grid-template-columns: 280px minmax(0, 1fr);
  }

  .year-select {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    font-size: 0.78125rem;
    color: var(--panel-ink-2);
  }

  .year-select input {
    width: 6rem;
  }

  @media (max-width: 880px) {
    .pro-grid {
      grid-template-columns: minmax(0, 1fr);
    }
  }
</style>
