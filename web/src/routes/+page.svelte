<script lang="ts">
  // « / » = LE PFD PATRIMONIAL — instrument plein écran, plus aucune pile de
  // cartes. Au centre la situation (valeur nette + bande d'horizon), à
  // gauche l'échelle des actifs, à droite l'échelle des passifs (MÊME
  // échelle : % du total des actifs — comparables d'un regard), en bas le
  // panneau d'annonciateurs (banques, revue, énergie), chaque voyant
  // ouvrant son tiroir de détail À LA DEMANDE. La destination (date FIRE)
  // en réservation haute. Moment de l'écran : le self-test (échelles qui se
  // déploient, voyants qui s'allument en séquence puis se stabilisent).
  import { onMount } from 'svelte';
  import {
    fetchNetWorthCurrent,
    fetchNetWorthSeries,
    fetchAccounts,
    fetchConnections,
    fetchJobRuns,
    fetchTransactionStats,
    fetchFireProjection,
    fetchEntities,
    type NetWorthCurrent,
    type NetWorthSnapshot,
    type AccountDetail,
    type Account,
    type ConnectionSummary,
    type JobRun,
    type ProjectionResponse,
    type Entity,
    type EntityBreakdown
  } from '$lib/api';
  import LineChart from '$lib/charts/LineChart.svelte';
  import BarChart, { type BarItem } from '$lib/charts/BarChart.svelte';
  import Amount from '$lib/Amount.svelte';
  import CountUp from '$lib/CountUp.svelte';
  import Drawer from '$lib/cockpit/Drawer.svelte';
  import { formatEUR, formatMoney, frDate, frDateTime, plural } from '$lib/format';
  import { computeMasses } from '$lib/netWorthMasses';

  let current = $state<NetWorthCurrent | null>(null);
  let series = $state<NetWorthSnapshot[]>([]);
  let accounts = $state<Account[]>([]);
  let connections = $state<ConnectionSummary[]>([]);
  let entities = $state<Entity[]>([]);
  let lastSync = $state<JobRun | null>(null);
  let needsReviewCount = $state(0);
  let projection = $state<ProjectionResponse | null>(null);
  let loading = $state(true);
  let loadError = $state<string | null>(null);
  let booted = $state(false);
  /** Hauteur disponible pour la bande d'horizon (mesurée, flex-fill). */
  let horizonHeight = $state(0);

  onMount(async () => {
    const [currentRes, seriesRes, accountsRes, connRes, entitiesRes, jobsRes, statsRes, projRes] =
      await Promise.all([
        fetchNetWorthCurrent(),
        fetchNetWorthSeries('consolidated'),
        fetchAccounts(),
        fetchConnections(),
        fetchEntities(),
        fetchJobRuns('bank_sync', 1),
        fetchTransactionStats(),
        fetchFireProjection()
      ]);

    if (currentRes.ok) current = currentRes.data;
    else loadError = currentRes.error;
    if (seriesRes.ok) series = seriesRes.data;
    if (accountsRes.ok) accounts = accountsRes.data;
    if (connRes.ok) connections = connRes.data;
    if (entitiesRes.ok) entities = entitiesRes.data;
    if (jobsRes.ok && jobsRes.data.length > 0) lastSync = jobsRes.data[0];
    if (statsRes.ok) needsReviewCount = statsRes.data.needs_review;
    if (projRes.ok) projection = projRes.data;

    loading = false;
    // Self-test : déclenché une fois les données là — les échelles se
    // déploient, les annonciateurs s'allument en séquence (CSS, backwards).
    booted = true;
  });

  const consolidated = $derived(current?.consolidated ?? null);

  const netWorthPoints = $derived(
    series.map((s, i) => ({ x: i, y: parseFloat(s.net) })).filter((p) => !Number.isNaN(p.y))
  );

  // --- Destination (réservation haute) --------------------------------------

  const fireMonth = $derived.by(() => {
    if (!projection?.reached_date) return null;
    const label = new Date(projection.reached_date + 'T00:00:00').toLocaleDateString('fr-FR', {
      month: 'long',
      year: 'numeric'
    });
    return label.charAt(0).toUpperCase() + label.slice(1);
  });

  const fireDateExact = $derived.by(() => {
    if (!projection?.reached_date) return null;
    return new Date(projection.reached_date + 'T00:00:00').toLocaleDateString('fr-FR', {
      day: 'numeric',
      month: 'long',
      year: 'numeric'
    });
  });

  /** Distance restante en années (relative : lisible sous occultation). */
  const distanceLabel = $derived.by(() => {
    if (!projection?.reached_date) return null;
    const reached = new Date(projection.reached_date + 'T00:00:00');
    const years = (reached.getTime() - Date.now()) / (1000 * 60 * 60 * 24 * 365.25);
    if (years <= 0) return 'objectif atteint';
    const n = years.toLocaleString('fr-FR', { maximumFractionDigits: 1, minimumFractionDigits: 1 });
    return `dans ${n} ans`;
  });

  const progressionLabel = $derived.by(() => {
    if (!projection) return null;
    const pct = Math.round(projection.progression * 100);
    if (!Number.isFinite(pct)) return null;
    return `${pct} % parcourus`;
  });

  // --- Échelles latérales (tapes) : % du total des ACTIFS des deux côtés ----

  const tapeMasses = $derived.by(() =>
    consolidated ? computeMasses(consolidated) : { assetMasses: [], liabilityRows: [] }
  );

  const liabilitiesPctTotal = $derived(
    tapeMasses.liabilityRows.reduce((sum, r) => sum + r.pct, 0)
  );

  // --- Annonciateurs --------------------------------------------------------

  type LampState = 'ok' | 'warn' | 'alarm';

  interface BankLamp {
    conn: ConnectionSummary;
    short: string;
    state: LampState;
    label: string;
    detail: string;
  }

  /** shortBankName : le libellé de voyant — court, en capitales. */
  function shortBankName(name: string): string {
    if (/bourso/i.test(name)) return 'BOURSO';
    if (/cr[ée]dit\s*agricole/i.test(name)) return 'CA';
    if (/n26/i.test(name)) return 'N26';
    if (/revolut/i.test(name)) return 'REVOLUT';
    if (/swan/i.test(name)) return 'SWAN';
    return name.split(/\s+/)[0].toUpperCase().slice(0, 8);
  }

  function hoursSince(iso?: string): number | null {
    if (!iso) return null;
    return (Date.now() - new Date(iso).getTime()) / (1000 * 60 * 60);
  }

  const bankLamps = $derived.by((): BankLamp[] => {
    return connections.map((c) => {
      const name = c.display_name || c.aspsp_name;
      const short = shortBankName(name);
      const syncAge = hoursSince(c.last_sync_at);
      switch (c.status) {
        case 'active':
          if (syncAge === null || syncAge > 36) {
            return {
              conn: c,
              short,
              state: 'warn' as LampState,
              label: 'Retardée',
              detail: c.last_sync_at
                ? `dernière synchronisation ${frDateTime(c.last_sync_at)}`
                : 'aucune synchronisation effectuée'
            };
          }
          return {
            conn: c,
            short,
            state: 'ok' as LampState,
            label: 'À l’heure',
            detail: `synchronisée ${frDateTime(c.last_sync_at)}`
          };
        case 'expiring':
          return {
            conn: c,
            short,
            state: 'warn' as LampState,
            label: 'Retardée',
            detail: `consentement à renouveler avant le ${frDate(c.valid_until)}`
          };
        case 'pending':
          return {
            conn: c,
            short,
            state: 'warn' as LampState,
            label: 'Mise en service',
            detail: 'autorisation bancaire en attente'
          };
        case 'expired':
          return {
            conn: c,
            short,
            state: 'alarm' as LampState,
            label: 'Interrompue',
            detail: 'consentement expiré — reconnecter depuis Réglages'
          };
        case 'revoked':
          return {
            conn: c,
            short,
            state: 'alarm' as LampState,
            label: 'Interrompue',
            detail: 'connexion révoquée'
          };
        default:
          return {
            conn: c,
            short,
            state: 'alarm' as LampState,
            label: 'Interrompue',
            detail: c.last_error || 'erreur de synchronisation'
          };
      }
    });
  });

  /** staleAccountThresholdDays : au-delà de 7 jours sans solde à jour, un
   * compte est présenté « désynchronisé » — jamais un patrimoine affiché
   * comme frais sans preuve de fraîcheur. */
  const staleAccountThresholdDays = 7;

  function daysSince(dateStr: string): number {
    const d = new Date(dateStr + 'T00:00:00');
    return Math.floor((Date.now() - d.getTime()) / (1000 * 60 * 60 * 24));
  }

  const staleAccounts = $derived(
    (consolidated?.accounts ?? []).filter(
      (a) => a.last_balance_date && daysSince(a.last_balance_date) > staleAccountThresholdDays
    )
  );

  /** Comptes par banque — servis dans le tiroir du voyant correspondant. */
  const accountsByBank = $derived.by(() => {
    const breakdown = consolidated;
    if (!breakdown) return new Map<string, AccountDetail[]>();
    const accountConnection = new Map(accounts.map((a) => [a.id, a.connection_id]));
    const groups = new Map<string, AccountDetail[]>();
    for (const acc of breakdown.accounts) {
      const connId = accountConnection.get(acc.account_id) ?? '';
      if (!groups.has(connId)) groups.set(connId, []);
      groups.get(connId)!.push(acc);
    }
    return groups;
  });

  /** Comptes saisis hors connexion (tiroir « Autres comptes » si présents). */
  const manualAccounts = $derived(accountsByBank.get('') ?? []);

  // --- Tiroirs (détail à la demande) ----------------------------------------

  type DrawerState =
    | { kind: 'bank'; lamp: BankLamp }
    | { kind: 'manual' }
    | { kind: 'masses' }
    | null;

  let drawer = $state<DrawerState>(null);

  // Répartition par entité (tiroir) : Tous lit le consolidé, Perso/Pro
  // lisent l'EntityBreakdown de l'entité — jamais un mélange.
  let massesFilter = $state<'all' | 'perso' | 'sasu'>('all');

  const massesBreakdown = $derived.by((): EntityBreakdown | null => {
    if (massesFilter === 'all') return consolidated;
    const entity = entities.find((e) => e.slug === massesFilter);
    if (!entity || !current) return null;
    return current.by_entity[entity.id] ?? null;
  });

  const drawerMasses = $derived.by(() =>
    massesBreakdown ? computeMasses(massesBreakdown) : { assetMasses: [], liabilityRows: [] }
  );

  const massAssetItems = $derived.by(
    (): BarItem[] =>
      drawerMasses.assetMasses.map((row) => ({
        label: row.label,
        value: row.amount,
        valueLabel: `${formatEUR(row.amount)} · ${Math.round(row.pct)} %`
      }))
  );

  const massLiabilityItems = $derived.by(
    (): BarItem[] =>
      drawerMasses.liabilityRows.map((row) => ({
        label: row.label,
        value: Math.abs(row.amount),
        valueLabel: `${formatEUR(row.amount)} · ${Math.round(row.pct)} %`
      }))
  );
