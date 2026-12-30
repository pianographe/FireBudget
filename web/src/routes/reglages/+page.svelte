<script lang="ts">
  // « /reglages » = LE PANNEAU SYSTÈMES : une nav secondaire verticale
  // (Connexions / Comptes / Synchronisations / Catégories & règles / Actifs
  // / Crédits), UNE page à la fois, dense et nette — fini le méga-scroll.
  // Toute la mécanique CRUD existante est préservée à l'identique.
  import { toDecimal, toPercent } from '$lib/fiscalite';
  import { onMount } from 'svelte';
  import {
    fetchSettings,
    patchSettings,
    retryConnection,
    type Settings,
    fetchASPSPs,
    fetchConnections,
    createConnection,
    revokeConnection,
    deleteConnection,
    fetchJobRuns,
    triggerJob,
    fetchCategories,
    createCategory,
    fetchCategoryRules,
    exportCategoryRules,
    importCategoryRules,
    createCategoryRule,
    updateCategoryRule,
    deleteCategoryRule,
    triggerRulesReplay,
    fetchAssets,
    createAsset,
    updateAsset,
    deleteAsset,
    fetchAssetValuations,
    createAssetValuation,
    fetchLiabilities,
    createLiability,
    updateLiability,
    deleteLiability,
    fetchLiabilitySchedule,
    fetchLiabilitySnapshots,
    createLiabilitySnapshot,
    fetchEntities,
    fetchAccounts,
    renameAccount,
    type Entity,
    type Account,
    type ASPSP,
    type ConnectionSummary,
    type JobRun,
    type Category,
    type CategoryRule,
    type CategoryRuleDraft,
    type Asset,
    type AssetDraft,
    type AssetValuation,
    type Liability,
    type LiabilityDraft,
    type ScheduleRow,
    type LiabilitySnapshot
  } from '$lib/api';
  import Amount from '$lib/Amount.svelte';
  import { formatEUR, formatMoney, frDate, frDateTime, plural } from '$lib/format';

  // --- Navigation du panneau : une page système à la fois. -------------------
  type Section = 'connexions' | 'comptes' | 'syncs' | 'categories' | 'actifs' | 'credits' | 'fiscalite';

  const sections: { id: Section; label: string }[] = [
    { id: 'connexions', label: 'Connexions' },
    { id: 'comptes', label: 'Comptes' },
    { id: 'syncs', label: 'Synchronisations' },
    { id: 'categories', label: 'Catégories & règles' },
    { id: 'actifs', label: 'Actifs' },
    { id: 'credits', label: 'Crédits' },
    { id: 'fiscalite', label: 'Fiscalité' }
  ];

  let section = $state<Section>('connexions');

  let connections = $state<ConnectionSummary[]>([]);
  let aspsps = $state<ASPSP[]>([]);
  let jobRuns = $state<JobRun[]>([]);
  let loading = $state(true);
  let loadError = $state<string | null>(null);

  const ratePattern = '([0-9]{1,2}([,.][0-9]+)?|100([,.]0+)?)';
  let regime = $state<Settings['tax_regime']>();
  let csg = $state('');
  let vat = $state('');
  let savingTax = $state(false);
  let taxError = $state('');
  let saved = $state(false);
  let retrying = $state('');
  let retryError = $state('');
  let retryMessage = $state('');

  function showSettings(data: Settings) {
    regime = data.tax_regime;
    csg = toPercent(data.csg_rate).replace('.', ',');
    vat = toPercent(data.vat_rate).replace('.', ',');
  }

  async function loadSettings() {
    const res = await fetchSettings();
    if (res.ok) showSettings(res.data);
    else taxError = res.error;
  }

  async function saveSettings(event: SubmitEvent) {
    event.preventDefault();
    if (!regime || savingTax) return;
    savingTax = true;
    saved = false;
    taxError = '';
    const res = await patchSettings({
      tax_regime: regime, csg_rate: toDecimal(csg), vat_rate: toDecimal(vat)
    });
    if (res.ok) {
      showSettings(res.data);
      saved = true;
    } else taxError = res.error;
    savingTax = false;
  }

  async function retry(conn: ConnectionSummary) {
    retrying = conn.id;
    retryError = retryMessage = '';
    const res = await retryConnection(conn.id);
    if (res.ok) {
      retryMessage = 'Relance lancée…';
      const deadline = performance.now() + 30_000;
      const signal = AbortSignal.timeout(30_000);
      while (!signal.aborted) {
        await sleep(Math.min(2000, deadline - performance.now()));
        if (signal.aborted || performance.now() >= deadline) break;
        const runs = await fetchJobRuns('bank_sync', 5, signal);
        if (!runs.ok) continue;
        jobRuns = runs.data;
        const job = jobRuns.find((run) => run.id === res.data.job_id);
        if (job && job.status !== 'running') {
          if (job.status === 'error') retryError = job.error || 'La synchronisation a échoué.';
          break;
        }
      }
      retryMessage = signal.aborted || performance.now() >= deadline ? 'La synchronisation prend plus de temps que prévu.' : '';
    } else if (res.code !== 'CONNECTION_EXPIRED') retryError = res.error;
    const list = await fetchConnections();
    if (list.ok) connections = list.data;
    else retryError = [retryError, list.error].join(' ').trim();
    if (!res.ok && res.code === 'CONNECTION_EXPIRED') {
      const expired = connections.find((c) => c.id === conn.id);
      if (expired) expired.status = 'expired';
    }
    retrying = '';
  }

  // --- Comptes : renommage convivial ----------------------------------------

  let accounts = $state<Account[]>([]);
  let accountNameDrafts = $state<Record<string, string>>({});
  let savingAccountId = $state<string | null>(null);
  let accountsError = $state<string | null>(null);

  async function loadAccounts() {
    const res = await fetchAccounts();
    if (res.ok) {
      accounts = res.data;
      for (const a of res.data) {
        if (accountNameDrafts[a.id] === undefined) accountNameDrafts[a.id] = a.name;
      }
    } else {
      accountsError = res.error;
    }
  }

  async function saveAccountName(account: Account) {
    const draft = (accountNameDrafts[account.id] ?? '').trim();
    if (!draft || draft === account.name) return;
    savingAccountId = account.id;
    accountsError = null;
    const res = await renameAccount(account.id, draft);
    savingAccountId = null;
    if (res.ok) {
      accounts = accounts.map((a) => (a.id === account.id ? res.data : a));
      accountNameDrafts[account.id] = res.data.name;
    } else {
      accountsError = res.error;
    }
  }

  let selectedASPSP = $state('');
  // Sélecteur d'entité : liste fixe perso/sasu (FireBudget ne gère que ces deux
  // entités, aucun flux de création dans l'app).
  let selectedEntity = $state<'perso' | 'sasu'>('perso');
  let selectedPSUType = $state<'personal' | 'business'>('personal');
  let connecting = $state(false);
  let connectError = $state<string | null>(null);

  // Le sélecteur de type de compte ne s'affiche QUE si la banque supporte
  // les deux (psu_types) — une banque business-only impose son type.
  const selectedASPSPObj = $derived(aspsps.find((a) => a.name === selectedASPSP));
  const showPSUTypeSelector = $derived((selectedASPSPObj?.psu_types?.length ?? 0) >= 2);

  let confirmAction = $state<{ id: string; kind: 'revoke' | 'delete' } | null>(null);
  let actionPendingId = $state<string | null>(null);

  let triggering = $state(false);
  let triggerError = $state<string | null>(null);

  // --- Catégories & règles ---------------------------------------------------

  let categories = $state<Category[]>([]);
  let categoryRules = $state<CategoryRule[]>([]);
  let rulesError = $state<string | null>(null);

  let newCategorySlug = $state('');
  let newCategoryName = $state('');
  let newCategoryKind = $state<Category['kind']>('expense');
  let creatingCategory = $state(false);

  const emptyRuleDraft = (): CategoryRuleDraft => ({
    priority: 100,
    category_id: '',
    counterparty_pattern: '',
    description_pattern: '',
    amount_min: '',
    amount_max: '',
    is_active: true
  });
  let ruleFormOpen = $state(false);
  let ruleEditingId = $state<string | null>(null);
  let ruleDraft = $state<CategoryRuleDraft>(emptyRuleDraft());
  let ruleSaving = $state(false);
  let ruleFormError = $state<string | null>(null);

  let replaying = $state(false);
  let replayError = $state<string | null>(null);
  let replayResult = $state<Record<string, unknown> | null>(null);

  // --- Entités, actifs, passifs ----------------------------------------------

  let entities = $state<Entity[]>([]);
  async function loadEntities() {
    const res = await fetchEntities();
    if (res.ok) entities = res.data;
  }

  let assets = $state<Asset[]>([]);
  let assetsError = $state<string | null>(null);
  const emptyAssetDraft = (): AssetDraft => ({
    entity_id: '',
    name: '',
    kind: 'other',
    currency: 'EUR',
    is_liquid: false
  });
  let assetFormOpen = $state(false);
  let assetEditingId = $state<string | null>(null);
  let assetDraft = $state<AssetDraft>(emptyAssetDraft());
  let assetSaving = $state(false);
  let assetFormError = $state<string | null>(null);
  let confirmDeleteAssetId = $state<string | null>(null);
  let expandedAssetId = $state<string | null>(null);
  let assetValuations = $state<Record<string, AssetValuation[]>>({});
  let newValuationDate = $state('');
  let newValuationValue = $state('');
  let valuationSaving = $state(false);
  let valuationError = $state<string | null>(null);

  async function loadAssets() {
    const res = await fetchAssets();
    if (res.ok) assets = res.data;
    else assetsError = res.error;
  }

  function openNewAssetForm() {
    assetEditingId = null;
    assetDraft = emptyAssetDraft();
    assetDraft.entity_id = '';
    assetFormError = null;
    assetFormOpen = true;
  }
  function openEditAssetForm(a: Asset) {
    assetEditingId = a.id;
    assetDraft = {
      entity_id: a.entity_id,
      name: a.name,
      kind: a.kind,
      currency: a.currency,
      is_liquid: a.is_liquid,
      notes: a.notes
    };
    assetFormError = null;
    assetFormOpen = true;
  }
  async function saveAssetForm() {
    if (!assetDraft.name.trim() || (!assetEditingId && !assetDraft.entity_id)) {
      assetFormError = 'Nom et entité requis';
      return;
    }
    assetSaving = true;
    assetFormError = null;
    const res = assetEditingId ? await updateAsset(assetEditingId, assetDraft) : await createAsset(assetDraft);
    assetSaving = false;
    if (res.ok) {
      assetFormOpen = false;
      await loadAssets();
    } else {
      assetFormError = res.error;
    }
  }
  async function confirmDeleteAsset() {
    if (!confirmDeleteAssetId) return;
    const res = await deleteAsset(confirmDeleteAssetId);
    confirmDeleteAssetId = null;
    if (res.ok) await loadAssets();
    else assetsError = res.error;
  }
  async function toggleAssetValuations(assetId: string) {
    if (expandedAssetId === assetId) {
      expandedAssetId = null;
      return;
    }
    expandedAssetId = assetId;
    newValuationDate = '';
    newValuationValue = '';
    valuationError = null;
    const res = await fetchAssetValuations(assetId);
    if (res.ok) assetValuations = { ...assetValuations, [assetId]: res.data };
  }
  async function addValuation(assetId: string) {
    if (!newValuationValue.trim()) return;
    valuationSaving = true;
    valuationError = null;
    const res = await createAssetValuation(
      assetId,
      newValuationDate || new Date().toISOString().slice(0, 10),
      newValuationValue.trim()
    );
    valuationSaving = false;
    if (res.ok) {
      newValuationValue = '';
      const list = await fetchAssetValuations(assetId);
      if (list.ok) assetValuations = { ...assetValuations, [assetId]: list.data };
    } else {
      valuationError = res.error;
    }
  }

  // --- Passifs (crédits) -----------------------------------------------------

  let liabilities = $state<Liability[]>([]);
  let liabilitiesError = $state<string | null>(null);
  const emptyLiabilityDraft = (): LiabilityDraft => ({
    entity_id: '',
    name: '',
    principal_initial: '',
    annual_rate: '',
    monthly_payment: '',
    start_date: ''
  });
  let liabilityFormOpen = $state(false);
  let liabilityEditingId = $state<string | null>(null);
  let liabilityDraft = $state<LiabilityDraft>(emptyLiabilityDraft());
  let liabilitySaving = $state(false);
  let liabilityFormError = $state<string | null>(null);
  let confirmDeleteLiabilityId = $state<string | null>(null);
  let expandedLiabilityId = $state<string | null>(null);
  let liabilitySchedules = $state<Record<string, ScheduleRow[]>>({});
  let liabilityScheduleError = $state<Record<string, string>>({});
  let liabilitySnapshots = $state<Record<string, LiabilitySnapshot[]>>({});
  let recalDate = $state('');
  let recalValue = $state('');
  let recalSaving = $state(false);
  let recalError = $state<string | null>(null);

  async function loadLiabilities() {
    const res = await fetchLiabilities();
    if (res.ok) liabilities = res.data;
    else liabilitiesError = res.error;
  }

  function openNewLiabilityForm() {
    liabilityEditingId = null;
    liabilityDraft = emptyLiabilityDraft();
    liabilityFormError = null;
    liabilityFormOpen = true;
  }
  function openEditLiabilityForm(l: Liability) {
    liabilityEditingId = l.id;
    liabilityDraft = {
      entity_id: l.entity_id,
      account_id: l.account_id,
      name: l.name,
      kind: l.kind,
      principal_initial: l.principal_initial,
      annual_rate: l.annual_rate,
      monthly_payment: l.monthly_payment,
      start_date: l.start_date.slice(0, 10),
      end_date: l.end_date?.slice(0, 10)
    };
    liabilityFormError = null;
    liabilityFormOpen = true;
  }
  async function saveLiabilityForm() {
    if (
      !liabilityDraft.name.trim() ||
      !liabilityDraft.principal_initial ||
      !liabilityDraft.annual_rate ||
      !liabilityDraft.monthly_payment ||
      !liabilityDraft.start_date
    ) {
      liabilityFormError = 'Tous les champs (hors date de fin) sont requis';
      return;
    }
    liabilitySaving = true;
    liabilityFormError = null;
    const res = liabilityEditingId
      ? await updateLiability(liabilityEditingId, liabilityDraft)
      : await createLiability(liabilityDraft);
    liabilitySaving = false;
    if (res.ok) {
      liabilityFormOpen = false;
      await loadLiabilities();
    } else {
      liabilityFormError = res.error;
    }
  }
  async function confirmDeleteLiability() {
    if (!confirmDeleteLiabilityId) return;
    const res = await deleteLiability(confirmDeleteLiabilityId);
    confirmDeleteLiabilityId = null;
    if (res.ok) await loadLiabilities();
    else liabilitiesError = res.error;
  }
  async function toggleLiabilitySchedule(liabilityId: string) {
    if (expandedLiabilityId === liabilityId) {
      expandedLiabilityId = null;
      return;
    }
    expandedLiabilityId = liabilityId;
    recalDate = '';
    recalValue = '';
    recalError = null;
    const [scheduleRes, snapshotsRes] = await Promise.all([
      fetchLiabilitySchedule(liabilityId),
      fetchLiabilitySnapshots(liabilityId)
    ]);
    if (scheduleRes.ok) {
      liabilitySchedules = { ...liabilitySchedules, [liabilityId]: scheduleRes.data };
      liabilityScheduleError = { ...liabilityScheduleError, [liabilityId]: '' };
    } else {
      liabilityScheduleError = { ...liabilityScheduleError, [liabilityId]: scheduleRes.error };
    }
    if (snapshotsRes.ok) liabilitySnapshots = { ...liabilitySnapshots, [liabilityId]: snapshotsRes.data };
  }
  async function saveRecalage(liabilityId: string) {
    if (!recalValue.trim()) return;
    recalSaving = true;
    recalError = null;
    const res = await createLiabilitySnapshot(
      liabilityId,
      recalDate || new Date().toISOString().slice(0, 10),
      recalValue.trim()
    );
    recalSaving = false;
    if (res.ok) {
      recalValue = '';
      const snaps = await fetchLiabilitySnapshots(liabilityId);
      if (snaps.ok) liabilitySnapshots = { ...liabilitySnapshots, [liabilityId]: snaps.data };
    } else {
      recalError = res.error;
    }
  }

  function categoryName(id: string): string {
    return categories.find((c) => c.id === id)?.name ?? id;
  }

  function ruleCriteriaSummary(r: CategoryRule): string {
    const parts: string[] = [];
    if (r.counterparty_pattern) parts.push(`contrepartie ⊃ "${r.counterparty_pattern}"`);
    if (r.description_pattern) parts.push(`libellé ⊃ "${r.description_pattern}"`);
    if (r.amount_min) parts.push(`≥ ${r.amount_min}€`);
    if (r.amount_max) parts.push(`≤ ${r.amount_max}€`);
    if (r.account_id) parts.push('compte spécifique');
    if (r.entity_id) parts.push('entité spécifique');
    return parts.length > 0 ? parts.join(', ') : '(aucun critère — matche tout)';
  }

  async function loadCategoriesAndRules() {
    const [catRes, ruleRes] = await Promise.all([fetchCategories(), fetchCategoryRules()]);
    if (catRes.ok) categories = catRes.data;
    if (ruleRes.ok) {
      categoryRules = [...ruleRes.data].sort((a, b) => a.priority - b.priority);
    } else {
      rulesError = ruleRes.error;
    }
  }

  async function addCategory() {
    if (!newCategorySlug.trim() || !newCategoryName.trim()) return;
    creatingCategory = true;
    const res = await createCategory(newCategorySlug.trim(), newCategoryName.trim(), newCategoryKind);
    creatingCategory = false;
    if (res.ok) {
      newCategorySlug = '';
      newCategoryName = '';
      await loadCategoriesAndRules();
    } else {
      rulesError = res.error;
    }
  }

  let ruleFile = $state<HTMLInputElement>();
  let transferring = $state(false);
  let transferResult = $state('');

  async function downloadRules() {
    rulesError = null;
    transferResult = '';
    transferring = true;
    const res = await exportCategoryRules();
    transferring = false;
    if (!res.ok) {
      rulesError = res.error;
      return;
    }
    const link = document.createElement('a');
    link.href = URL.createObjectURL(new Blob([JSON.stringify(res.data, null, 2)], { type: 'application/json' }));
    link.download = 'rules.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  }

  async function uploadRules() {
    if (!ruleFile) return;
    const file = ruleFile.files?.[0];
    if (!file) return;
    ruleFile.value = '';
    rulesError = null;
    transferResult = '';
    transferring = true;
    try {
      const res = await importCategoryRules(await file.text());
      if (!res.ok) {
        rulesError = res.error;
        return;
      }
      transferResult = `Règles créées : ${res.data.created}. Déjà présentes : ${res.data.skipped}.`;
      await loadCategoriesAndRules();
    } catch {
      rulesError = 'Impossible de lire le fichier.';
    } finally {
      transferring = false;
    }
  }

  function openNewRuleForm() {
    ruleEditingId = null;
    ruleDraft = emptyRuleDraft();
    ruleFormError = null;
    ruleFormOpen = true;
  }

  function openEditRuleForm(r: CategoryRule) {
    ruleEditingId = r.id;
    ruleDraft = {
      priority: r.priority,
      category_id: r.category_id,
      counterparty_pattern: r.counterparty_pattern ?? '',
      description_pattern: r.description_pattern ?? '',
      amount_min: r.amount_min ?? '',
      amount_max: r.amount_max ?? '',
      account_id: r.account_id,
      entity_id: r.entity_id,
      is_active: r.is_active
    };
    ruleFormError = null;
    ruleFormOpen = true;
  }

  function closeRuleForm() {
    ruleFormOpen = false;
  }

  async function saveRuleForm() {
    if (!ruleDraft.category_id) {
      ruleFormError = 'Catégorie requise';
      return;
    }
    ruleSaving = true;
    ruleFormError = null;
    // Champs texte vides -> omis (undefined) : sémantique « critère absent ».
    const payload: CategoryRuleDraft = {
      ...ruleDraft,
      counterparty_pattern: ruleDraft.counterparty_pattern?.trim() || undefined,
      description_pattern: ruleDraft.description_pattern?.trim() || undefined,
      amount_min: ruleDraft.amount_min?.trim() || undefined,
      amount_max: ruleDraft.amount_max?.trim() || undefined
    };
    const res = ruleEditingId
      ? await updateCategoryRule(ruleEditingId, payload)
      : await createCategoryRule(payload);
    ruleSaving = false;
    if (res.ok) {
      ruleFormOpen = false;
      await loadCategoriesAndRules();
    } else {
      ruleFormError = res.error;
    }
  }

  let confirmDeleteRuleId = $state<string | null>(null);

  async function confirmDeleteRule() {
    if (!confirmDeleteRuleId) return;
    const res = await deleteCategoryRule(confirmDeleteRuleId);
    confirmDeleteRuleId = null;
    if (res.ok) {
      await loadCategoriesAndRules();
    } else {
      rulesError = res.error;
    }
  }

  function sleep(ms: number): Promise<void> {
    return new Promise((resolve) => setTimeout(resolve, ms));
  }

  /** runReplay : déclenche le rejeu (202 async) puis sonde job_runs jusqu'à
   * la fin de CE run pour afficher un résultat réel. Plafonné ~30 s. */
  async function runReplay() {
    replaying = true;
    replayError = null;
    replayResult = null;
    const res = await triggerRulesReplay();
    if (!res.ok) {
      replayError = res.error;
      replaying = false;
      return;
    }
    const jobRunId = res.data.job_run_id;
    for (let attempt = 0; attempt < 30; attempt++) {
      await sleep(1000);
      const runsRes = await fetchJobRuns('rules_replay', 5);
      if (runsRes.ok) {
        const run = runsRes.data.find((r) => r.id === jobRunId);
        if (run && run.status !== 'running') {
          replayResult = { status: run.status, error: run.error, ...(run.stats ?? {}) };
          break;
        }
      }
    }
    if (!replayResult) {
      replayError = 'Le rejeu prend plus de temps que prévu — vérifie /admin/jobs plus tard.';
    }
    replaying = false;
    await loadCategoriesAndRules();
  }

  // Lus depuis window.location (site prérendu statique) : uniquement côté
  // client, au retour de redirection Enable Banking.
  let connectedParam = $state<string | null>(null);
  let errorParam = $state<string | null>(null);

  async function loadAll() {
    loading = true;
    loadError = null;
    const [connRes, aspspRes, jobsRes] = await Promise.all([
      fetchConnections(),
      fetchASPSPs('FR'),
      fetchJobRuns('bank_sync', 5)
    ]);

    if (connRes.ok) {
      connections = connRes.data;
    } else {
      loadError = connRes.error;
    }

    if (aspspRes.ok) {
      aspsps = aspspRes.data;
      const bourso = aspsps.find((a) => /boursorama|boursobank/i.test(a.name));
      selectedASPSP = bourso ? bourso.name : (aspsps[0]?.name ?? '');
    }

    if (jobsRes.ok) {
      jobRuns = jobsRes.data;
    }

    loading = false;
  }

  onMount(() => {
    const params = new URLSearchParams(window.location.search);
    connectedParam = params.get('connected');
    errorParam = params.get('error');
    // Retour de consentement bancaire : la page Connexions s'impose.
    if (connectedParam || errorParam) section = 'connexions';
    void loadAll();
    void loadSettings();
    void loadCategoriesAndRules();
    void loadAssets();
    void loadLiabilities();
    void loadEntities();
    void loadAccounts();
  });

  function reconnect(conn: ConnectionSummary) {
    const slug = entities.find((e) => e.id === conn.entity_id)?.slug;
    if (slug === 'perso' || slug === 'sasu') selectedEntity = slug;
    selectedASPSP = conn.aspsp_name;
    document.getElementById('bank-entity')?.focus();
  }

  async function connect() {
    if (!selectedASPSP) return;
    connecting = true;
    connectError = null;
    const res = await createConnection(
      selectedASPSP,
      selectedEntity,
      showPSUTypeSelector ? selectedPSUType : undefined
    );
    if (res.ok) {
      window.location.href = res.data.auth_url;
    } else {
      connectError = res.error;
      connecting = false;
    }
  }

  /** Annonce, AVANT confirmation, le sort exact des comptes (jamais de perte
   * d'historique financier silencieuse). */
  function deleteConfirmMessage(conn: ConnectionSummary): string {
    const kept = conn.accounts_with_history_count;
    const removed = conn.accounts_count - conn.accounts_with_history_count;
    const parts: string[] = [];
    if (kept > 0) {
      parts.push(
        kept > 1
          ? `${kept.toLocaleString('fr-FR')} comptes avec historique seront conservés et détachés`
          : `1 compte avec historique sera conservé et détaché`
      );
    }
    if (removed > 0) {
      parts.push(
        removed > 1
          ? `${removed.toLocaleString('fr-FR')} comptes sans historique seront supprimés`
          : `1 compte sans historique sera supprimé`
      );
    }
    const fate = parts.length > 0 ? parts.join(', ') + '.' : 'Aucun compte rattaché.';
    return `Suppression définitive de la connexion à ${conn.aspsp_name}. ${fate} Confirmer ?`;
  }

  function requestAction(id: string, kind: 'revoke' | 'delete') {
    confirmAction = { id, kind };
  }

  function cancelAction() {
    confirmAction = null;
  }

  async function confirmActionNow() {
    if (!confirmAction) return;
    const { id, kind } = confirmAction;
    actionPendingId = id;
    const res = kind === 'revoke' ? await revokeConnection(id) : await deleteConnection(id);
    actionPendingId = null;
    confirmAction = null;
    if (res.ok) {
      await loadAll();
    }
  }

  async function runNow() {
    triggering = true;
    triggerError = null;
    const res = await triggerJob('bank_sync');
    if (!res.ok) {
      triggerError = res.error;
    }
    triggering = false;
    await loadAll();
  }

  function statusLabel(status: string): string {
    switch (status) {
      case 'pending':
        return 'En attente';
      case 'active':
        return 'Active';
      case 'expiring':
        return 'Expire bientôt';
      case 'expired':
        return 'Expirée';
      case 'revoked':
        return 'Révoquée';
      case 'error':
        return 'Erreur';
      default:
        return status;
    }
  }

  function statusClass(status: string): string {
    if (status === 'active') return 'ok';
    if (status === 'pending' || status === 'expiring') return 'degraded';
    return 'error';
  }

  function jobStatusClass(status: string): string {
    if (status === 'success') return 'ok';
    if (status === 'running') return 'degraded';
    return 'error';
  }

  function jobStatusLabel(status: string): string {
    switch (status) {
      case 'success':
        return 'Réussie';
      case 'running':
        return 'En cours';
      case 'pending':
        return 'En attente';
      default:
        return 'Échouée';
    }
  }

  function categoryKindLabel(kind: string): string {
    switch (kind) {
      case 'expense':
        return 'Dépense';
      case 'income':
        return 'Revenu';
      case 'transfer':
        return 'Virement';
      case 'tax':
        return 'Fiscalité';
      case 'internal':
        return 'Interne';
      case 'reimbursement':
        return 'Remboursement';
      default:
        return kind;
    }
  }

  function assetKindLabel(kind: string): string {
    switch (kind) {
      case 'real_estate':
        return 'Immobilier';
      case 'life_insurance':
        return 'Assurance-vie';
      case 'pea':
        return 'PEA';
      case 'crypto':
        return 'Crypto';
      case 'other':
        return 'Autre';
      default:
        return kind;
    }
  }

  function accountKindLabel(kind: string): string {
    switch (kind) {
      case 'checking':
        return 'Courant';
      case 'savings':
        return 'Épargne';
      case 'loan':
        return 'Prêt';
      case 'card':
        return 'Carte';
      case 'investment':
        return 'Placement';
      default:
        return 'Autre';
    }
  }

  function sourceLabel(source: string): string {
    switch (source) {
      case 'manual':
        return 'saisie manuelle';
      case 'computed':
        return 'calculée';
      case 'bank':
        return 'banque';
      default:
        return source;
    }
  }

  // Traduit les codes ?error=... du callback en message compréhensible.
  function errorMessage(code: string): string {
    switch (code) {
      case 'aucun_compte':
        return "Session autorisée mais aucun compte accessible. Vérifie que les comptes de cette banque sont liés à l'application dans le portail Enable Banking (production restreinte).";
      case 'autorisation_invalide':
        return 'Le lien de connexion a expiré ou a déjà été utilisé.';
      case 'session_echouee':
        return "L'échange avec la banque a échoué après autorisation.";
      case 'indisponible':
        return 'Fonctionnalité bancaire momentanément indisponible.';
      default:
        return `La connexion bancaire a échoué (${code}).`;
    }
  }
</script>

<svelte:head>
  <title>Réglages — FireBudget</title>
</svelte:head>

<h1>Réglages des systèmes</h1>

{#if connectedParam}
  <div class="banner ok">
    Connexion à <strong>{connectedParam}</strong> établie. La synchronisation initiale est en cours.
  </div>
{/if}
{#if errorParam}
  <div class="banner error">{errorMessage(errorParam)} Réessaie depuis « Connecter une banque ».</div>
{/if}

<div class="sys">
  <nav class="sys-nav" aria-label="Sections des réglages">
    {#each sections as s (s.id)}
      <button
        type="button"
        class="sys-nav-item"
        class:active={section === s.id}
        aria-current={section === s.id ? 'true' : undefined}
        onclick={() => (section = s.id)}
      >
        {s.label}
      </button>
    {/each}
  </nav>

  <div class="sys-page">
    {#if section === 'connexions'}
      <section class="instr">
        <h2>Connexions bancaires</h2>
        {#if retryMessage}<p role="status">{retryMessage}</p>{/if}
        {#if retryError}<p class="banner error" role="alert">{retryError}</p>{/if}

        {#if loading}
          <p class="loading-note">Chargement…</p>
        {:else if loadError}
          <p><span class="status-badge error">Erreur</span> {loadError}</p>
        {:else if connections.length === 0}
          <p class="placeholder-note">Aucune connexion bancaire pour l’instant.</p>
        {:else}
          <table class="data-table">
            <thead>
              <tr>
                <th>Banque</th>
                <th>Statut</th>
                <th class="col-md">Échéance</th>
                <th class="col-md">Comptes</th>
                <th class="col-md">Dernière sync</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {#each connections as conn (conn.id)}
                <tr>
                  <td>{conn.aspsp_name}</td>
                  <td><span class="status-badge {statusClass(conn.status)}">{statusLabel(conn.status)}</span></td>
                  <td class="col-md mono">{frDate(conn.valid_until)}</td>
                  <td class="col-md mono">{conn.accounts_count}</td>
                  <td class="col-md mono">{frDateTime(conn.last_sync_at)}</td>
                  <td class="actions-cell">
                    {#if confirmAction && confirmAction.id === conn.id}
                      <span class="confirm-text">
                        {confirmAction.kind === 'delete'
                          ? deleteConfirmMessage(conn)
                          : `Révoquer la connexion à ${conn.aspsp_name} ?`}
                      </span>
                      <button class="btn-danger" disabled={actionPendingId === conn.id} onclick={confirmActionNow}>
                        Confirmer
                      </button>
                      <button class="btn-ghost" onclick={cancelAction}>Annuler</button>
                    {:else}
                      {#if conn.status === 'expired'}
                        <span class="confirm-text">Nouveau consentement nécessaire : reconnecter la banque.</span>
                        <button class="btn-ghost btn-small" disabled={connecting} onclick={() => reconnect(conn)}>Reconnecter</button>
                      {:else if conn.status === 'error'}
                        <button class="btn-ghost btn-small retry" disabled={!!retrying} onclick={() => retry(conn)}>
                          Relancer la synchronisation
                        </button>
                      {:else if conn.status === 'active'}
                        <button class="btn-ghost btn-small" onclick={() => requestAction(conn.id, 'revoke')}>Révoquer</button>
                      {/if}
                      <button class="btn-danger-ghost btn-small" onclick={() => requestAction(conn.id, 'delete')}>Supprimer</button>
                    {/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}

        <h3>Connecter une banque</h3>
        <div class="form-row">
          <select id="bank-entity" bind:value={selectedEntity} disabled={connecting} aria-label="Entité">
            <option value="perso">Personnel</option>
            <option value="sasu">{entities.find((e) => e.slug === 'sasu')?.name || 'Pro'}</option>
          </select>
          <select bind:value={selectedASPSP} disabled={aspsps.length === 0 || connecting}>
            {#each aspsps as a (a.name)}
              <option value={a.name}>{a.name}</option>
            {/each}
          </select>
          {#if showPSUTypeSelector}
            <select bind:value={selectedPSUType} disabled={connecting} aria-label="Type de compte">
              <option value="personal">Compte personnel</option>
              <option value="business">Compte professionnel</option>
            </select>
          {/if}
          <button onclick={connect} disabled={!selectedASPSP || connecting}>
            {connecting ? 'Redirection…' : 'Connecter'}
          </button>
        </div>
        {#if connectError}
          <p><span class="status-badge error">Erreur</span> {connectError}</p>
        {/if}
      </section>
    {:else if section === 'fiscalite'}
      <section class="instr">
        <h2>Fiscalité</h2>
        {#if regime}
          <form onsubmit={saveSettings} oninput={() => (saved = false)}>
            <label class="form-row">
              Régime fiscal
              <select bind:value={regime} disabled={savingTax}>
                <option value="ir">IR (impôt sur le revenu, BNC)</option>
                <option value="is">IS (impôt sur les sociétés)</option>
              </select>
            </label>
            <p class="readout-note">BNC signifie bénéfices non commerciaux.</p>
            <label class="form-row">
              Taux de CSG (contribution sociale généralisée) en %
              <input inputmode="decimal" required pattern={ratePattern}
                title="Taux compris entre 0 et 100" bind:value={csg} disabled={savingTax} />
            </label>
            <label class="form-row">
              Taux de TVA (taxe sur la valeur ajoutée) en %
              <input inputmode="decimal" required pattern={ratePattern}
                title="Taux compris entre 0 et 100" bind:value={vat} disabled={savingTax} />
            </label>
            <p>À l'IR, FireBudget provisionne la CSG et aucun impôt sur les sociétés.</p>
            <button disabled={savingTax}>{savingTax ? 'Enregistrement…' : 'Enregistrer'}</button>
          </form>
        {:else if !taxError}
          <p class="loading-note">Chargement…</p>
        {/if}
        {#if saved}<p role="status">Réglages enregistrés.</p>{/if}
        {#if taxError}<p class="banner error" role="alert">{taxError}</p>{/if}
      </section>
    {:else if section === 'comptes'}
      <section class="instr">
        <h2>Comptes</h2>
        <!-- Renommage convivial : le nom brut renvoyé par la banque n'est
             pas toujours lisible — PATCH /api/v1/accounts/{id}. -->
        {#if accountsError}
          <p><span class="status-badge error">Erreur</span> {accountsError}</p>
        {/if}
        {#if accounts.length === 0}
          <p class="placeholder-note">Aucun compte pour l’instant.</p>
        {:else}
          <table class="data-table">
            <thead>
              <tr>
                <th>Banque</th>
                <th>Nom</th>
                <th class="col-md">Type</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {#each accounts as account (account.id)}
                {@const bank = connections.find((c) => c.id === account.connection_id)?.aspsp_name ?? 'Manuel'}
                <tr>
                  <td>{bank}</td>
                  <td>
                    <input
                      type="text"
                      bind:value={accountNameDrafts[account.id]}
                      disabled={savingAccountId === account.id}
                      aria-label="Nom du compte {bank}"
                    />
                  </td>
                  <td class="col-md">{accountKindLabel(account.kind)}</td>
                  <td class="actions-cell">
                    <button
                      class="btn-ghost btn-small"
                      disabled={savingAccountId === account.id ||
                        (accountNameDrafts[account.id] ?? '').trim() === account.name}
                      onclick={() => saveAccountName(account)}
                    >
                      {savingAccountId === account.id ? 'Enregistrement…' : 'Enregistrer'}
                    </button>
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}
      </section>
    {:else if section === 'syncs'}
      <section class="instr">
        <h2>Synchronisations</h2>
        {#if jobRuns.length === 0}
          <p class="placeholder-note">Aucune synchronisation exécutée pour l’instant.</p>
        {:else}
          <table class="data-table">
            <thead>
              <tr>
                <th>Exécution</th>
                <th>Statut</th>
              </tr>
            </thead>
            <tbody>
              {#each jobRuns as run (run.id)}
                <tr>
                  <td class="mono">{frDateTime(run.started_at)}</td>
                  <td>
                    <span class="status-badge {jobStatusClass(run.status)}">{jobStatusLabel(run.status)}</span>
                    {#if run.error}<span class="placeholder-note"> {run.error}</span>{/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}
        <div class="form-row">
          <button onclick={runNow} disabled={triggering}>
            {triggering ? 'Déclenchement…' : 'Synchroniser maintenant'}
          </button>
        </div>
        {#if triggerError}
          <p><span class="status-badge error">Erreur</span> {triggerError}</p>
        {/if}
      </section>
    {:else if section === 'categories'}
      <section class="instr">
        <h2>Catégories & règles</h2>

        {#if rulesError}
          <p><span class="status-badge error">Erreur</span> {rulesError}</p>
        {/if}

        <h3>Règles de catégorisation</h3>
        {#if categoryRules.length === 0}
          <p class="placeholder-note">Aucune règle pour l’instant.</p>
        {:else}
          <table class="data-table">
            <thead>
              <tr>
                <th class="num">Priorité</th>
                <th>Critères</th>
                <th>Catégorie</th>
                <th class="num">Hits</th>
                <th>Statut</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {#each categoryRules as r (r.id)}
                <tr>
                  <td class="num">{r.priority}</td>
                  <td>{ruleCriteriaSummary(r)}</td>
                  <td>{categoryName(r.category_id)}</td>
                  <td class="num">{r.hit_count.toLocaleString('fr-FR')}</td>
                  <td>
                    <span class="status-badge {r.is_active ? 'ok' : 'degraded'}">{r.is_active ? 'Active' : 'Inactive'}</span>
                  </td>
                  <td class="actions-cell">
                    {#if confirmDeleteRuleId === r.id}
                      <span class="confirm-text">Supprimer cette règle ?</span>
                      <button class="btn-danger" onclick={confirmDeleteRule}>Confirmer</button>
                      <button class="btn-ghost" onclick={() => (confirmDeleteRuleId = null)}>Annuler</button>
                    {:else}
                      <button class="btn-ghost btn-small" onclick={() => openEditRuleForm(r)}>Éditer</button>
                      <button class="btn-danger-ghost btn-small" onclick={() => (confirmDeleteRuleId = r.id)}>Supprimer</button>
                    {/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}

        {#if !ruleFormOpen}
          <div class="form-row">
            <input hidden type="file" accept=".json,application/json" bind:this={ruleFile} onchange={uploadRules} />
            <button class="btn-ghost" onclick={downloadRules} disabled={transferring}>Exporter les règles (JSON)</button>
            <button class="btn-ghost" onclick={() => ruleFile?.click()} disabled={transferring}>Importer</button>
            <button onclick={openNewRuleForm}>Ajouter une règle</button>
            <button class="btn-ghost" onclick={runReplay} disabled={replaying}>
              {replaying ? 'Rejeu en cours…' : 'Relancer le rejeu global'}
            </button>
          </div>
        {/if}

        {#if transferResult}<p role="status">{transferResult}</p>{/if}
        {#if replayError}
          <p><span class="status-badge error">Erreur</span> {replayError}</p>
        {/if}
        {#if replayResult}
          <dl class="status-list" style="margin-top: 0.7rem">
            <dt>Résultat du rejeu</dt>
            <dd>
              {plural(Number(replayResult.candidates_total ?? 0), 'candidate', 'candidates')},
              {plural(Number(replayResult.transfers_paired ?? 0), 'virement interne', 'virements internes')},
              {plural(Number(replayResult.rule_matched ?? 0), 'catégorisée par règle', 'catégorisées par règle')},
              {Number(replayResult.needs_review ?? 0).toLocaleString('fr-FR')} à revoir
            </dd>
          </dl>
        {/if}

        {#if ruleFormOpen}
          <div class="rule-form">
            <h4>{ruleEditingId ? 'Éditer la règle' : 'Nouvelle règle'}</h4>
            <label>
              Priorité (la plus basse gagne)
              <input type="number" bind:value={ruleDraft.priority} min="0" />
            </label>
            <label>
              Catégorie
              <select bind:value={ruleDraft.category_id}>
                <option value="">— choisir —</option>
                {#each categories as c (c.id)}
                  <option value={c.id}>{c.name}</option>
                {/each}
              </select>
            </label>
            <label>
              Contrepartie contient
              <input type="text" bind:value={ruleDraft.counterparty_pattern} placeholder="ex. EDF" />
            </label>
            <label>
              Libellé contient
              <input type="text" bind:value={ruleDraft.description_pattern} placeholder="ex. ELECTRICITE" />
            </label>
            <div class="form-row">
              <label>
                Montant min (absolu)
                <input type="text" bind:value={ruleDraft.amount_min} placeholder="ex. 10.00" />
              </label>
              <label>
                Montant max (absolu)
                <input type="text" bind:value={ruleDraft.amount_max} placeholder="ex. 200.00" />
              </label>
            </div>
            <label>
              <input type="checkbox" bind:checked={ruleDraft.is_active} /> Active
            </label>
            {#if ruleFormError}
              <p><span class="status-badge error">Erreur</span> {ruleFormError}</p>
            {/if}
            <div class="form-row">
              <button onclick={saveRuleForm} disabled={ruleSaving || !ruleDraft.category_id}>
                {ruleSaving ? 'Enregistrement…' : 'Enregistrer'}
              </button>
              <button class="btn-ghost" onclick={closeRuleForm}>Annuler</button>
            </div>
          </div>
        {/if}

        <h3>Catégories</h3>
        {#if categories.length === 0}
          <p class="placeholder-note">Aucune catégorie.</p>
        {:else}
          <table class="data-table">
            <thead>
              <tr>
                <th>Nom</th>
                <th>Slug</th>
                <th>Type</th>
              </tr>
            </thead>
            <tbody>
              {#each categories as c (c.id)}
                <tr>
                  <td>{c.name}</td>
                  <td class="mono">{c.slug}</td>
                  <td><span class="category-badge {c.kind}">{categoryKindLabel(c.kind)}</span></td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}

        <div class="form-row">
          <input type="text" bind:value={newCategorySlug} placeholder="slug (ex. cadeaux)" />
          <input type="text" bind:value={newCategoryName} placeholder="Nom affiché" />
          <select bind:value={newCategoryKind}>
            <option value="expense">Dépense</option>
            <option value="income">Revenu</option>
            <option value="transfer">Virement</option>
            <option value="tax">Fiscalité</option>
            <option value="internal">Interne</option>
            <option value="reimbursement">Remboursement</option>
          </select>
          <button onclick={addCategory} disabled={creatingCategory || !newCategorySlug || !newCategoryName}>
            {creatingCategory ? 'Ajout…' : 'Ajouter'}
          </button>
        </div>
      </section>
    {:else if section === 'actifs'}
      <section class="instr">
        <h2>Actifs</h2>
        {#if assetsError}
          <p><span class="status-badge error">Erreur</span> {assetsError}</p>
        {/if}
        {#if assets.length === 0}
          <p class="placeholder-note">Aucun actif pour l’instant.</p>
        {:else}
          <table class="data-table">
            <thead>
              <tr>
                <th>Nom</th>
                <th>Type</th>
                <th>Devise</th>
                <th>Liquide</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {#each assets as a (a.id)}
                <tr>
                  <td>{a.name}</td>
                  <td>{assetKindLabel(a.kind)}</td>
                  <td class="mono">{a.currency}</td>
                  <td>{a.is_liquid ? 'Oui' : 'Non'}</td>
                  <td class="actions-cell">
                    {#if confirmDeleteAssetId === a.id}
                      <span class="confirm-text">Supprimer cet actif (et son historique de valorisations) ?</span>
                      <button class="btn-danger" onclick={confirmDeleteAsset}>Confirmer</button>
                      <button class="btn-ghost" onclick={() => (confirmDeleteAssetId = null)}>Annuler</button>
                    {:else}
                      <button class="btn-ghost btn-small" onclick={() => toggleAssetValuations(a.id)}
                        >{expandedAssetId === a.id ? 'Fermer' : 'Valorisations'}</button
                      >
                      <button class="btn-ghost btn-small" onclick={() => openEditAssetForm(a)}>Éditer</button>
                      <button class="btn-danger-ghost btn-small" onclick={() => (confirmDeleteAssetId = a.id)}>Supprimer</button>
                    {/if}
                  </td>
                </tr>
                {#if expandedAssetId === a.id}
                  <tr>
                    <td colspan="5">
                      <div class="rule-form">
                        <h4>Valorisations — {a.name}</h4>
                        {#if (assetValuations[a.id] ?? []).length === 0}
                          <p class="placeholder-note">Aucune valorisation saisie.</p>
                        {:else}
                          <table class="data-table">
                            <thead>
                              <tr>
                                <th>Date</th>
                                <th class="num">Valeur</th>
                                <th>Source</th>
                              </tr>
                            </thead>
                            <tbody>
                              {#each assetValuations[a.id] as v (v.id)}
                                <tr>
                                  <td class="mono">{frDate(v.valuation_date)}</td>
                                  <td class="num"><Amount value={formatMoney(v.value, a.currency)} /></td>
                                  <td>{sourceLabel(v.source)}</td>
                                </tr>
                              {/each}
                            </tbody>
                          </table>
                        {/if}
                        <div class="form-row">
                          <input type="date" bind:value={newValuationDate} aria-label="Date de la valorisation (jj/mm/aaaa)" />
                          <span class="field-hint" aria-hidden="true">jj/mm/aaaa</span>
                          <input type="text" bind:value={newValuationValue} placeholder="Valeur (ex. 150000.00)" />
                          <button onclick={() => addValuation(a.id)} disabled={valuationSaving || !newValuationValue.trim()}>
                            {valuationSaving ? 'Ajout…' : 'Ajouter une valorisation'}
                          </button>
                        </div>
                        {#if valuationError}
                          <p><span class="status-badge error">Erreur</span> {valuationError}</p>
                        {/if}
                      </div>
                    </td>
                  </tr>
                {/if}
              {/each}
            </tbody>
          </table>
        {/if}

        {#if !assetFormOpen}
          <div class="form-row">
            <button onclick={openNewAssetForm}>Ajouter un actif</button>
          </div>
        {/if}

        {#if assetFormOpen}
          <div class="rule-form">
            <h4>{assetEditingId ? 'Éditer l’actif' : 'Nouvel actif'}</h4>
            {#if !assetEditingId}
              <label>
                Entité
                <select bind:value={assetDraft.entity_id}>
                  <option value="">— choisir —</option>
                  {#each entities as e (e.id)}<option value={e.id}>{e.name}</option>{/each}
                </select>
              </label>
            {/if}
            <label>
              Nom
              <input type="text" bind:value={assetDraft.name} placeholder="ex. Appartement Reims" />
            </label>
            <div class="form-row">
              <label>
                Type
                <select bind:value={assetDraft.kind}>
                  <option value="real_estate">Immobilier</option>
                  <option value="life_insurance">Assurance-vie</option>
                  <option value="pea">PEA</option>
                  <option value="crypto">Crypto</option>
                  <option value="other">Autre</option>
                </select>
              </label>
              <label>
                Devise
                <input type="text" bind:value={assetDraft.currency} placeholder="EUR" />
              </label>
            </div>
            <label>
              <input type="checkbox" bind:checked={assetDraft.is_liquid} /> Liquide (compte pour la progression FIRE)
            </label>
            {#if assetFormError}
              <p><span class="status-badge error">Erreur</span> {assetFormError}</p>
            {/if}
            <div class="form-row">
              <button onclick={saveAssetForm} disabled={assetSaving || !assetDraft.name.trim()}>
                {assetSaving ? 'Enregistrement…' : 'Enregistrer'}
              </button>
              <button class="btn-ghost" onclick={() => (assetFormOpen = false)}>Annuler</button>
            </div>
          </div>
        {/if}
      </section>
    {:else if section === 'credits'}
      <section class="instr">
        <h2>Crédits</h2>
        {#if liabilitiesError}
          <p><span class="status-badge error">Erreur</span> {liabilitiesError}</p>
        {/if}
        {#if liabilities.length === 0}
          <p class="placeholder-note">Aucun crédit pour l’instant.</p>
        {:else}
          <table class="data-table">
            <thead>
              <tr>
                <th>Nom</th>
                <th class="num">Capital initial</th>
                <th class="num">Taux</th>
                <th class="num">Mensualité</th>
                <th>Début</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {#each liabilities as l (l.id)}
                <tr>
                  <td>{l.name}</td>
                  <td class="num"><Amount value={formatEUR(l.principal_initial)} /></td>
                  <td class="num">{(parseFloat(l.annual_rate) * 100).toFixed(2).replace('.', ',')} %</td>
                  <td class="num"><Amount value={formatMoney(l.monthly_payment, 'EUR')} /></td>
                  <td class="mono">{frDate(l.start_date)}</td>
                  <td class="actions-cell">
                    {#if confirmDeleteLiabilityId === l.id}
                      <span class="confirm-text">Supprimer ce crédit (et son historique) ?</span>
                      <button class="btn-danger" onclick={confirmDeleteLiability}>Confirmer</button>
                      <button class="btn-ghost" onclick={() => (confirmDeleteLiabilityId = null)}>Annuler</button>
                    {:else}
                      <button class="btn-ghost btn-small" onclick={() => toggleLiabilitySchedule(l.id)}
                        >{expandedLiabilityId === l.id ? 'Fermer' : 'Échéancier'}</button
                      >
                      <button class="btn-ghost btn-small" onclick={() => openEditLiabilityForm(l)}>Éditer</button>
                      <button class="btn-danger-ghost btn-small" onclick={() => (confirmDeleteLiabilityId = l.id)}>Supprimer</button>
                    {/if}
                  </td>
                </tr>
                {#if expandedLiabilityId === l.id}
                  <tr>
                    <td colspan="6">
                      <div class="rule-form">
                        <h4>Échéancier — {l.name}</h4>
                        {#if liabilityScheduleError[l.id]}
                          <p><span class="status-badge error">Erreur</span> {liabilityScheduleError[l.id]}</p>
                        {:else if (liabilitySchedules[l.id] ?? []).length > 0}
                          <details>
                            <summary
                              >{plural((liabilitySchedules[l.id] ?? []).length, 'échéance', 'échéances')} —
                              déplier</summary
                            >
                            <table class="data-table">
                              <thead>
                                <tr>
                                  <th class="num">Mois</th>
                                  <th>Date</th>
                                  <th class="num">Intérêts</th>
                                  <th class="num">Capital</th>
                                  <th class="num">Restant dû</th>
                                </tr>
                              </thead>
                              <tbody>
                                {#each liabilitySchedules[l.id] as row (row.month)}
                                  <tr>
                                    <td class="num">{row.month}</td>
                                    <td class="mono">{frDate(row.date)}</td>
                                    <td class="num"><Amount value={formatMoney(row.interest_paid, 'EUR')} /></td>
                                    <td class="num"><Amount value={formatMoney(row.principal_paid, 'EUR')} /></td>
                                    <td class="num"><Amount value={formatMoney(row.remaining_principal, 'EUR')} /></td>
                                  </tr>
                                {/each}
                              </tbody>
                            </table>
                          </details>
                        {/if}

                        <h4>Recalage manuel du restant dû</h4>
                        <p class="placeholder-note">
                          Le patrimoine affiché suit l'échéancier théorique ; ce recalage sert de référence et
                          n'ajuste pas (encore) le total.
                        </p>
                        {#if (liabilitySnapshots[l.id] ?? []).length > 0}
                          <table class="data-table">
                            <thead>
                              <tr>
                                <th>Date</th>
                                <th class="num">Restant dû</th>
                                <th>Source</th>
                              </tr>
                            </thead>
                            <tbody>
                              {#each liabilitySnapshots[l.id] as snap (snap.id)}
                                <tr>
                                  <td class="mono">{frDate(snap.snapshot_date)}</td>
                                  <td class="num"><Amount value={formatMoney(snap.remaining_principal, 'EUR')} /></td>
                                  <td>{sourceLabel(snap.source)}</td>
                                </tr>
                              {/each}
                            </tbody>
                          </table>
                        {/if}
                        <div class="form-row">
                          <input type="date" bind:value={recalDate} aria-label="Date du recalage (jj/mm/aaaa)" />
                          <span class="field-hint" aria-hidden="true">jj/mm/aaaa</span>
                          <input type="text" bind:value={recalValue} placeholder="Restant dû réel (ex. 95000.00)" />
                          <button onclick={() => saveRecalage(l.id)} disabled={recalSaving || !recalValue.trim()}>
                            {recalSaving ? 'Enregistrement…' : 'Recaler'}
                          </button>
                        </div>
                        {#if recalError}
                          <p><span class="status-badge error">Erreur</span> {recalError}</p>
                        {/if}
                      </div>
                    </td>
                  </tr>
                {/if}
              {/each}
            </tbody>
          </table>
        {/if}

        {#if !liabilityFormOpen}
          <div class="form-row">
            <button onclick={openNewLiabilityForm}>Ajouter un crédit</button>
          </div>
        {/if}

        {#if liabilityFormOpen}
          <div class="rule-form">
            <h4>{liabilityEditingId ? 'Éditer le crédit' : 'Nouveau crédit'}</h4>
            {#if !liabilityEditingId}
              <label>
                Entité
                <select bind:value={liabilityDraft.entity_id}>
                  <option value="">— choisir —</option>
                  {#each entities as e (e.id)}<option value={e.id}>{e.name}</option>{/each}
                </select>
              </label>
            {/if}
            <label>
              Nom
              <input type="text" bind:value={liabilityDraft.name} placeholder="ex. Prêt immobilier" />
            </label>
            <div class="form-row">
              <label>
                Capital initial (€)
                <input type="text" bind:value={liabilityDraft.principal_initial} placeholder="ex. 200000.00" />
              </label>
              <label>
                Taux annuel (ex. 0.033)
                <input type="text" bind:value={liabilityDraft.annual_rate} />
              </label>
            </div>
            <div class="form-row">
              <label>
                Mensualité (€)
                <input type="text" bind:value={liabilityDraft.monthly_payment} placeholder="ex. 1668.00" />
              </label>
              <label>
                Date de départ (jj/mm/aaaa)
                <input type="date" bind:value={liabilityDraft.start_date} />
              </label>
            </div>
            {#if liabilityFormError}
              <p><span class="status-badge error">Erreur</span> {liabilityFormError}</p>
            {/if}
            <div class="form-row">
              <button onclick={saveLiabilityForm} disabled={liabilitySaving || !liabilityDraft.name.trim()}>
                {liabilitySaving ? 'Enregistrement…' : 'Enregistrer'}
              </button>
              <button class="btn-ghost" onclick={() => (liabilityFormOpen = false)}>Annuler</button>
            </div>
          </div>
        {/if}
      </section>
    {/if}
  </div>
</div>

<style>
  .data-table .actions-cell:has(.retry),
  .data-table .actions-cell:has(.retry) button {
    white-space: normal;
  }

  /* Le panneau systèmes : nav verticale | page courante. */
  .sys {
    display: grid;
    grid-template-columns: 190px minmax(0, 1fr);
    gap: 0.9rem;
    align-items: start;
  }

  .sys-nav {
    display: flex;
    flex-direction: column;
    gap: 2px;
    position: sticky;
    top: 60px;
  }

  .sys-nav-item {
    justify-content: flex-start;
    background: transparent;
    border-color: transparent;
    color: var(--panel-ink-2);
    font-size: 0.71875rem;
    font-weight: 700;
    letter-spacing: 0.07em;
    text-transform: uppercase;
    padding: 0.45rem 0.6rem;
    border-left: 2px solid transparent;
    border-radius: 0 var(--radius) var(--radius) 0;
  }

  .sys-nav-item:hover:not(:disabled) {
    background: transparent;
    color: var(--panel-ink);
    border-color: transparent;
    border-left-color: var(--panel-line);
  }

  .sys-nav-item.active {
    color: var(--panel-accent);
    border-left-color: var(--panel-accent);
    background: transparent;
  }

  @media (max-width: 880px) {
    .sys {
      grid-template-columns: minmax(0, 1fr);
    }

    /* La nav devient une rangée défilante de touches. */
    .sys-nav {
      position: static;
      flex-direction: row;
      overflow-x: auto;
      gap: 0.3rem;
      padding-bottom: 0.2rem;
    }

    .sys-nav-item {
      white-space: nowrap;
      border-left: none;
      border-bottom: 2px solid transparent;
      border-radius: 0;
    }

    .sys-nav-item:hover:not(:disabled) {
      border-left: none;
      border-bottom-color: var(--panel-line);
    }

    .sys-nav-item.active {
      border-left: none;
      border-bottom-color: var(--panel-accent);
    }
  }
</style>
