<script lang="ts">
  // « /transactions » = LE POSTE + LA CHECK-LIST. Deux modes :
  // (a) REGISTRE : maître-détail dense — liste serrée à gauche (date,
  //     contrepartie, montant), inspecteur à droite (tout le détail de la
  //     transaction sélectionnée), navigation aux flèches, densité FMS ;
  // (b) TRI : le moment de l'app — staging verdict-run : UNE transaction au
  //     centre, la file en profondeur derrière, les catégories fréquentes en
  //     touches 1-9 (clavier de CDU), N = passer, R = règle pré-remplie,
  //     U = dissocier ; chaque verdict expédie la carte dans une pile
  //     latérale étiquetée ; compteur décroissant, sortie propre.
  // Entrée du tri : voyant REVUE du PFD (?mode=tri) ou le bouton d'onglet.
  import { onMount } from 'svelte';
  import { fly } from 'svelte/transition';
  import {
    fetchTransactions,
    fetchAccounts,
    fetchCategories,
    fetchTransactionStats,
    patchTransactionCategory,
    unpairTransaction,
    previewCategoryRule,
    createCategoryRule,
    triggerRulesReplay,
    type Transaction,
    type Account,
    type Category,
    type CategoryRuleDraft,
    type PreviewResult
  } from '$lib/api';
  import Amount from '$lib/Amount.svelte';
  import Drawer from '$lib/cockpit/Drawer.svelte';
  import { formatMoney, frDate, plural } from '$lib/format';

  const perPage = 50;

  let mode = $state<'registre' | 'tri'>('registre');

  let transactions = $state<Transaction[]>([]);
  let accounts = $state<Account[]>([]);
  let categories = $state<Category[]>([]);
  let total = $state(0);
  let page = $state(1);

  let accountId = $state('');
  let from = $state('');
  let to = $state('');
  let q = $state('');

  let tab = $state<'all' | 'needs_review'>('all');
  let needsReviewCount = $state(0);
  let entityFilter = $state<'all' | 'perso' | 'sasu'>('all');

  let loading = $state(true);
  let loadError = $state<string | null>(null);
  let savingId = $state<string | null>(null);
  let unpairingId = $state<string | null>(null);

  // Sélection du registre (maître-détail, flèches clavier).
  let selectedTxId = $state<string | null>(null);
  let mobileInspectorOpen = $state(false);

  const selectedTx = $derived(transactions.find((t) => t.id === selectedTxId) ?? null);

  async function load() {
    loading = true;
    loadError = null;
    const res = await fetchTransactions({
      page,
      perPage,
      accountId: accountId || undefined,
      from: from || undefined,
      to: to || undefined,
      q: q || undefined,
      needsReview: tab === 'needs_review' ? true : undefined,
      entity: entityFilter === 'all' ? undefined : entityFilter
    });
    if (res.ok) {
      transactions = res.data.data;
      total = res.data.meta.total;
      if (!transactions.some((t) => t.id === selectedTxId)) {
        selectedTxId = transactions[0]?.id ?? null;
      }
    } else {
      loadError = res.error;
    }
    loading = false;
  }

  async function loadNeedsReviewCount() {
    const res = await fetchTransactions({
      page: 1,
      perPage: 1,
      needsReview: true,
      entity: entityFilter === 'all' ? undefined : entityFilter
    });
    if (res.ok) needsReviewCount = res.data.meta.total;
  }

  onMount(async () => {
    // Prérendu statique : les query params ne se lisent qu'au client.
    const params = new URLSearchParams(window.location.search);
    const wantTri = params.get('mode') === 'tri';
    const [accRes, catRes, statsRes] = await Promise.all([
      fetchAccounts(),
      fetchCategories(),
      fetchTransactionStats()
    ]);
    if (accRes.ok) accounts = accRes.data;
    if (catRes.ok) categories = catRes.data;
    if (statsRes.ok) {
      statsByCategory = statsRes.data.by_category.map((s) => ({ id: s.category_id, count: s.count }));
    }
    if (wantTri) {
      await enterTri();
    } else {
      await Promise.all([load(), loadNeedsReviewCount()]);
    }
  });

  function applyFilters() {
    page = 1;
    void load();
  }

  function changeTab(next: 'all' | 'needs_review') {
    tab = next;
    page = 1;
    void load();
  }

  function changeEntityFilter(next: 'all' | 'perso' | 'sasu') {
    entityFilter = next;
    page = 1;
    void Promise.all([load(), loadNeedsReviewCount()]);
  }

  function changePage(delta: number) {
    page = Math.max(1, page + delta);
    void load();
  }

  function categoryFor(id?: string): Category | undefined {
    if (!id) return undefined;
    return categories.find((c) => c.id === id);
  }

  function isNegative(tx: Transaction): boolean {
    return Number(tx.amount) < 0;
  }

  /** displayDate : booking_date peut être null (carte à débit différé, la
   * date de comptabilisation n'existe pas encore côté banque) : value_date
   * marquée « (est.) », ou « — » si aucune date connue. */
  function displayDate(tx: Transaction): string {
    if (tx.booking_date) return frDate(tx.booking_date);
    if (tx.value_date) return `${frDate(tx.value_date)} (est.)`;
    return '—';
  }

  const totalPages = $derived(Math.max(1, Math.ceil(total / perPage)));

  /** Fusion EN PLACE (jamais un remplacement wholesale) : la réponse PATCH
   * est une Transaction « nue », sans account_name/bank/entity_slug (JOIN de
   * GET /transactions uniquement, cf. api.ts). */
  function mergeTx(list: Transaction[], id: string, patch: Transaction): Transaction[] {
    return list.map((t) => (t.id === id ? { ...t, ...patch } : t));
  }

  async function onCategoryChange(tx: Transaction, categoryId: string) {
    savingId = tx.id;
    const res = await patchTransactionCategory(tx.id, categoryId || null);
    savingId = null;
    if (res.ok) {
      transactions = mergeTx(transactions, tx.id, res.data);
      void loadNeedsReviewCount();
      if (tab === 'needs_review' && categoryId) {
        transactions = transactions.filter((t) => t.id !== tx.id);
        total = Math.max(0, total - 1);
      }
    } else {
      loadError = res.error;
    }
  }

  async function onUnpair(tx: Transaction) {
    unpairingId = tx.id;
    const res = await unpairTransaction(tx.id);
    unpairingId = null;
    if (res.ok) {
      // La jambe distante perd aussi son lien côté serveur : recharger la
      // liste est la façon la plus sûre de refléter les deux côtés.
      await Promise.all([load(), loadNeedsReviewCount()]);
    } else {
      loadError = res.error;
    }
  }

  function selectRow(tx: Transaction) {
    selectedTxId = tx.id;
    if (typeof window !== 'undefined' && window.matchMedia('(max-width: 880px)').matches) {
      mobileInspectorOpen = true;
    }
  }

  function moveSelection(delta: number) {
    if (transactions.length === 0) return;
    const idx = transactions.findIndex((t) => t.id === selectedTxId);
    const next = Math.max(0, Math.min(transactions.length - 1, (idx < 0 ? 0 : idx) + delta));
    selectedTxId = transactions[next].id;
    document.getElementById(`tx-row-${selectedTxId}`)?.scrollIntoView({ block: 'nearest' });
  }

  // --- Tiroir « Créer une règle » (registre ET tri) --------------------------

  let ruleTx = $state<Transaction | null>(null);
  let ruleDraftCategoryId = $state('');
  let ruleDraftCounterparty = $state('');
  let rulePreview = $state<PreviewResult | null>(null);
  let rulePreviewLoading = $state(false);
  let ruleSaving = $state(false);
  let ruleError = $state<string | null>(null);
  let ruleCreatedReplayOffer = $state(false);
  let replayTriggering = $state(false);

  function openRule(tx: Transaction) {
    ruleTx = tx;
    ruleDraftCounterparty = tx.counterparty ?? '';
    ruleDraftCategoryId = tx.category_id ?? '';
    rulePreview = null;
    ruleError = null;
    ruleCreatedReplayOffer = false;
  }

  function closeRule() {
    ruleTx = null;
  }

  function currentRuleDraft(): CategoryRuleDraft | null {
    if (!ruleDraftCategoryId || !ruleDraftCounterparty.trim()) return null;
    return {
      priority: 100,
      category_id: ruleDraftCategoryId,
      counterparty_pattern: ruleDraftCounterparty.trim(),
      is_active: true
    };
  }

  async function previewRuleDraft() {
    const draft = currentRuleDraft();
    if (!draft) return;
    rulePreviewLoading = true;
    ruleError = null;
    const res = await previewCategoryRule(draft);
    rulePreviewLoading = false;
    if (res.ok) rulePreview = res.data;
    else ruleError = res.error;
  }

  async function saveRule() {
    const draft = currentRuleDraft();
    if (!draft) return;
    ruleSaving = true;
    ruleError = null;
    const res = await createCategoryRule(draft);
    ruleSaving = false;
    if (res.ok) ruleCreatedReplayOffer = true;
    else ruleError = res.error;
  }

  async function replayNow() {
    replayTriggering = true;
    const res = await triggerRulesReplay();
    replayTriggering = false;
    if (res.ok) {
      closeRule();
      if (mode === 'tri') {
        await reloadTriQueue();
      } else {
        await Promise.all([load(), loadNeedsReviewCount()]);
      }
    } else {
      ruleError = res.error;
    }
  }

  // --- MODE TRI : le verdict-run ---------------------------------------------

  let statsByCategory = $state<{ id: string; count: number }[]>([]);
  let queue = $state<Transaction[]>([]);
  let triRemaining = $state(0); // compteur serveur (needs_review restants)
  let triDone = $state(0);
  let triLoading = $state(false);
  let triError = $state<string | null>(null);
  let triSearch = $state('');
  /** Piles latérales : une par catégorie utilisée pendant la session. */
  let stacks = $state<{ id: string; name: string; count: number }[]>([]);
  let skippedIds = $state<Set<string>>(new Set());

  const currentTri = $derived(queue[0] ?? null);
  const upcoming = $derived(queue.slice(1, 4));

  /** Touches 1-9 : les catégories les plus UTILISÉES (stats réelles),
   * catégories techniques « interne » exclues (posées par l'appariement,
   * jamais par un verdict manuel). */
  const quickCategories = $derived.by((): Category[] => {
    const kindById = new Map(categories.map((c) => [c.id, c.kind]));
    const byId = new Map(categories.map((c) => [c.id, c]));
    return statsByCategory
      .filter((s) => byId.has(s.id) && kindById.get(s.id) !== 'internal')
      .sort((a, b) => b.count - a.count)
      .slice(0, 9)
      .map((s) => byId.get(s.id)!);
  });

  const searchResults = $derived.by((): Category[] => {
    const needle = triSearch.trim().toLowerCase();
    if (!needle) return [];
    return categories.filter((c) => c.name.toLowerCase().includes(needle)).slice(0, 8);
  });

  async function enterTri() {
    mode = 'tri';
    triDone = 0;
    stacks = [];
    skippedIds = new Set();
    triSearch = '';
    triError = null;
    await reloadTriQueue();
  }

  async function reloadTriQueue() {
    triLoading = true;
    const res = await fetchTransactions({ page: 1, perPage, needsReview: true });
    triLoading = false;
    if (res.ok) {
      queue = res.data.data;
      triRemaining = res.data.meta.total;
      needsReviewCount = res.data.meta.total;
    } else {
      triError = res.error;
    }
  }

  async function exitTri() {
    mode = 'registre';
    await Promise.all([load(), loadNeedsReviewCount()]);
  }

  /** Verdicts en vol, PAR transaction (revue Cockpit) : les frappes
   * s'enchaînent au rythme du doigt, aucune garde globale — chaque PATCH
   * vole indépendamment, le rollback vise sa propre carte. */
  let inFlightCount = $state(0);

  /** Verdict : catégorise la carte courante et l'expédie dans sa pile.
   * Optimiste (la vitesse du tri prime) — en cas d'échec la carte revient
   * en tête de file et la pile est décomptée. */
  async function verdict(cat: Category) {
    const tx = currentTri;
    if (!tx) return;
    // Expédition optimiste, sans attendre le PATCH précédent.
    queue = queue.slice(1);
    triDone += 1;
    triRemaining = Math.max(0, triRemaining - 1);
    const existing = stacks.find((s) => s.id === cat.id);
    if (existing) {
      stacks = stacks.map((s) => (s.id === cat.id ? { ...s, count: s.count + 1 } : s));
    } else {
      stacks = [...stacks, { id: cat.id, name: cat.name, count: 1 }];
    }
    triSearch = '';
    inFlightCount += 1;
    const res = await patchTransactionCategory(tx.id, cat.id);
    inFlightCount -= 1;
    if (!res.ok) {
      // Retour en tête + décompte de la pile : jamais un verdict silencieusement perdu.
      queue = [tx, ...queue];
      triDone = Math.max(0, triDone - 1);
      triRemaining += 1;
      stacks = stacks
        .map((s) => (s.id === cat.id ? { ...s, count: s.count - 1 } : s))
        .filter((s) => s.count > 0);
      triError = res.error;
      return;
    }
    triError = null;
    // Rechargement de la file : uniquement quand plus AUCUN verdict en vol
    // (sinon la page 1 resservirait des transactions en cours de PATCH).
    if (queue.length === 0 && triRemaining > 0 && inFlightCount === 0) {
      await reloadTriQueue();
    }
  }

  /** N = passer : la carte part en fin de file (elle restera « à revoir »).
   * Sur la DERNIÈRE carte, passer = terminer proprement la session (revue
   * Cockpit : une touche inerte est un mensonge d'interface). */
  function skipCurrent() {
    const tx = currentTri;
    if (!tx) return;
    if (queue.length < 2) {
      void exitTri();
      return;
    }
    skippedIds = new Set([...skippedIds, tx.id]);
    queue = [...queue.slice(1), tx];
  }

  /** U = dissocier la paire de virement interne (faux positif du détecteur) :
   * la carte reste en file, désormais catégorisable. */
  async function unpairCurrent() {
    const tx = currentTri;
    if (!tx || !tx.transfer_peer_id || unpairingId) return;
    unpairingId = tx.id;
    const res = await unpairTransaction(tx.id);
    unpairingId = null;
    if (res.ok) {
      queue = mergeTx(queue, tx.id, res.data);
    } else {
      triError = res.error;
    }
  }

  function applyFirstSearchResult() {
    const cat = searchResults[0];
    if (cat) void verdict(cat);
  }

  // --- Clavier global --------------------------------------------------------

  function isTypingTarget(e: KeyboardEvent): boolean {
    const t = e.target;
    return (
      t instanceof HTMLInputElement ||
      t instanceof HTMLSelectElement ||
      t instanceof HTMLTextAreaElement
    );
  }

  function onKeydown(e: KeyboardEvent) {
    // Aucun raccourci ne double le navigateur : touches nues uniquement.
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    if (ruleTx) return; // le tiroir gère son propre Échap
    if (mode === 'tri') {
      if (e.key === 'Escape') {
        // Deux temps (revue Cockpit) : dans « Autre catégorie… », le premier
        // Échap vide et défocalise le champ ; le second termine la session.
        if (isTypingTarget(e)) {
          e.preventDefault();
          triSearch = '';
          (e.target as HTMLElement).blur();
          return;
        }
        e.preventDefault();
        void exitTri();
        return;
      }
      if (isTypingTarget(e)) return;
      if (e.key >= '1' && e.key <= '9') {
        const cat = quickCategories[Number(e.key) - 1];
        if (cat) {
          e.preventDefault();
          void verdict(cat);
        }
      } else if (e.key === 'n' || e.key === 'N') {
        e.preventDefault();
        skipCurrent();
      } else if (e.key === 'r' || e.key === 'R') {
        if (currentTri && !currentTri.transfer_peer_id) {
          e.preventDefault();
          openRule(currentTri);
        }
      } else if (e.key === 'u' || e.key === 'U') {
        e.preventDefault();
        void unpairCurrent();
      }
      return;
    }
    // Registre : flèches = navigation maître-détail.
    if (isTypingTarget(e)) return;
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      moveSelection(1);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      moveSelection(-1);
    }
  }