</script>

<svelte:head>
  <title>Vue d’ensemble — FireBudget</title>
</svelte:head>

<h1 class="visually-hidden">Vue d’ensemble</h1>

{#if loading}
  <p class="loading-note">Initialisation de l’instrument…</p>
{:else}
  {#if loadError}
    <div class="banner error">{loadError}</div>
  {/if}

  <div class="pfd" class:boot={booted}>
    <!-- Réservation haute : la destination. -->
    <header class="pfd-strip instr" aria-label="Date d'indépendance financière projetée">
      {#if projection && fireMonth}
        <div class="strip-left">
          <span class="placard strip-placard">Indépendance financière</span>
          <span class="strip-sub">plan de vol « {projection.scenario.name} »</span>
        </div>
        <div class="strip-center">
          <span class="strip-date mono">{fireMonth}</span>
          <span class="strip-sub">le {fireDateExact}</span>
        </div>
        <div class="strip-right mono">
          {#if distanceLabel}<span>{distanceLabel}</span>{/if}
          {#if progressionLabel}<span class="strip-progress">{progressionLabel}</span>{/if}
        </div>
      {:else if projection}
        <div class="strip-left">
          <span class="placard strip-placard">Indépendance financière</span>
          <span class="strip-sub">plan de vol « {projection.scenario.name} »</span>
        </div>
        <div class="strip-center">
          <span class="strip-date strip-date-sm">Au-delà de 30 ans</span>
          <span class="strip-sub">objectif hors de portée avec ce plan — <a href="/fire/">ajuster</a></span>
        </div>
        <div class="strip-right mono">
          {#if progressionLabel}<span class="strip-progress">{progressionLabel}</span>{/if}
        </div>
      {:else}
        <div class="strip-left">
          <span class="placard strip-placard">Indépendance financière</span>
        </div>
        <div class="strip-center">
          <span class="strip-date strip-date-sm">Aucun plan de vol</span>
          <span class="strip-sub">définir dépenses, taux de retrait et rendement pour dater la liberté</span>
        </div>
        <div class="strip-right">
          <a class="btn" href="/fire/">Entrer le plan</a>
        </div>
      {/if}
    </header>

    {#if consolidated}
      <div class="pfd-main">
        <!-- Échelle gauche : les actifs par grande masse (% du total actifs). -->
        <aside class="tape instr" aria-label="Actifs par grande masse, en pourcentage du total des actifs">
          <div class="tape-head">
            <span class="placard tape-placard">Actifs</span>
            <span class="tape-total mono"><Amount value={formatEUR(consolidated.assets_total)} /></span>
          </div>
          <div class="tape-body">
            <div class="tape-strip" aria-hidden="true">
              {#each tapeMasses.assetMasses as row, i (row.label)}
                <div
                  class="tape-seg asset-seg-{i}"
                  style="flex-grow: {Math.max(row.pct, 0.5)}"
                ></div>
              {/each}
            </div>
            <ul class="tape-rows">
              {#each tapeMasses.assetMasses as row, i (row.label)}
                <li class="tape-row">
                  <span class="tape-swatch asset-seg-{i}" aria-hidden="true"></span>
                  <span class="tape-row-label">{row.label}</span>
                  <span class="tape-row-value mono"><Amount value={formatEUR(row.amount)} /></span>
                  <span class="tape-row-pct mono">{Math.round(row.pct)} %</span>
                </li>
              {/each}
            </ul>
          </div>
          <button type="button" class="btn-ghost btn-small tape-more" onclick={() => (drawer = { kind: 'masses' })}>
            Répartition par entité
          </button>
        </aside>

        <!-- Instrument central : la situation. -->
        <section class="adi instr" aria-label="Situation patrimoniale">
          <span class="placard adi-placard">Patrimoine net</span>
          <p class="adi-value mono">
            <CountUp value={parseFloat(consolidated.net)} format={formatEUR} />
          </p>
          <p class="adi-flags">
            {#if consolidated.unconverted_count > 0}
              <span class="status-badge degraded"
                >{plural(consolidated.unconverted_count, 'compte non converti', 'comptes non convertis')}</span
              >
            {/if}
            {#if staleAccounts.length > 0}
              <span class="status-badge degraded"
                >{plural(staleAccounts.length, 'compte désynchronisé', 'comptes désynchronisés')}</span
              >
            {/if}
          </p>
          {#if netWorthPoints.length > 1}
            <!-- La bande d'horizon : la trajectoire RÉELLE (vert = réel),
                 en remplissage flexible de l'instrument — le viewBox du
                 LineChart est en pixels CSS 1:1, la hauteur mesurée du
                 conteneur flex lui est donc passée telle quelle (plus de
                 zone morte sous la courbe). draw=false : le moment de /
                 est le self-test. -->
            <div class="adi-horizon" bind:clientHeight={horizonHeight}>
              {#if horizonHeight > 0}
                <LineChart
                  series={[{ label: 'Patrimoine net', points: netWorthPoints }]}
                  formatY={(v) => formatEUR(v)}
                  formatX={(i) => frDate(series[Math.round(i)]?.snapshot_date)}
                  draw={false}
                  height={Math.max(200, Math.min(430, horizonHeight))}
                  colors={['var(--actual)']}
                />
              {/if}
            </div>
          {:else}
            <p class="placeholder-note">Historique insuffisant pour tracer l’horizon (relevé quotidien en cours).</p>
          {/if}
          <dl class="adi-readouts">
            <div class="adi-pair">
              <dt class="placard">Actifs</dt>
              <dd class="mono"><Amount value={formatEUR(consolidated.assets_total)} /></dd>
            </div>
            <div class="adi-pair">
              <dt class="placard">Passifs</dt>
              <dd class="mono"><Amount value={formatEUR(-Math.abs(parseFloat(consolidated.liabilities_total) || 0) || 0)} tone="neg" /></dd>
            </div>
          </dl>
        </section>

        <!-- Échelle droite : les passifs, MÊME échelle (% du total actifs). -->
        <aside class="tape instr" aria-label="Passifs, en pourcentage du total des actifs">
          <div class="tape-head">
            <span class="placard tape-placard">Passifs</span>
            <span class="tape-total mono"><Amount value={formatEUR(-Math.abs(parseFloat(consolidated.liabilities_total) || 0) || 0)} tone="neg" /></span>
          </div>
          <div class="tape-body">
            <div class="tape-strip" aria-hidden="true">
              {#each tapeMasses.liabilityRows as row, i (row.label)}
                <div class="tape-seg liab-seg" style="flex-grow: {Math.max(row.pct, 0.5)}"></div>
              {/each}
              <div class="tape-seg tape-seg-rest" style="flex-grow: {Math.max(100 - liabilitiesPctTotal, 0.5)}"></div>
            </div>
            <ul class="tape-rows">
              {#each tapeMasses.liabilityRows as row (row.label)}
                <li class="tape-row">
                  <span class="tape-swatch liab-seg" aria-hidden="true"></span>
                  <span class="tape-row-label">{row.label}</span>
                  <span class="tape-row-value mono"><Amount value={formatEUR(row.amount)} tone="neg" /></span>
                  <span class="tape-row-pct mono">{Math.round(row.pct)} %</span>
                </li>
              {/each}
              {#if tapeMasses.liabilityRows.length === 0}
                <li class="placeholder-note">Aucun passif enregistré.</li>
              {/if}
            </ul>
          </div>
          <p class="tape-note">Parts en % du total des actifs, des deux côtés.</p>
        </aside>
      </div>
    {/if}

    <!-- Panneau d'annonciateurs : banques, revue, énergie. Chaque voyant
         ouvre son détail à la demande. -->
    <footer class="annunciators" aria-label="Voyants d'état">
      {#each bankLamps as lamp, i (lamp.conn.id)}
        <button
          type="button"
          class="lamp"
          class:lit-grn={lamp.state === 'ok'}
          class:lit-amb={lamp.state === 'warn'}
          class:lit-red={lamp.state === 'alarm'}
          style="--i: {i}"
          onclick={() => (drawer = { kind: 'bank', lamp })}
          aria-label="{lamp.conn.display_name || lamp.conn.aspsp_name} — {lamp.label}, {lamp.detail}. Ouvrir le détail."
        >
          {lamp.short}
          <small>{lamp.label}</small>
        </button>
      {/each}
      {#if manualAccounts.length > 0}
        <button
          type="button"
          class="lamp lit-grn"
          style="--i: {bankLamps.length}"
          onclick={() => (drawer = { kind: 'manual' })}
          aria-label="Comptes saisis manuellement. Ouvrir le détail."
        >
          MANUEL
          <small>{plural(manualAccounts.length, 'compte', 'comptes')}</small>
        </button>
      {/if}
      <a
        class="lamp"
        class:lit-amb={needsReviewCount > 0}
        class:lit-grn={needsReviewCount === 0}
        style="--i: {bankLamps.length + 1}"
        href="/transactions/?mode=tri"
        aria-label={needsReviewCount > 0
          ? `${plural(needsReviewCount, 'transaction à revoir', 'transactions à revoir')}. Ouvrir le tri.`
          : 'Aucune transaction à revoir.'}
      >
        REVUE
        <small class="mono">{needsReviewCount.toLocaleString('fr-FR')}</small>
      </a>
      <a
        class="lamp"
        style="--i: {bankLamps.length + 2}"
        href="/energie/"
        aria-label="Module énergie non installé (prévu V4)."
      >
        ÉNERGIE
        <small>INOP</small>
      </a>
    </footer>
  </div>

  {#if drawer?.kind === 'bank'}
    {@const lamp = drawer.lamp}
    {@const rows = accountsByBank.get(lamp.conn.id) ?? []}
    <Drawer title={lamp.conn.display_name || lamp.conn.aspsp_name} onclose={() => (drawer = null)}>
      <p>
        <span
          class="status-badge {lamp.state === 'ok' ? 'ok' : lamp.state === 'warn' ? 'degraded' : 'error'}"
          >{lamp.label}</span
        >
        {lamp.detail}
      </p>
      {#if rows.length > 0}
        <h3>Soldes par compte</h3>
        <table class="data-table">
          <thead>
            <tr>
              <th>Compte</th>
              <th class="num">Solde</th>
              <th>Au</th>
            </tr>
          </thead>
          <tbody>
            {#each rows as acc (acc.account_id)}
              <tr>
                <td>
                  {acc.name}
                  {#if acc.unconverted}<span class="status-badge degraded">non converti</span>{/if}
                </td>
                <td class="num">
                  {#if acc.unconverted}
                    <Amount value={formatMoney(acc.balance, acc.currency)} />
                  {:else}
                    <Amount value={formatEUR(acc.balance_eur)} />
                  {/if}
                </td>
                <td>
                  {frDate(acc.last_balance_date)}
                  {#if acc.last_balance_date && daysSince(acc.last_balance_date) > staleAccountThresholdDays}
                    <span class="status-badge degraded">désynchronisé</span>
                  {/if}
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      {:else}
        <p class="placeholder-note">Aucun solde disponible pour cette connexion.</p>
      {/if}
      <dl class="status-list" style="margin-top: 0.9rem">
        <dt>Dernière synchronisation automatique</dt>
        <dd>
          {#if lastSync}
            <span
              class="status-badge {lastSync.status === 'success'
                ? 'ok'
                : lastSync.status === 'running'
                  ? 'degraded'
                  : 'error'}"
              >{lastSync.status === 'success'
                ? 'réussie'
                : lastSync.status === 'running'
                  ? 'en cours'
                  : 'échouée'}</span
            >
            {frDateTime(lastSync.started_at)}
          {:else}
            jamais
          {/if}
        </dd>
      </dl>
      <div class="form-row">
        <a class="btn" href="/reglages/">Gérer la connexion</a>
      </div>
    </Drawer>
  {:else if drawer?.kind === 'manual'}
    <Drawer title="Comptes saisis manuellement" onclose={() => (drawer = null)}>
      <table class="data-table">
        <thead>
          <tr>
            <th>Compte</th>
            <th class="num">Solde</th>
            <th>Au</th>
          </tr>
        </thead>
        <tbody>
          {#each manualAccounts as acc (acc.account_id)}
            <tr>
              <td>
                {acc.name}
                {#if acc.unconverted}<span class="status-badge degraded">non converti</span>{/if}
              </td>
              <td class="num">
                {#if acc.unconverted}
                  <Amount value={formatMoney(acc.balance, acc.currency)} />
                {:else}
                  <Amount value={formatEUR(acc.balance_eur)} />
                {/if}
              </td>
              <td>{frDate(acc.last_balance_date)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </Drawer>
  {:else if drawer?.kind === 'masses'}
    <Drawer title="Répartition du patrimoine" onclose={() => (drawer = null)}>
      <div class="segmented" role="group" aria-label="Filtrer la répartition par entité">
        <button class="segmented-option" class:active={massesFilter === 'all'} onclick={() => (massesFilter = 'all')}>
          Tous
        </button>
        <button class="segmented-option" class:active={massesFilter === 'perso'} onclick={() => (massesFilter = 'perso')}>
          Perso
        </button>
        <button class="segmented-option" class:active={massesFilter === 'sasu'} onclick={() => (massesFilter = 'sasu')}>
          Pro
        </button>
      </div>
      {#if massAssetItems.length === 0 && massLiabilityItems.length === 0}
        <p class="placeholder-note" style="margin-top: 0.8rem">Aucun poste à répartir pour ce périmètre.</p>
      {:else}
        {#if massAssetItems.length > 0}
          <h3>Actifs</h3>
          <BarChart items={massAssetItems} formatValue={(v) => formatEUR(v)} />
        {/if}
        {#if massLiabilityItems.length > 0}
          <h3>Passifs</h3>
          <BarChart items={massLiabilityItems} formatValue={(v) => formatEUR(v)} />
        {/if}
        <p class="placeholder-note" style="margin-top: 0.6rem">Parts exprimées en % du total des actifs.</p>
      {/if}
    </Drawer>
  {/if}
{/if}

<style>
  /* ------ Composition PFD : l'écran travaille en plein viewport. ------ */
  .pfd {
    display: flex;
    flex-direction: column;
    gap: 0.9rem;
    max-width: 1400px;
    margin: 0 auto;
    /* L'instrument occupe le viewport (glareshield + marges déduits). */
    min-height: calc(100vh - 46px - 4.5rem);
  }

  .pfd-main {
    flex: 1;
  }

  /* Réservation haute : trois zones, la destination au centre. */
  .pfd-strip {
    display: grid;
    grid-template-columns: 1fr auto 1fr;
    align-items: center;
    gap: 1rem;
    padding: 0.7rem 1.1rem;
  }

  .strip-left {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
  }

  .strip-placard {
    color: var(--ink-3);
  }

  .strip-center {
    text-align: center;
  }

  .strip-date {
    display: block;
    font-size: 1.75rem;
    line-height: 1.15;
    color: var(--mag);
  }

  .strip-date-sm {
    font-size: 1.15rem;
    font-family: var(--font-mono);
    color: var(--ink-2);
  }

  .strip-sub {
    display: block;
    font-size: 0.75rem;
    color: var(--ink-3);
  }

  .strip-right {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 0.1rem;
    font-size: 0.8125rem;
    color: var(--ink-2);
  }

  .strip-progress {
    color: var(--mag);
  }

  /* ------ Corps : échelle | situation | échelle. ------ */
  .pfd-main {
    display: grid;
    grid-template-columns: 300px minmax(0, 1fr) 300px;
    gap: 0.9rem;
    align-items: stretch;
  }

  .adi {
    display: flex;
    flex-direction: column;
  }

  .adi-placard {
    color: var(--ink-3);
  }

  .adi-value {
    margin: 0.25rem 0 0.3rem;
    font-size: clamp(2.1rem, 4.5vw, 3.1rem);
    line-height: 1.1;
    color: var(--ink);
  }

  .adi-flags {
    display: flex;
    flex-wrap: wrap;
    gap: 0.4rem;
    margin: 0 0 0.6rem;
    min-height: 0.5rem;
  }

  .adi-horizon {
    flex: 1;
    min-height: 200px;
    overflow: hidden;
  }

  .adi-readouts {
    margin-top: auto;
    display: flex;
    gap: 0.4rem 2rem;
    flex-wrap: wrap;
    padding-top: 0.7rem;
    border-top: 1px solid var(--hairline);
  }

  /* Paire libellé+montant INSÉCABLE : sur corridor mobile, le montant ne
     part jamais orphelin sous son libellé (revue Cockpit). */
  .adi-pair {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    white-space: nowrap;
  }

  .adi-readouts dt {
    color: var(--ink-3);
  }

  .adi-readouts dd {
    margin: 0;
    font-size: 0.9375rem;
  }

  /* ------ Les échelles (tapes) ------ */
  .tape {
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
  }

  .tape-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.6rem;
  }

  .tape-placard {
    color: var(--ink-3);
  }

  .tape-total {
    font-size: 1rem;
  }

  .tape-body {
    flex: 1;
    display: flex;
    gap: 0.7rem;
    min-height: 12rem;
  }

  /* La règle graduée : fond strié tous les 10 % — la texture du monde,
     posée sur un vrai instrument de mesure. */
  .tape-strip {
    display: flex;
    flex-direction: column;
    width: 14px;
    border: 1px solid var(--hairline-strong);
    border-radius: 2px;
    background: repeating-linear-gradient(
      to bottom,
      transparent 0,
      transparent calc(10% - 1px),
      var(--hairline-strong) calc(10% - 1px),
      var(--hairline-strong) 10%
    );
    overflow: hidden;
  }

  .tape-seg {
    min-height: 2px;
  }

  /* Rampe cyan ordinale (une teinte, clarté décroissante) : identité des
     masses par la CLARTÉ, le libellé + valeur toujours à côté. */
  .asset-seg-0 {
    background: color-mix(in srgb, var(--cyn) 90%, var(--instr));
  }
  .asset-seg-1 {
    background: color-mix(in srgb, var(--cyn) 65%, var(--instr));
  }
  .asset-seg-2 {
    background: color-mix(in srgb, var(--cyn) 45%, var(--instr));
  }
  .asset-seg-3 {
    background: color-mix(in srgb, var(--cyn) 30%, var(--instr));
  }
  .asset-seg-4 {
    background: color-mix(in srgb, var(--cyn) 18%, var(--instr));
  }

  .liab-seg {
    background: var(--chart-4);
  }

  .liab-seg + .liab-seg {
    box-shadow: inset 0 1px 0 var(--instr);
  }

  .tape-seg-rest {
    background: transparent;
  }

  .tape-rows {
    flex: 1;
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    /* Libellés répartis sur la hauteur de la colonne graduée (revue
       Cockpit : plus de paquet en haut + zone morte en bas). */
    justify-content: space-between;
    gap: 0.45rem;
    min-width: 0;
  }

  .tape-row {
    display: grid;
    grid-template-columns: 9px minmax(0, 1fr) auto;
    grid-template-areas: 'sw label value' '. label pct';
    align-items: baseline;
    column-gap: 0.5rem;
    font-size: 0.78125rem;
  }

  .tape-swatch {
    grid-area: sw;
    width: 9px;
    height: 9px;
    border-radius: 1px;
    align-self: center;
  }

  .tape-row-label {
    grid-area: label;
    color: var(--ink-2);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .tape-row-value {
    grid-area: value;
    text-align: right;
  }

  .tape-row-pct {
    grid-area: pct;
    text-align: right;
    font-size: 0.71875rem;
    color: var(--ink-3);
  }

  .tape-note {
    margin: 0;
    font-size: 0.6875rem;
    color: var(--ink-3);
  }

  .tape-more {
    align-self: flex-start;
  }

  /* ------ Annonciateurs ------ */
  .annunciators {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
  }

  /* ------ Self-test : le moment de « / ». Les échelles se déploient, les
     voyants s'allument en séquence (60 ms d'écart, stabilisés < 500 ms),
     la réservation et la situation arrivent en fondu. Une fois par visite,
     backwards — reduced-motion coupe tout (règle globale). ------ */
  .pfd.boot .pfd-strip {
    animation: rise-in var(--dur-2) var(--ease-out) backwards;
  }

  .pfd.boot .tape-strip {
    transform-origin: top center;
    animation: tape-deploy var(--dur-3) var(--ease-out) backwards;
  }

  .pfd.boot .adi {
    animation: fade-in var(--dur-2) var(--ease-out) 80ms backwards;
  }

  .pfd.boot .lamp {
    animation: lamp-on 180ms var(--ease-out) calc(120ms + var(--i, 0) * 60ms) backwards;
  }

  @keyframes tape-deploy {
    from {
      transform: scaleY(0);
    }
  }

  @keyframes lamp-on {
    from {
      opacity: 0;
    }
  }

  /* ------ Corridor mobile : même instrument, empilé. ------ */
  @media (max-width: 1050px) {
    .pfd-main {
      grid-template-columns: minmax(0, 1fr);
    }

    .adi {
      order: -1;
    }

    .pfd-strip {
      grid-template-columns: minmax(0, 1fr);
      text-align: left;
      gap: 0.35rem;
    }

    .strip-center {
      text-align: left;
    }

    .strip-right {
      align-items: flex-start;
      flex-direction: row;
      gap: 0.9rem;
    }

    .tape-body {
      min-height: 0;
    }

    /* L'échelle bascule à l'horizontale sous l'instrument. */
    .tape-strip {
      flex-direction: row;
      width: 100%;
      height: 12px;
      background: repeating-linear-gradient(
        to right,
        transparent 0,
        transparent calc(10% - 1px),
        var(--hairline-strong) calc(10% - 1px),
        var(--hairline-strong) 10%
      );
    }

    .tape-seg {
      min-height: 0;
      min-width: 2px;
    }

    .liab-seg + .liab-seg {
      box-shadow: inset 1px 0 0 var(--instr);
    }

    .tape-body {
      flex-direction: column;
    }

    .pfd.boot .tape-strip {
      transform-origin: left center;
      animation-name: tape-deploy-x;
    }

    .annunciators {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(6.5rem, 1fr));
    }
  }

  @keyframes tape-deploy-x {
    from {
      transform: scaleX(0);
    }
  }
</style>
