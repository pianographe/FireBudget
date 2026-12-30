<script lang="ts">
  // « /budget » = PAGE FMS dense : l'écran travaille en LARGEUR — cartouches
  // de chiffres-clés à gauche, visualisations au centre (mécanique honnête
  // intacte : barres de période avec fantôme, taux d'épargne clampé ±100 %),
  // top mouvements à droite. Le sélecteur de période est le sélecteur de
  // page FMS. Scroll minimal.
  import { onMount } from 'svelte';
  import {
    fetchTransactionStats,
    fetchSavingsRate,
    fetchTransactions,
    fetchCategories,
    type Category,
    type CategoryStat,
    type SavingsRatePoint,
    type Transaction
  } from '$lib/api';
  import { computePeriod, type Timeframe } from '$lib/periods';
  import BarChart, { type BarItem } from '$lib/charts/BarChart.svelte';
  import LineChart from '$lib/charts/LineChart.svelte';
  import Amount from '$lib/Amount.svelte';
  import { formatEUR, plural } from '$lib/format';

  let timeframe = $state<Timeframe>('month');
  let offset = $state(0);
  const period = $derived(computePeriod(timeframe, offset));

  /** entityFilter (2026-08-07, cause 3) : PERSO par défaut — la rémunération
   * dirigeant et les frais pro sortent du budget personnel par défaut (/pro
   * reste l'écran SASU dédié). Segmented Tous/Perso/Pro réutilisé tel quel
   * (même vocabulaire que /transactions et la répartition du patrimoine). */
  let entityFilter = $state<'all' | 'perso' | 'sasu'>('perso');

  let currentStats = $state<CategoryStat[]>([]);
  let previousStats = $state<CategoryStat[]>([]);
  let savingsError = $state(false);
  let savingsRate = $state<SavingsRatePoint[]>([]);
  let savingsExcludedCount = $state(0);
  /** statsExcludedCount (2026-08-07, cause 1) : transactions catégorisées de
   * devise non-EUR de la période COURANTE, exclues de currentStats — jamais
   * additionnées telles quelles comme si leur montant brut était en euros
   * (bug prod : dépenses nettes 12 mois glissants à 9 430 926 €). */
  let statsExcludedCount = $state(0);
  /** interEntityExcludedCount (2026-08-07, "rémunération gonfle le
   * consolidé") : transactions sur une catégorie inter_entity (remuneration/
   * remuneration-recue) neutralisées en scope "Tous" — la dépense SASU et le
   * revenu perso du MÊME flux (rémunération dirigeant) disparaissent
   * ensemble du consolidé, jamais un déplacement interne au foyer compté
   * comme un enrichissement net. Toujours 0 avec un filtre entity posé (la
   * réponse serveur elle-même ne calcule ce compteur qu'en scope "Tous",
   * cf. api.ts). */
  let interEntityExcludedCount = $state(0);
  let topMovements = $state<Transaction[]>([]);
  /** Total des transactions de la période (meta serveur) : quand il dépasse
   * l'échantillon client de 200, le « top » est étiqueté honnêtement. */
  let periodTxTotal = $state(0);
  const topSampleSize = 200;
  let categories = $state<Category[]>([]);
  let loading = $state(true);
  let navigating = $state(false);
  let loadError = $state<string | null>(null);

  /** loadPeriodData : stats de la période courante ET de la période
   * équivalente précédente (comparaison fantôme des barres), toutes deux
   * bornées à entityFilter quand ce n'est pas "Tous". */
  async function loadPeriodData() {
    const p = period;
    const entity = entityFilter === 'all' ? undefined : entityFilter;
    const [curRes, prevRes, txRes] = await Promise.all([
      fetchTransactionStats(p.from, p.to, entity),
      fetchTransactionStats(p.previousFrom, p.previousTo, entity),
      fetchTransactions({ from: p.from, to: p.to, perPage: topSampleSize, entity })
    ]);

    if (curRes.ok) {
      currentStats = curRes.data.by_category;
      statsExcludedCount = curRes.data.excluded_count;
      interEntityExcludedCount = curRes.data.inter_entity_excluded_count;
      loadError = null;
    } else {
      loadError = curRes.error;
    }
    if (prevRes.ok) previousStats = prevRes.data.by_category;
    if (txRes.ok) {
      periodTxTotal = txRes.data.meta.total;
      // Jambes de virements internes exclues : un mouvement de compte à
      // compte n'est pas un « mouvement » de la période. Devise non-EUR
      // exclue (2026-08-07, cause 1) : GET /transactions ne convertit rien —
      // afficher/classer une transaction VND avec « € » et la comparer par
      // valeur absolue à des montants EUR (tri "top mouvements") est aussi
      // faux qu'additionner son montant brut dans les barres par catégorie
      // (même bug prod, un second endroit où il se manifestait). Ces
      // transactions restent comptées dans excluded_count (même fenêtre,
      // cf. currentStats) — pas besoin d'un second compteur ici.
      topMovements = txRes.data.data
        .filter((t) => !t.transfer_peer_id && t.currency === 'EUR')
        .sort((a, b) => Math.abs(parseFloat(b.amount)) - Math.abs(parseFloat(a.amount)))
        .slice(0, 10);
    }
  }

  function changeTimeframe(tf: Timeframe) {
    if (tf === timeframe) return;
    timeframe = tf;
    offset = 0;
    navigating = true;
    loadPeriodData().finally(() => (navigating = false));
  }

  function changeEntity(next: 'all' | 'perso' | 'sasu') {
    if (next === entityFilter) return;
    entityFilter = next;
    navigating = true;
    loadPeriodData().finally(() => (navigating = false));
  }

  function navigate(delta: number) {
    if (timeframe === 'rolling12') return; // ancré à aujourd'hui
    offset += delta;
    navigating = true;
    loadPeriodData().finally(() => (navigating = false));
  }

  onMount(async () => {
    const [ratesRes, catRes] = await Promise.all([fetchSavingsRate(24), fetchCategories()]);
    savingsError = !ratesRes.ok;
    if (ratesRes.ok) {
      savingsRate = ratesRes.data.points;
      savingsExcludedCount = ratesRes.data.excluded_count;
    }
    if (catRes.ok) categories = catRes.data;
    await loadPeriodData();
    loading = false;
  });

  /** expenseBars : dépenses de la période par catégorie, comparées à la
   * période équivalente précédente. Catégories internal/transfer exclues
   * (un virement interne compté en dépense serait faux et gonflerait le
   * total). */
  const expenseBars = $derived.by((): BarItem[] => {
    const previousByCategory = new Map(
      previousStats.map((s) => [s.category_slug, Math.abs(parseFloat(s.amount_sum))])
    );
    const kindById = new Map(categories.map((c) => [c.id, c.kind]));
    const isExpenseKind = (id: string) => {
      const kind = kindById.get(id);
      return kind !== 'internal' && kind !== 'transfer';
    };
    return currentStats
      .filter((s) => parseFloat(s.amount_sum) < 0 && isExpenseKind(s.category_id))
      .map((s) => ({
        label: s.category_name,
        value: Math.abs(parseFloat(s.amount_sum)),
        previousValue: previousByCategory.get(s.category_slug)
      }))
      .sort((a, b) => b.value - a.value);
  });

  /** Dépenses brutes − remboursements reçus, plancher 0 (un trop-remboursé
   * n'est jamais affiché comme un gain). */
  const grossExpenses = $derived.by(() => {
    const kindById = new Map(categories.map((c) => [c.id, c.kind]));
    return currentStats
      .filter((s) => {
        const kind = kindById.get(s.category_id);
        return parseFloat(s.amount_sum) < 0 && kind !== 'internal' && kind !== 'transfer';
      })
      .reduce((sum, s) => sum + Math.abs(parseFloat(s.amount_sum)), 0);
  });
  const reimbursements = $derived(
    parseFloat(currentStats.find((s) => s.category_slug === 'remboursements')?.amount_sum ?? '0')
  );
  const netExpenses = $derived(Math.max(0, grossExpenses - reimbursements));

  /** « soit X €/mois » — le recul pour toute période plus large qu'un mois
   * (sur « Mois », moyenne == total : jamais affichée). */
  const monthlyAverage = $derived(netExpenses / period.monthsInPeriod);

  const averageLabel = 'Moyenne 12 mois (épargne cumulée / revenus cumulés)';
  const savingsRatePoints = $derived(
    savingsRate.map((p, x) => ({ x, y: p.rate == null ? null : p.rate * 100 }))
  );
  const savingsAvgPoints = $derived(
    savingsRate.map((p, x) => ({ x, y: p.avg_12 == null ? null : p.avg_12 * 100 }))
  );
  const lastRate = $derived(savingsRate.at(-1));
  const missingMonths = $derived(
    savingsRate.flatMap((p, i) => p.rate == null ? [savingsMonthLabel(i)] : [])
  );

  function pctLabel(v: number): string {
    return `${Math.round(v * 100)} %`;
  }

  function formatDate(iso: string | null): string {
    if (!iso) return '—';
    return new Date(iso).toLocaleDateString('fr-FR');
  }

  /** « août 2026 » pour le crosshair du taux d'épargne. */
  function savingsMonthLabel(i: number): string {
    const m = savingsRate[Math.round(i)]?.month;
    if (!m) return '';
    const d = new Date((m.length === 7 ? `${m}-01` : m) + 'T00:00:00');
    if (Number.isNaN(d.getTime())) return m;
    return d.toLocaleDateString('fr-FR', { month: 'short', year: 'numeric' });
  }