</script>

<svelte:window onkeydown={onKeydown} />

<svelte:head>
  <title>Transactions — FireBudget</title>
</svelte:head>

{#snippet inspectorContent(tx: Transaction)}
  {@const cat = categoryFor(tx.category_id)}
  <p class="insp-amount mono">
    <Amount value={formatMoney(tx.amount, tx.currency)} tone={isNegative(tx) ? 'neg' : 'pos'} />
    {#if tx.status === 'pending'}
      <span class="status-badge degraded">En attente</span>
    {/if}
  </p>
  <p class="insp-counterparty">{tx.counterparty || '—'}</p>
  <dl class="status-list">
    <dt>Date</dt>
    <dd>{displayDate(tx)}</dd>
    <dt>Compte</dt>
    <dd>
      {tx.bank ?? '—'} · {tx.account_name ?? tx.account_id}
      {#if tx.entity_slug === 'sasu'}<span class="entity-badge">Pro</span>{/if}
    </dd>
    {#if tx.description}
      <dt>Libellé</dt>
      <dd class="insp-desc">{tx.description}</dd>
    {/if}
  </dl>
  <h3>Catégorie</h3>
  {#if tx.transfer_peer_id}
    <p><span class="category-badge internal">↔ Virement interne</span></p>
    <p class="placeholder-note">
      Apparié automatiquement à l'autre jambe du virement. Un faux positif se dissocie —
      la transaction redevient à catégoriser.
    </p>
    <button class="btn-ghost btn-small" disabled={unpairingId === tx.id} onclick={() => onUnpair(tx)}>
      {unpairingId === tx.id ? 'Dissociation…' : 'Dissocier'}
    </button>
  {:else}
    <div class="category-cell">
      <select
        class="category-select"
        value={tx.category_id ?? ''}
        disabled={savingId === tx.id}
        onchange={(e) => onCategoryChange(tx, (e.target as HTMLSelectElement).value)}
      >
        <option value="">Non catégorisée</option>
        {#each categories as c (c.id)}
          <option value={c.id}>{c.name}</option>
        {/each}
      </select>
      {#if cat}
        <span class="category-badge {cat.kind}">{cat.name}</span>
      {/if}
    </div>
    <div class="form-row">
      <button class="btn-ghost btn-small" onclick={() => openRule(tx)}>Créer une règle</button>
    </div>
  {/if}
{/snippet}

{#if mode === 'registre'}
  <div class="tabs-row">
    <h1 style="margin: 0">Transactions</h1>
    <div class="tabs">
      <button class="tab" class:active={tab === 'all'} onclick={() => changeTab('all')}>Toutes</button>
      <button class="tab" class:active={tab === 'needs_review'} onclick={() => changeTab('needs_review')}>
        À revoir
        {#if needsReviewCount > 0}
          <span class="tab-badge">{needsReviewCount.toLocaleString('fr-FR')}</span>
        {/if}
      </button>
      <button class="tab tri-key" onclick={enterTri} disabled={needsReviewCount === 0}>
        Trier au clavier
      </button>
    </div>
    <div class="segmented" role="group" aria-label="Filtrer par entité">
      <button class="segmented-option" class:active={entityFilter === 'all'} onclick={() => changeEntityFilter('all')}>
        Tous
      </button>
      <button class="segmented-option" class:active={entityFilter === 'perso'} onclick={() => changeEntityFilter('perso')}>
        Perso
      </button>
      <button class="segmented-option" class:active={entityFilter === 'sasu'} onclick={() => changeEntityFilter('sasu')}>
        Pro
      </button>
    </div>
  </div>

  <div class="instr">
    <div class="filters-row">
      <select bind:value={accountId} onchange={applyFilters}>
        <option value="">Tous les comptes</option>
        {#each accounts as a (a.id)}
          <option value={a.id}>{a.name}</option>
        {/each}
      </select>
      <input type="date" bind:value={from} onchange={applyFilters} aria-label="Depuis (jj/mm/aaaa)" />
      <input type="date" bind:value={to} onchange={applyFilters} aria-label="Jusqu'à (jj/mm/aaaa)" />
      <span class="field-hint" aria-hidden="true">jj/mm/aaaa</span>
      <input
        type="search"
        placeholder="Rechercher…"
        bind:value={q}
        onkeydown={(e) => e.key === 'Enter' && applyFilters()}
      />
      <button onclick={applyFilters}>Filtrer</button>
    </div>

    {#if loading}
      <p class="loading-note">Chargement…</p>
    {:else if loadError}
      <p><span class="status-badge error">Erreur</span> {loadError}</p>
    {:else if transactions.length === 0}
      <p class="placeholder-note">
        {tab === 'needs_review' ? 'Aucune transaction à revoir.' : 'Aucune transaction pour ces filtres.'}
      </p>
    {:else}
      <div class="master-detail">
        <!-- Registre : la liste serrée. Flèches ↑ ↓ pour naviguer. -->
        <div class="tx-list" role="listbox" aria-label="Transactions (flèches haut et bas pour naviguer)">
          {#each transactions as tx (tx.id)}
            <button
              type="button"
              id="tx-row-{tx.id}"
              class="tx-row"
              class:selected={tx.id === selectedTxId}
              role="option"
              aria-selected={tx.id === selectedTxId}
              onclick={() => selectRow(tx)}
            >
              <span class="tx-row-date mono">{displayDate(tx)}</span>
              <span class="tx-row-cp">
                {#if tx.needs_review}<span class="review-dot" title="À revoir"></span>{/if}
                {tx.counterparty || tx.description || '—'}
                {#if entityFilter === 'all' && tx.entity_slug === 'sasu'}
                  <span class="entity-badge">Pro</span>
                {/if}
              </span>
              <span class="tx-row-amount mono">
                <Amount value={formatMoney(tx.amount, tx.currency)} tone={isNegative(tx) ? 'neg' : 'pos'} />
              </span>
            </button>
          {/each}
        </div>

        <!-- Inspecteur : tout le détail de la sélection. -->
        <aside class="tx-inspector" aria-label="Détail de la transaction sélectionnée">
          {#if selectedTx}
            {@render inspectorContent(selectedTx)}
          {:else}
            <p class="placeholder-note">Sélectionner une transaction.</p>
          {/if}
        </aside>
      </div>

      <div class="pagination">
        <button class="btn-ghost btn-small" onclick={() => changePage(-1)} disabled={page <= 1}>Précédent</button>
        <span>Page {page} / {totalPages} ({plural(total, 'transaction', 'transactions')})</span>
        <button class="btn-ghost btn-small" onclick={() => changePage(1)} disabled={page >= totalPages}>Suivant</button>
      </div>
    {/if}
  </div>
{:else}
  <!-- ============================ MODE TRI ============================ -->
  <div class="tabs-row">
    <h1 style="margin: 0">Tri des transactions</h1>
    <div class="tri-meta">
      <span class="mono" aria-live="polite"
        >{plural(triRemaining, 'restante', 'restantes')} · {triDone.toLocaleString('fr-FR')}
        {triDone > 1 ? 'triées' : 'triée'}</span
      >
      <button class="btn-ghost btn-small" onclick={exitTri}>Terminer (Échap)</button>
    </div>
  </div>

  {#if triError}
    <div class="banner error">{triError}</div>
  {/if}

  {#if triLoading && queue.length === 0}
    <p class="loading-note">Chargement de la file…</p>
  {:else if !currentTri}
    <section class="empty" aria-label="File vide">
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
        aria-hidden="true"
      >
        <path d="M20 6 9 17l-5-5" />
      </svg>
      <h2>File vide — tout est trié</h2>
      <p>
        {triDone > 0
          ? `${plural(triDone, 'transaction expédiée', 'transactions expédiées')} pendant cette session.`
          : 'Aucune transaction à revoir.'}
      </p>
      <button onclick={exitTri}>Revenir au registre</button>
    </section>
  {:else}
    <div class="tri-stage">
      <!-- La file en profondeur + la carte courante. -->
      <div class="tri-deck">
        {#each upcoming as tx, i (tx.id)}
          <div class="tri-ghost" style="--depth: {i + 1}" aria-hidden="true"></div>
        {/each}
        {#key currentTri.id}
          <article
            class="tri-card instr"
            in:fly={{ y: 14, duration: 150 }}
            aria-label="Transaction à trier"
          >
            <p class="tri-amount mono">
              <Amount
                value={formatMoney(currentTri.amount, currentTri.currency)}
                tone={isNegative(currentTri) ? 'neg' : 'pos'}
              />
            </p>
            <p class="tri-cp">{currentTri.counterparty || '—'}</p>
            {#if currentTri.description && currentTri.description !== currentTri.counterparty}
              <p class="tri-desc">{currentTri.description}</p>
            {/if}
            <p class="tri-meta-line">
              <span class="mono">{displayDate(currentTri)}</span>
              · {currentTri.bank ?? '—'} · {currentTri.account_name ?? currentTri.account_id}
              {#if currentTri.entity_slug === 'sasu'}<span class="entity-badge">Pro</span>{/if}
              {#if currentTri.status === 'pending'}<span class="status-badge degraded">En attente</span>{/if}
            </p>
            {#if currentTri.transfer_peer_id}
              <p>
                <span class="category-badge internal">↔ Virement interne</span>
                <button class="btn-ghost btn-small" disabled={unpairingId === currentTri.id} onclick={unpairCurrent}>
                  {unpairingId === currentTri.id ? 'Dissociation…' : 'Dissocier (U)'}
                </button>
              </p>
            {/if}
          </article>
        {/key}
      </div>

      <!-- Les piles : la session a une forme visible qui croît. -->
      <aside class="tri-stacks" aria-label="Transactions expédiées par catégorie">
        <span class="placard stacks-placard">Expédiées</span>
        {#if stacks.length === 0}
          <p class="placeholder-note">Les verdicts s'empilent ici.</p>
        {:else}
          <ul>
            {#each stacks as s (s.id)}
              <li>
                <!-- {#key} : la pulsation rejoue à CHAQUE incrément — le
                     verdict est accusé réception physiquement (150 ms,
                     transform seul, reduced-motion coupe). -->
                {#key s.count}
                  <span class="stack-count mono stack-pulse">{s.count.toLocaleString('fr-FR')}</span>
                {/key}
                <span class="stack-name">{s.name}</span>
                <span class="stack-slats" aria-hidden="true" style="--n: {Math.min(s.count, 14)}"></span>
              </li>
            {/each}
          </ul>
        {/if}
      </aside>
    </div>

    <!-- Le clavier de CDU : catégories fréquentes en 1-9 + recherche. -->
    <div class="cdu instr">
      <div class="cdu-keys" role="group" aria-label="Catégories fréquentes (touches 1 à 9)">
        {#each quickCategories as cat, i (cat.id)}
          <button type="button" class="cdu-key" onclick={() => verdict(cat)}>
            <kbd>{i + 1}</kbd>
            <span>{cat.name}</span>
          </button>
        {/each}
      </div>
      <div class="cdu-search">
        <input
          type="search"
          placeholder="Autre catégorie…"
          bind:value={triSearch}
          onkeydown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              applyFirstSearchResult();
            }
          }}
          aria-label="Rechercher une catégorie (Entrée applique le premier résultat)"
        />
        {#if searchResults.length > 0}
          <div class="cdu-results">
            {#each searchResults as cat (cat.id)}
              <button type="button" class="btn-ghost btn-small" onclick={() => verdict(cat)}>{cat.name}</button>
            {/each}
          </div>
        {/if}
      </div>
      <!-- Légende clavier toujours visible : aucun raccourci secret. -->
      <p class="cdu-legend">
        <kbd>1</kbd>–<kbd>9</kbd> catégoriser · <kbd>N</kbd> passer · <kbd>R</kbd> créer une règle ·
        <kbd>U</kbd> dissocier · <kbd>Échap</kbd> terminer
      </p>
    </div>
  {/if}
{/if}

{#if mobileInspectorOpen && selectedTx && mode === 'registre'}
  <Drawer title="Transaction" onclose={() => (mobileInspectorOpen = false)}>
    {@render inspectorContent(selectedTx)}
  </Drawer>
{/if}

{#if ruleTx}
  <Drawer title="Créer une règle" onclose={closeRule}>
    <p class="placeholder-note">
      Depuis : {ruleTx.counterparty || ruleTx.description || 'cette transaction'}
    </p>

    {#if ruleCreatedReplayOffer}
      <p><span class="status-badge ok">Règle créée</span> Relancer le rejeu pour l'appliquer à l'historique existant ?</p>
      <div class="form-row">
        <button onclick={replayNow} disabled={replayTriggering}>
          {replayTriggering ? 'Rejeu en cours…' : 'Relancer le rejeu maintenant'}
        </button>
        <button class="btn-ghost" onclick={closeRule}>Plus tard</button>
      </div>
    {:else}
      <label>
        Contrepartie contient
        <input type="text" bind:value={ruleDraftCounterparty} placeholder="ex. NETFLIX" />
      </label>
      <label>
        Catégorie
        <select bind:value={ruleDraftCategoryId}>
          <option value="">— choisir —</option>
          {#each categories as c (c.id)}
            <option value={c.id}>{c.name}</option>
          {/each}
        </select>
      </label>

      <div class="form-row">
        <button onclick={previewRuleDraft} disabled={!currentRuleDraft() || rulePreviewLoading} class="btn-ghost">
          {rulePreviewLoading ? 'Calcul…' : 'Prévisualiser'}
        </button>
      </div>

      {#if rulePreview}
        <p class="placeholder-note">
          Cette règle matcherait
          <strong>{rulePreview.matched_count.toLocaleString('fr-FR')}</strong>
          {rulePreview.matched_count > 1 ? 'transactions' : 'transaction'}.
        </p>
        {#if rulePreview.sample.length > 0}
          <ul class="preview-sample">
            {#each rulePreview.sample as s (s.id)}
              <!-- La devise de l'échantillon n'est pas exposée par l'API :
                   nombre localisé sans symbole, jamais un « € » supposé. -->
              <li>
                {s.counterparty || s.description || '—'} —
                <Amount
                  value={Number(s.amount).toLocaleString('fr-FR', {
                    minimumFractionDigits: 2,
                    maximumFractionDigits: 2
                  })}
                />
              </li>
            {/each}
          </ul>
        {/if}
      {/if}

      {#if ruleError}
        <p><span class="status-badge error">Erreur</span> {ruleError}</p>
      {/if}

      <div class="form-row">
        <button onclick={saveRule} disabled={!currentRuleDraft() || ruleSaving}>
          {ruleSaving ? 'Création…' : 'Créer la règle'}
        </button>
        <button class="btn-ghost" onclick={closeRule}>Annuler</button>
      </div>
    {/if}
  </Drawer>
{/if}

<style>
  /* ------ Registre : maître-détail dense ------ */
  .master-detail {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 340px;
    gap: 0 1rem;
    margin-top: 0.7rem;
    align-items: start;
  }

  .tx-list {
    display: flex;
    flex-direction: column;
    max-height: 64vh;
    overflow-y: auto;
    border-right: 1px solid var(--hairline);
    padding-right: 0.6rem;
  }

  .tx-row {
    /* flex: none — sans quoi le conteneur borné (max-height) COMPRIME les
       50 rangées les unes sur les autres (bug vu en vérification visuelle). */
    flex: none;
    display: grid;
    /* 8rem : « 06/08/2026 (est.) » tient sans déborder sur la contrepartie. */
    grid-template-columns: 8rem minmax(0, 1fr) auto;
    gap: 0.6rem;
    align-items: center;
    padding: 0.32rem 0.45rem;
    background: transparent;
    border: none;
    border-bottom: 1px solid var(--hairline);
    border-radius: 0;
    font-size: 0.8125rem;
    font-weight: 400;
    color: var(--ink);
    text-align: left;
    cursor: pointer;
    min-height: 0;
  }

  .tx-row:hover:not(:disabled) {
    background: var(--fill-hover);
    border-color: var(--hairline);
  }

  .tx-row.selected {
    background: var(--instr-3);
    box-shadow: inset 2px 0 0 var(--grn);
  }

  .tx-row-date {
    color: var(--ink-3);
    font-size: 0.75rem;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .tx-row-cp {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    display: flex;
    align-items: center;
    gap: 0.4rem;
    min-width: 0;
  }

  .review-dot {
    flex-shrink: 0;
    width: 6px;
    height: 6px;
    border-radius: 1px;
    background: var(--amb);
  }

  .tx-row-amount {
    white-space: nowrap;
  }

  .tx-inspector {
    position: sticky;
    top: 60px;
    padding: 0.2rem 0 0.2rem;
  }

  .insp-amount {
    margin: 0;
    font-size: 1.5rem;
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
  }

  .insp-counterparty {
    margin: 0.1rem 0 0.8rem;
    font-size: 0.9375rem;
    color: var(--ink-2);
  }

  .insp-desc {
    white-space: normal;
    font-family: var(--font-ui);
  }

  .tri-key {
    color: var(--amb);
  }

  /* ------ Tri : le staging verdict-run ------ */
  .tri-meta {
    display: inline-flex;
    align-items: center;
    gap: 0.8rem;
    color: var(--panel-ink-2);
    font-size: 0.8125rem;
  }

  .tri-stage {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 260px;
    gap: 0.9rem;
    align-items: start;
  }

  .tri-deck {
    position: relative;
    min-height: 15rem;
  }

  /* La file en profondeur raccourcie : les prochaines cartes affleurent. */
  .tri-ghost {
    position: absolute;
    inset: 0;
    transform: translateY(calc(var(--depth) * -7px)) scale(calc(1 - var(--depth) * 0.02));
    background: var(--instr-2);
    border: 1px solid var(--hairline-strong);
    border-radius: var(--radius-card);
    opacity: calc(1 - var(--depth) * 0.25);
    z-index: calc(4 - var(--depth));
  }

  .tri-card {
    position: relative;
    z-index: 5;
    min-height: 15rem;
    display: flex;
    flex-direction: column;
    justify-content: center;
    text-align: center;
    padding: 1.6rem 1.4rem;
  }

  .tri-amount {
    margin: 0;
    font-size: clamp(2rem, 5vw, 2.9rem);
    line-height: 1.1;
  }

  .tri-cp {
    margin: 0.35rem 0 0;
    font-size: 1.0625rem;
    color: var(--ink);
  }

  .tri-desc {
    margin: 0.2rem 0 0;
    font-size: 0.8125rem;
    color: var(--ink-3);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .tri-meta-line {
    margin: 0.7rem 0 0;
    font-size: 0.78125rem;
    color: var(--ink-2);
  }

  /* Les piles latérales : la hauteur qui croît — la forme de la session. */
  .tri-stacks {
    background: var(--instr);
    border: 1px solid var(--bezel);
    border-radius: var(--radius-card);
    box-shadow: var(--bezel-edge);
    color: var(--ink);
    padding: 0.8rem 0.9rem;
    min-height: 15rem;
  }

  .stacks-placard {
    color: var(--ink-3);
  }

  .tri-stacks ul {
    list-style: none;
    margin: 0.6rem 0 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }

  .tri-stacks li {
    display: grid;
    grid-template-columns: 2.2rem minmax(0, 1fr);
    grid-template-areas: 'count name' 'count slats';
    column-gap: 0.5rem;
    align-items: center;
  }

  .stack-count {
    grid-area: count;
    font-size: 0.9375rem;
    text-align: right;
  }

  .stack-pulse {
    animation: stack-pulse var(--dur-1) var(--ease-out);
  }

  @keyframes stack-pulse {
    from {
      transform: scale(1.3);
    }
  }

  .stack-name {
    grid-area: name;
    font-size: 0.75rem;
    color: var(--ink-2);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* La pile physique : une latte de 6 px par verdict (plafonnée). */
  .stack-slats {
    grid-area: slats;
    height: 4px;
    width: calc(var(--n) * 6px);
    max-width: 100%;
    background: repeating-linear-gradient(
      to right,
      var(--grn) 0 4px,
      transparent 4px 6px
    );
    /* Pas de transition sur width (layout) : l'ajout d'une latte de 6 px
       est un incrément discret, le compteur porte déjà le feedback. */
  }

  /* ------ Le clavier de CDU ------ */
  .cdu {
    margin-top: 0.9rem;
  }

  .cdu-keys {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(11rem, 1fr));
    gap: 0.4rem;
  }

  .cdu-key {
    justify-content: flex-start;
    gap: 0.55rem;
    background: var(--instr-2);
    color: var(--ink);
    border: 1px solid var(--hairline-strong);
    font-weight: 400;
    font-size: 0.8125rem;
    padding: 0.42rem 0.6rem;
  }

  .cdu-key:hover:not(:disabled) {
    background: var(--instr-3);
    border-color: var(--ink-3);
  }

  .cdu-key span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  kbd {
    font-family: var(--font-mono);
    font-size: 0.71875rem;
    color: var(--cyn);
    background: var(--instr);
    border: 1px solid var(--hairline-strong);
    border-radius: 2px;
    padding: 0.05rem 0.32rem;
  }

  .cdu-search {
    margin-top: 0.6rem;
    display: flex;
    flex-wrap: wrap;
    gap: 0.45rem;
    align-items: center;
  }

  .cdu-results {
    display: flex;
    flex-wrap: wrap;
    gap: 0.35rem;
  }

  .cdu-legend {
    margin: 0.7rem 0 0;
    font-size: 0.75rem;
    color: var(--ink-3);
  }

  /* ------ Corridor mobile ------ */
  @media (max-width: 880px) {
    .master-detail {
      grid-template-columns: minmax(0, 1fr);
    }

    .tx-list {
      border-right: none;
      padding-right: 0;
      max-height: none;
    }

    .tx-inspector {
      display: none; /* l'inspecteur devient un tiroir au toucher */
    }

    .tri-stage {
      grid-template-columns: minmax(0, 1fr);
    }

    .tri-stacks {
      min-height: 0;
    }

    .cdu-keys {
      grid-template-columns: repeat(auto-fill, minmax(8.5rem, 1fr));
    }
  }
</style>