</script>

<svelte:head>
  <title>Budget — FireBudget</title>
</svelte:head>

<div class="tabs-row">
  <h1 style="margin: 0">Budget</h1>
  <div class="segmented" role="group" aria-label="Choisir la période">
    <button class="segmented-option" class:active={timeframe === 'month'} onclick={() => changeTimeframe('month')}>
      Mois
    </button>
    <button class="segmented-option" class:active={timeframe === 'quarter'} onclick={() => changeTimeframe('quarter')}>
      Trimestre
    </button>
    <button class="segmented-option" class:active={timeframe === 'year'} onclick={() => changeTimeframe('year')}>
      Année
    </button>
    <button
      class="segmented-option"
      class:active={timeframe === 'rolling12'}
      onclick={() => changeTimeframe('rolling12')}
    >
      12 mois
    </button>
  </div>
  <div class="segmented" role="group" aria-label="Filtrer par entité">
    <button class="segmented-option" class:active={entityFilter === 'all'} onclick={() => changeEntity('all')}>
      Tous
    </button>
    <button class="segmented-option" class:active={entityFilter === 'perso'} onclick={() => changeEntity('perso')}>
      Perso
    </button>
    <button class="segmented-option" class:active={entityFilter === 'sasu'} onclick={() => changeEntity('sasu')}>
      Pro
    </button>
  </div>
  <div class="period-nav">
    <button
      class="btn-ghost btn-small"
      onclick={() => navigate(-1)}
      disabled={timeframe === 'rolling12' || navigating}
      aria-label="Période précédente"
    >
      ‹
    </button>
    <span class="period-label">{period.label}</span>
    <button
      class="btn-ghost btn-small"
      onclick={() => navigate(1)}
      disabled={timeframe === 'rolling12' || offset >= 0 || navigating}
      aria-label="Période suivante"
    >
      ›
    </button>
  </div>
</div>

{#if loading}
  <p class="loading-note">Chargement…</p>
{:else}
  {#if loadError}
    <div class="banner error">{loadError}</div>
  {/if}

  <div class="fms-grid">
    <!-- Colonne chiffres-clés. -->
    <div class="readout-stack">
      <div class="readout">
        <span class="readout-label">Dépenses nettes — {period.label}</span>
        <span class="readout-value"><Amount value={formatEUR(netExpenses)} /></span>
        {#if reimbursements > 0}
          <span class="readout-note">
            brut <Amount value={formatEUR(grossExpenses)} />, remboursé
            <Amount value={formatEUR(reimbursements)} />
          </span>
        {/if}
      </div>
      {#if timeframe !== 'month' && netExpenses > 0}
        <div class="readout">
          <span class="readout-label">Moyenne mensuelle</span>
          <span class="readout-value"><Amount value={formatEUR(monthlyAverage)} /></span>
          <span class="readout-note">sur {period.label}</span>
        </div>
      {/if}
      {#if lastRate}
        <div class="readout">
          <span class="readout-label">Taux d’épargne</span>
          {#if lastRate.rate == null}
            <span>revenu insuffisant</span>
          {:else}
            <span class="readout-value">{pctLabel(lastRate.rate)}</span>
          {/if}
          <span class="readout-note">{savingsMonthLabel(savingsRate.length - 1)}</span>
          {#if lastRate.avg_12 != null}
            <span class="readout-note">{averageLabel} <strong>{pctLabel(lastRate.avg_12)}</strong></span>
          {/if}
        </div>
      {/if}
      {#if statsExcludedCount > 0 || savingsExcludedCount > 0 || interEntityExcludedCount > 0}
        <!-- Note d'exclusion unifiée (2026-08-07) : deux fenêtres distinctes
             (période du budget vs 24 mois du taux d'épargne) peuvent chacune
             avoir des transactions hors EUR à signaler, et le scope "Tous"
             neutralise en plus les flux inter-entités (rémunération) — même
             cartouche "Hors calcul", une ligne par raison plutôt qu'un total
             agrégé qui mélangerait des périodes/raisons différentes. -->
        <div class="readout">
          <span class="readout-label">Hors calcul</span>
          {#if statsExcludedCount > 0}
            <span class="readout-note" style="margin-top: 0.3rem">
              {plural(
                statsExcludedCount,
                'transaction non convertie exclue',
                'transactions non converties exclues'
              )} de la période (devise sans taux de change).
            </span>
          {/if}
          {#if interEntityExcludedCount > 0}
            <!-- Note sobre : jamais alarmante (ce n'est pas une erreur, c'est
                 le consolidé qui neutralise volontairement un déplacement
                 interne au foyer économique, pas un enrichissement net). -->
            <span class="readout-note" style={statsExcludedCount > 0 ? '' : 'margin-top: 0.3rem'}>
              Flux inter-entités neutralisés (rémunération).
            </span>
          {/if}
          {#if savingsExcludedCount > 0}
            <span
              class="readout-note"
              style={statsExcludedCount > 0 || interEntityExcludedCount > 0 ? '' : 'margin-top: 0.3rem'}
            >
              {plural(
                savingsExcludedCount,
                'transaction non convertie exclue',
                'transactions non converties exclues'
              )} du taux d’épargne (devise sans taux de change).
            </span>
          {/if}
        </div>
      {/if}
    </div>

    <!-- Colonne visualisations. -->
    <div class="fms-col">
      <section class="instr" aria-label="Dépenses par catégorie">
        <h2>Dépenses par catégorie, {period.label}</h2>
        {#if expenseBars.length === 0}
          <p class="placeholder-note">Aucune dépense catégorisée sur cette période.</p>
        {:else}
          <!-- Le moment de /budget : le déploiement des barres. -->
          <BarChart items={expenseBars} formatValue={(v) => formatEUR(v)} />
        {/if}
      </section>

      <section class="instr" aria-label="Taux d'épargne mensuel">
        <h2>Taux d’épargne mensuel sur 24 mois</h2>
        {#if missingMonths.length}
          <p class="readout-note">{missingMonths.join(', ')} (revenu insuffisant)</p>
        {/if}
        {#if savingsError}
          <p class="banner error" role="alert">Impossible de charger le taux d'épargne.</p>
        {:else if [savingsRatePoints, savingsAvgPoints].some((pts) => pts.filter((p) => p.y != null).length > 1)}
          <!-- clampY ±100 % : un mois aberrant n'écrase pas les 23 autres —
               point marqué « hors échelle », vraie valeur au survol. Vert =
               réel ; la moyenne 12 mois est la MÊME teinte adoucie, en
               pointillé (dérivée, pas une seconde grandeur). -->
          <LineChart
            series={[
              { label: 'Taux mensuel', points: savingsRatePoints },
              { label: averageLabel, points: savingsAvgPoints, dashed: true }
            ]}
            colors={['var(--actual)', 'var(--actual-soft)']}
            formatY={(v) => `${Math.round(v)} %`}
            formatX={savingsMonthLabel}
            yIsAmount={false}
            draw={false}
            clampY={{ min: -100, max: 100 }}
          />
        {:else}
          <p class="placeholder-note">Historique insuffisant.</p>
        {/if}
      </section>
    </div>

    <!-- Colonne liste : top mouvements. -->
    <section class="instr" aria-label="Top mouvements">
      <h2>Top mouvements — {period.label}</h2>
      {#if topMovements.length === 0}
        <p class="placeholder-note">Aucun mouvement sur cette période.</p>
      {:else}
        <table class="data-table">
          <thead>
            <tr>
              <th>Date</th>
              <th>Contrepartie</th>
              <th class="num">Montant</th>
            </tr>
          </thead>
          <tbody>
            {#each topMovements as t (t.id)}
              <tr>
                <td class="mono">{formatDate(t.booking_date)}</td>
                <td class="top-cp">{t.counterparty || t.description || '—'}</td>
                <td class="num"
                  ><Amount value={formatEUR(t.amount)} tone={parseFloat(t.amount) < 0 ? 'neg' : 'pos'} /></td
                >
              </tr>
            {/each}
          </tbody>
        </table>
        {#if periodTxTotal > topSampleSize}
          <!-- Honnêteté d'échantillon : pas de tri serveur par montant sur
               cet endpoint — le « top » est calculé côté client sur les
               dernières transactions de la période, et le dit. -->
          <p class="placeholder-note">
            Top calculé parmi les {topSampleSize.toLocaleString('fr-FR')} transactions les plus
            récentes de la période ({periodTxTotal.toLocaleString('fr-FR')} au total).
          </p>
        {/if}
      {/if}
    </section>
  </div>
{/if}

<style>
  .top-cp {
    max-width: 12rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
