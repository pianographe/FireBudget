// Client de l'API dynamique de FireBudget (V0 : /api/v1/admin/status ; V1 : flow
// bancaire Enable Banking — connexions, comptes, transactions, jobs).

export interface Degraded {
  banking: boolean;
  database: boolean;
}

export interface AdminStatus {
  version: string;
  git_sha: string;
  build_date: string;
  env: string;
  degraded: Degraded;
  migrations_applied: string[];
}

export interface AdminStatusEnvelope {
  data: AdminStatus;
}

/**
 * Récupère l'état interne de FireBudget. Ne lève jamais : en cas d'échec réseau ou
 * HTTP, renvoie null — la page appelante affiche alors un état "injoignable"
 * au lieu de planter (le front est prérendu statique, cet appel se fait
 * uniquement côté client au chargement).
 */
export async function fetchAdminStatus(): Promise<AdminStatus | null> {
  try {
    const res = await fetch('/api/v1/admin/status', { headers: { Accept: 'application/json' } });
    if (!res.ok) return null;
    const body = (await res.json()) as AdminStatusEnvelope;
    return body.data;
  } catch {
    return null;
  }
}

// --- V1 : flow bancaire Enable Banking -------------------------------------

export interface ASPSP {
  name: string;
  country: string;
  logo?: string;
  maximum_consent_validity?: number;
  /** psu_types : types de PSU supportés par la banque ("personal"/"business").
   * Un sélecteur n'a de sens dans l'UI que si les deux sont présents — une
   * banque business-only (Swan) n'en liste qu'un seul, imposé côté serveur. */
  psu_types?: string[];
}

export interface ConnectionSummary {
  id: string;
  entity_id: string;
  aspsp_name: string;
  aspsp_country: string;
  display_name?: string;
  status: 'pending' | 'active' | 'expiring' | 'expired' | 'revoked' | 'error';
  valid_until?: string;
  authorized_at?: string;
  last_sync_at?: string;
  last_error?: string;
  created_at: string;
  updated_at: string;
  accounts_count: number;
  /** accounts_with_history_count : parmi accounts_count, combien ont au moins
   * une transaction enregistrée — sert à annoncer, avant confirmation d'une
   * suppression définitive, combien de comptes seront détachés/préservés
   * (accounts_with_history_count) contre supprimés
   * (accounts_count - accounts_with_history_count). */
  accounts_with_history_count: number;
}

export interface Account {
  id: string;
  entity_id: string;
  connection_id?: string;
  eb_account_uid?: string;
  name: string;
  iban?: string;
  currency: string;
  kind: 'checking' | 'savings' | 'loan' | 'card' | 'investment' | 'other';
  is_active: boolean;
  created_at: string;
}

export interface Transaction {
  id: string;
  account_id: string;
  status: 'booked' | 'pending';
  /** booking_date : nullable (bug prod 2026-08-03) — une transaction pending
   * sur une carte à débit différé n'a pas encore de date de comptabilisation
   * côté banque. Toujours vérifier avant affichage (cf. transactions/+page.svelte). */
  booking_date: string | null;
  value_date?: string;
  amount: string;
  currency: string;
  counterparty?: string;
  description?: string;
  eb_entry_reference?: string;
  category_id?: string;
  categorized_by?: string;
  rule_id?: string;
  needs_review: boolean;
  /** transfer_peer_id (V2) : id de l'autre jambe si cette transaction est un
   * virement interne détecté automatiquement. */
  transfer_peer_id?: string;
  /** account_name/bank/entity_slug (2026-08-06, LOT B) : présents UNIQUEMENT
   * sur les réponses de GET /transactions (JOIN côté serveur) — absents des
   * réponses PATCH/unpair (qui renvoient la transaction "nue"). Le front NE
   * DOIT JAMAIS remplacer wholesale une ligne enrichie par une réponse PATCH
   * (perdrait ces trois champs) : toujours un merge `{ ...existing, ...patch }`
   * — cf. onCategoryChange/onUnpair dans transactions/+page.svelte. */
  account_name?: string;
  bank?: string;
  entity_slug?: string;
  created_at: string;
  updated_at: string;
}

export interface JobRun {
  id: string;
  job_name: string;
  started_at: string;
  finished_at?: string;
  status: 'running' | 'success' | 'error';
  error?: string;
  stats?: Record<string, unknown>;
}

export interface ApiError {
  error: string;
  code: string;
  request_id?: string;
}

/** ApiResult est le résultat uniforme des appels ci-dessous : jamais de throw,
 * toujours { ok, data } ou { ok: false, error } — la page appelante décide de
 * l'affichage (bandeau d'erreur, état vide, etc.) sans try/catch éparpillé. */
export type ApiResult<T> = { ok: true; data: T } | { ok: false; error: string; code?: string };

async function apiFetch<T>(input: string, init?: RequestInit, raw = false): Promise<ApiResult<T>> {
  try {
    const res = await fetch(input, {
      ...init,
      headers: { Accept: 'application/json', ...(init?.headers ?? {}) }
    });
    if (!res.ok) {
      let code: string | undefined;
      let message = `erreur HTTP ${res.status}`;
      try {
        const body = (await res.json()) as ApiError;
        code = body.code;
        if (body.error) message = body.error;
      } catch {
        // corps non-JSON : on garde le message générique
      }
      return { ok: false, error: message, code };
    }
    if (raw) return { ok: true, data: (await res.json()) as T };
    const body = (await res.json()) as { data: T };
    return { ok: true, data: body.data };
  } catch {
    return { ok: false, error: 'requête réseau échouée' };
  }
}

export function fetchASPSPs(country = 'FR'): Promise<ApiResult<ASPSP[]>> {
  return apiFetch<ASPSP[]>(`/api/v1/banking/aspsps?country=${encodeURIComponent(country)}`);
}

export function fetchConnections(): Promise<ApiResult<ConnectionSummary[]>> {
  return apiFetch<ConnectionSummary[]>('/api/v1/connections');
}

export function createConnection(
  aspspName: string,
  entitySlug: string,
  psuType?: 'personal' | 'business'
): Promise<ApiResult<{ auth_url: string }>> {
  const body: Record<string, string> = { aspsp_name: aspspName, entity_slug: entitySlug };
  if (psuType) body.psu_type = psuType;
  return apiFetch<{ auth_url: string }>('/api/v1/connections', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body)
  });
}

/** Révoque la session bancaire (statut -> revoked) : la ligne et l'historique
 * restent en base, contrairement à deleteConnection. */
export function revokeConnection(id: string): Promise<ApiResult<{ status: string }>> {
  return apiFetch<{ status: string }>(`/api/v1/connections/${encodeURIComponent(id)}/revoke`, {
    method: 'POST'
  });
}

/** Supprime DÉFINITIVEMENT la connexion : comptes sans historique supprimés,
 * comptes avec transactions détachés (historique préservé). */
export function deleteConnection(id: string): Promise<ApiResult<{ status: string }>> {
  return apiFetch<{ status: string }>(`/api/v1/connections/${encodeURIComponent(id)}`, {
    method: 'DELETE'
  });
}

export function fetchAccounts(): Promise<ApiResult<Account[]>> {
  return apiFetch<Account[]>('/api/v1/accounts');
}

/** renameAccount (2026-08-06, LOT B) : renommage convivial depuis /reglages. */
export function renameAccount(id: string, name: string): Promise<ApiResult<Account>> {
  return apiFetch<Account>(`/api/v1/accounts/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name })
  });
}

export interface TransactionsQuery {
  page?: number;
  perPage?: number;
  accountId?: string;
  from?: string;
  to?: string;
  q?: string;
  /** needsReview (V2) : filtre l'onglet "À revoir" du front /transactions. */
  needsReview?: boolean;
  /** entity (2026-08-06, LOT B) : segmented control Tous/Perso/Pro. */
  entity?: 'perso' | 'sasu';
}

export interface TransactionsPage {
  data: Transaction[];
  meta: { total: number; page: number; per_page: number };
}

export async function fetchTransactions(
  query: TransactionsQuery = {}
): Promise<ApiResult<TransactionsPage>> {
  const params = new URLSearchParams();
  params.set('page', String(query.page ?? 1));
  params.set('per_page', String(query.perPage ?? 50));
  if (query.accountId) params.set('account_id', query.accountId);
  if (query.from) params.set('from', query.from);
  if (query.to) params.set('to', query.to);
  if (query.q) params.set('q', query.q);
  if (query.needsReview !== undefined) params.set('needs_review', String(query.needsReview));
  if (query.entity) params.set('entity', query.entity);

  try {
    const res = await fetch(`/api/v1/transactions?${params.toString()}`, {
      headers: { Accept: 'application/json' }
    });
    if (!res.ok) {
      let message = `erreur HTTP ${res.status}`;
      try {
        const body = (await res.json()) as ApiError;
        if (body.error) message = body.error;
      } catch {
        // corps non-JSON
      }
      return { ok: false, error: message };
    }
    const body = (await res.json()) as TransactionsPage;
    return { ok: true, data: body };
  } catch {
    return { ok: false, error: 'requête réseau échouée' };
  }
}

export function fetchJobRuns(name = 'bank_sync', limit = 5, signal?: AbortSignal): Promise<ApiResult<JobRun[]>> {
  return apiFetch<JobRun[]>(`/api/v1/admin/jobs?name=${encodeURIComponent(name)}&limit=${limit}`, { signal });
}

export function triggerJob(name = 'bank_sync'): Promise<ApiResult<{ job_run_id: string }>> {
  return apiFetch<{ job_run_id: string }>(`/api/v1/admin/jobs/${encodeURIComponent(name)}/run`, {
    method: 'POST'
  });
}

// --- V2 : catégories, règles, preview, FX, catégorisation ------------------

export interface Category {
  id: string;
  parent_id?: string;
  slug: string;
  name: string;
  kind: 'expense' | 'income' | 'transfer' | 'tax' | 'internal' | 'reimbursement';
}

export interface CategoryRule {
  id: string;
  priority: number;
  category_id: string;
  counterparty_pattern?: string;
  description_pattern?: string;
  amount_min?: string;
  amount_max?: string;
  account_id?: string;
  entity_id?: string;
  is_active: boolean;
  hit_count: number;
  created_at: string;
}

/** CategoryRuleDraft : forme envoyée à POST/PATCH/preview — mêmes champs que
 * CategoryRule moins les champs calculés côté serveur (id, hit_count, created_at). */
export interface CategoryRuleDraft {
  priority: number;
  category_id: string;
  counterparty_pattern?: string;
  description_pattern?: string;
  amount_min?: string;
  amount_max?: string;
  account_id?: string;
  entity_id?: string;
  is_active?: boolean;
}

export function fetchCategories(): Promise<ApiResult<Category[]>> {
  return apiFetch<Category[]>('/api/v1/categories');
}

export function createCategory(
  slug: string,
  name: string,
  kind: Category['kind']
): Promise<ApiResult<Category>> {
  return apiFetch<Category>('/api/v1/categories', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ slug, name, kind })
  });
}

export function updateCategory(
  id: string,
  name: string,
  kind: Category['kind']
): Promise<ApiResult<Category>> {
  return apiFetch<Category>(`/api/v1/categories/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name, kind })
  });
}

/** deleteCategory : 409 CATEGORY_IN_USE si des transactions/règles/sous-catégories
 * y sont encore rattachées — l'appelant affiche res.error dans ce cas. */
export function deleteCategory(id: string): Promise<ApiResult<{ status: string }>> {
  return apiFetch<{ status: string }>(`/api/v1/categories/${encodeURIComponent(id)}`, {
    method: 'DELETE'
  });
}

export function fetchCategoryRules(): Promise<ApiResult<CategoryRule[]>> {
  return apiFetch<CategoryRule[]>('/api/v1/category-rules');
}

export function createCategoryRule(draft: CategoryRuleDraft): Promise<ApiResult<CategoryRule>> {
  return apiFetch<CategoryRule>('/api/v1/category-rules', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}

/** updateCategoryRule REMPLACE l'intégralité des critères (pas un patch
 * partiel) — cf. repository.UpdateCategoryRule côté serveur : toujours
 * envoyer la définition complète, jamais seulement le champ modifié. */
export function updateCategoryRule(
  id: string,
  draft: CategoryRuleDraft
): Promise<ApiResult<CategoryRule>> {
  return apiFetch<CategoryRule>(`/api/v1/category-rules/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}

export function deleteCategoryRule(id: string): Promise<ApiResult<{ status: string }>> {
  return apiFetch<{ status: string }>(`/api/v1/category-rules/${encodeURIComponent(id)}`, {
    method: 'DELETE'
  });
}

export interface PreviewSample {
  id: string;
  account_id: string;
  counterparty?: string;
  description?: string;
  amount: string;
}

export interface PreviewResult {
  matched_count: number;
  sample: PreviewSample[];
}

/** previewCategoryRule évalue un brouillon de règle SANS l'enregistrer — sert
 * l'UX "créer une règle depuis une transaction" (modale de
 * transactions/+page.svelte) : l'utilisateur voit l'impact avant de valider. */
export function previewCategoryRule(draft: CategoryRuleDraft): Promise<ApiResult<PreviewResult>> {
  return apiFetch<PreviewResult>('/api/v1/category-rules/preview', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}

/** triggerRulesReplay : POST /api/v1/admin/rules/replay — même contrat que
 * triggerJob (202 + job_run_id, 409 si déjà en cours). */
export function triggerRulesReplay(): Promise<ApiResult<{ job_run_id: string }>> {
  return apiFetch<{ job_run_id: string }>('/api/v1/admin/rules/replay', { method: 'POST' });
}

/** patchTransactionCategory catégorise MANUELLEMENT une transaction —
 * categoryId=null décatégorise explicitement (needs_review repasse à true
 * côté serveur). */
export function patchTransactionCategory(
  id: string,
  categoryId: string | null
): Promise<ApiResult<Transaction>> {
  return apiFetch<Transaction>(`/api/v1/transactions/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ category_id: categoryId })
  });
}

/** unpairTransaction (M3, revue adversariale) dissocie une paire de virement
 * interne détectée à tort : NULLe le lien sur les DEUX jambes, la
 * transaction {id} redevient non catégorisée (needs_review=true) — un faux
 * positif ne doit jamais être irréparable depuis l'UI. */
export function unpairTransaction(id: string): Promise<ApiResult<Transaction>> {
  return apiFetch<Transaction>(`/api/v1/transactions/${encodeURIComponent(id)}/unpair`, {
    method: 'POST'
  });
}

export interface CategoryStat {
  category_id: string;
  category_slug: string;
  category_name: string;
  count: number;
  amount_sum: string;
}

export interface TransactionStats {
  total: number;
  categorized: number;
  needs_review: number;
  by_category: CategoryStat[];
  /** excluded_count (2026-08-07) : transactions catégorisées de devise
   * NON-EUR sur la même fenêtre — EXCLUES de by_category (jamais additionnées
   * telles quelles comme si leur montant brut était en euros, cf. bug prod
   * "dépenses nettes 9 430 926 €"). */
  excluded_count: number;
  /** inter_entity_excluded_count (2026-08-07, "rémunération gonfle le
   * consolidé") : transactions EUR catégorisées sur une catégorie
   * inter_entity (remuneration/remuneration-recue) EXCLUES de by_category —
   * UNIQUEMENT quand aucun filtre entity n'est passé à fetchTransactionStats
   * (scope "Tous" ; 0 sinon, les deux jambes comptent alors normalement pour
   * leur entité). */
  inter_entity_excluded_count: number;
}

export function fetchTransactionStats(
  from?: string,
  to?: string,
  entity?: 'perso' | 'sasu'
): Promise<ApiResult<TransactionStats>> {
  const params = new URLSearchParams();
  if (from) params.set('from', from);
  if (to) params.set('to', to);
  if (entity) params.set('entity', entity);
  const qs = params.toString();
  return apiFetch<TransactionStats>(`/api/v1/transactions/stats${qs ? `?${qs}` : ''}`);
}

export interface FxRate {
  id: string;
  rate_date: string;
  base: string;
  quote: string;
  rate: string;
  source: string;
}

export function fetchFxLatest(): Promise<ApiResult<FxRate[]>> {
  return apiFetch<FxRate[]>('/api/v1/fx/latest');
}

// --- V3 : patrimoine, actifs/passifs, FIRE, pro -----------------------------

export interface Entity {
  id: string;
  slug: string;
  name: string;
  kind: 'personal' | 'company';
}

export function fetchEntities(): Promise<ApiResult<Entity[]>> {
  return apiFetch<Entity[]>('/api/v1/entities');
}

export interface Asset {
  id: string;
  entity_id: string;
  name: string;
  kind: 'real_estate' | 'life_insurance' | 'pea' | 'crypto' | 'other';
  currency: string;
  is_liquid: boolean;
  notes?: string;
  created_at: string;
}

export interface AssetDraft {
  entity_id: string;
  name: string;
  kind: Asset['kind'];
  currency: string;
  is_liquid: boolean;
  notes?: string;
}

export interface AssetValuation {
  id: string;
  asset_id: string;
  valuation_date: string;
  value: string;
  source: string;
}

export function fetchAssets(): Promise<ApiResult<Asset[]>> {
  return apiFetch<Asset[]>('/api/v1/assets');
}
export function createAsset(draft: AssetDraft): Promise<ApiResult<Asset>> {
  return apiFetch<Asset>('/api/v1/assets', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}
export function updateAsset(id: string, draft: AssetDraft): Promise<ApiResult<Asset>> {
  return apiFetch<Asset>(`/api/v1/assets/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}
export function deleteAsset(id: string): Promise<ApiResult<{ status: string }>> {
  return apiFetch<{ status: string }>(`/api/v1/assets/${encodeURIComponent(id)}`, { method: 'DELETE' });
}
export function fetchAssetValuations(assetId: string): Promise<ApiResult<AssetValuation[]>> {
  return apiFetch<AssetValuation[]>(`/api/v1/assets/${encodeURIComponent(assetId)}/valuations`);
}
export function createAssetValuation(
  assetId: string,
  date: string,
  value: string
): Promise<ApiResult<AssetValuation>> {
  return apiFetch<AssetValuation>(`/api/v1/assets/${encodeURIComponent(assetId)}/valuations`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ date, value })
  });
}

export interface Liability {
  id: string;
  entity_id: string;
  account_id?: string;
  name: string;
  kind: string;
  principal_initial: string;
  annual_rate: string;
  monthly_payment: string;
  start_date: string;
  end_date?: string;
}

export interface LiabilityDraft {
  entity_id: string;
  account_id?: string;
  name: string;
  kind?: string;
  principal_initial: string;
  annual_rate: string;
  monthly_payment: string;
  start_date: string;
  end_date?: string;
}

export interface ScheduleRow {
  month: number;
  date: string;
  interest_paid: string;
  principal_paid: string;
  remaining_principal: string;
}

export interface LiabilitySnapshot {
  id: string;
  liability_id: string;
  snapshot_date: string;
  remaining_principal: string;
  source: 'computed' | 'manual' | 'bank';
}

export function fetchLiabilities(): Promise<ApiResult<Liability[]>> {
  return apiFetch<Liability[]>('/api/v1/liabilities');
}
export function createLiability(draft: LiabilityDraft): Promise<ApiResult<Liability>> {
  return apiFetch<Liability>('/api/v1/liabilities', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}
export function updateLiability(id: string, draft: LiabilityDraft): Promise<ApiResult<Liability>> {
  return apiFetch<Liability>(`/api/v1/liabilities/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}
export function deleteLiability(id: string): Promise<ApiResult<{ status: string }>> {
  return apiFetch<{ status: string }>(`/api/v1/liabilities/${encodeURIComponent(id)}`, { method: 'DELETE' });
}
/** fetchLiabilitySchedule : 400 PAYMENT_TOO_LOW si la mensualité enregistrée
 * ne couvre pas les intérêts (cf. internal/services/fire/loan.go) — l'appelant
 * affiche res.error dans ce cas plutôt qu'un échéancier vide silencieux. */
export function fetchLiabilitySchedule(id: string): Promise<ApiResult<ScheduleRow[]>> {
  return apiFetch<ScheduleRow[]>(`/api/v1/liabilities/${encodeURIComponent(id)}/schedule`);
}
export function fetchLiabilitySnapshots(id: string): Promise<ApiResult<LiabilitySnapshot[]>> {
  return apiFetch<LiabilitySnapshot[]>(`/api/v1/liabilities/${encodeURIComponent(id)}/snapshots`);
}
/** createLiabilitySnapshot pose un recalage MANUEL (source='manual') —
 * protégé de tout écrasement ultérieur par le job automatique mensuel. */
export function createLiabilitySnapshot(
  id: string,
  date: string,
  remainingPrincipal: string
): Promise<ApiResult<LiabilitySnapshot>> {
  return apiFetch<LiabilitySnapshot>(`/api/v1/liabilities/${encodeURIComponent(id)}/snapshots`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ date, remaining_principal: remainingPrincipal })
  });
}

export interface NetWorthSnapshot {
  id: string;
  snapshot_date: string;
  entity_id?: string;
  assets_total: string;
  liabilities_total: string;
  net: string;
}

export interface AccountDetail {
  account_id: string;
  name: string;
  currency: string;
  balance: string;
  balance_eur: string;
  unconverted: boolean;
  /** last_balance_date (F3, correctif review V3) : date du solde retenu — un
   * compte dont le solde date de plus de 7 jours est affiché "désynchronisé". */
  last_balance_date: string;
  /** kind (2026-08-06, drill-down patrimoine) : checking|savings|loan|card|
   * investment|other — sert à grouper les comptes en grandes masses
   * (cf. lib/netWorthMasses.ts). */
  kind: Account['kind'];
}

export interface AssetDetail {
  asset_id: string;
  name: string;
  currency: string;
  is_liquid: boolean;
  value: string;
  value_eur: string;
  /** kind (2026-08-06, drill-down patrimoine) : real_estate|life_insurance|
   * pea|crypto|other. */
  kind: Asset['kind'];
}

export interface LiabilityDetail {
  liability_id: string;
  name: string;
  remaining_principal: string;
}

export interface EntityBreakdown {
  assets_total: string;
  liabilities_total: string;
  net: string;
  accounts: AccountDetail[];
  assets: AssetDetail[];
  liabilities: LiabilityDetail[];
  unconverted_count: number;
}

export interface NetWorthCurrent {
  date: string;
  by_entity: Record<string, EntityBreakdown>;
  consolidated: EntityBreakdown;
}

export function fetchNetWorthSeries(
  entity?: 'perso' | 'sasu' | 'consolidated',
  from?: string,
  to?: string
): Promise<ApiResult<NetWorthSnapshot[]>> {
  const params = new URLSearchParams();
  if (entity) params.set('entity', entity);
  if (from) params.set('from', from);
  if (to) params.set('to', to);
  const qs = params.toString();
  return apiFetch<NetWorthSnapshot[]>(`/api/v1/net-worth${qs ? `?${qs}` : ''}`);
}
export function fetchNetWorthCurrent(): Promise<ApiResult<NetWorthCurrent>> {
  return apiFetch<NetWorthCurrent>('/api/v1/net-worth/current');
}

export interface FireScenario {
  id: string;
  name: string;
  is_default: boolean;
  annual_expenses: string;
  withdrawal_rate: string;
  expected_return: string;
  inflation: string;
  monthly_savings_override?: string;
  created_at: string;
}

export interface FireScenarioDraft {
  name: string;
  is_default: boolean;
  annual_expenses: string;
  withdrawal_rate: string;
  expected_return: string;
  inflation: string;
  monthly_savings_override?: string;
}

export interface ProjectionYear {
  year: number;
  date: string;
  capital: string;
}

export interface ProjectionResponse {
  fire_number: string;
  years: ProjectionYear[];
  reached_date?: string;
  scenario: FireScenario;
  current_capital: string;
  progression: number;
  /** savings_excluded_count (G1, correctif review V3) : transactions non-EUR
   * exclues du calcul de l'épargne mensuelle moyenne observée (0 si le
   * scénario a un monthly_savings_override — aucune transaction consultée
   * dans ce cas). */
  savings_excluded_count: number;
}

export interface SavingsRatePoint {
  month: string;
  rate?: number;
  avg_12?: number;
  /** reimbursement_clamped (M4, correctif review V3) : remboursements > dépenses
   * ce mois-ci, dépense nette plafonnée à 0 plutôt que comptée comme un gain. */
  reimbursement_clamped?: boolean;
}

/** SavingsRateResponse (G1, correctif review V3) : la série est enveloppée
 * d'un compteur de transactions non-EUR exclues — jamais un tableau nu qui
 * masquerait silencieusement des transactions ignorées. */
export interface SavingsRateResponse {
  points: SavingsRatePoint[];
  excluded_count: number;
}

export function fetchFireScenarios(): Promise<ApiResult<FireScenario[]>> {
  return apiFetch<FireScenario[]>('/api/v1/fire/scenarios');
}
export function createFireScenario(draft: FireScenarioDraft): Promise<ApiResult<FireScenario>> {
  return apiFetch<FireScenario>('/api/v1/fire/scenarios', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}
export function updateFireScenario(id: string, draft: FireScenarioDraft): Promise<ApiResult<FireScenario>> {
  return apiFetch<FireScenario>(`/api/v1/fire/scenarios/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}
export function deleteFireScenario(id: string): Promise<ApiResult<{ status: string }>> {
  return apiFetch<{ status: string }>(`/api/v1/fire/scenarios/${encodeURIComponent(id)}`, { method: 'DELETE' });
}
export function fetchFireProjection(scenarioId?: string): Promise<ApiResult<ProjectionResponse>> {
  const qs = scenarioId ? `?scenario_id=${encodeURIComponent(scenarioId)}` : '';
  return apiFetch<ProjectionResponse>(`/api/v1/fire/projection${qs}`);
}
export function fetchSavingsRate(months = 24): Promise<ApiResult<SavingsRateResponse>> {
  return apiFetch<SavingsRateResponse>(`/api/v1/fire/savings-rate?months=${months}`);
}

export interface TaxProvision {
  id: string;
  entity_id: string;
  kind: 'vat' | 'csg' | 'is' | 'urssaf' | 'cfe' | 'other';
  period_start: string;
  period_end: string;
  amount: string;
  due_date: string;
  status: 'open' | 'paid';
  computed: boolean;
  paid_at: string | null;
  paid_amount: string | null;
  paid_transaction_id: string | null;
}

export interface TaxProvisionDraft {
  entity_id: string;
  kind: TaxProvision['kind'];
  period_start: string;
  period_end: string;
  amount: string;
  due_date: string;
  status?: 'open' | 'paid';
}

export interface Settings {
  tax_regime: 'ir' | 'is';
  vat_rate: string;
  csg_rate: string;
}

export interface AccountingSnapshot {
  extracted_at: string;
  balance: string;
  vat_due: string;
  csg_n: string;
  csg_n1: string;
  bnc: string;
  ik: string;
  monthly_revenue_ht: { month: string; amount: string }[];
}

export interface AccountingImport {
  extracted_at: string;
  balance_cents: number;
  vat_due_cents: number;
  csg_n_cents: number;
  csg_n1_cents: number;
  bnc_cents: number;
  ik_cents: number;
  monthly_revenue_ht: { month: string; cents: number }[];
}

export function importAccounting(raw: string) {
  return apiFetch<{ status: 'created' | 'replaced' | 'unchanged' }>('/api/v1/accounting/import', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: raw
  });
}

export function fetchAccountingLatest() {
  return apiFetch<AccountingSnapshot | null>('/api/v1/accounting/latest');
}

export function fetchSettings() {
  return apiFetch<Settings>('/api/v1/settings');
}

export function patchSettings(patch: Partial<Settings>) {
  return apiFetch<Settings>('/api/v1/settings', {
    method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(patch)
  });
}

export function retryConnection(id: string) {
  return apiFetch<{ job_id: string }>(`/api/v1/connections/${encodeURIComponent(id)}/retry`, { method: 'POST' });
}

export interface ProSummary {
  vat_rate: string;
  tax_regime: Settings['tax_regime'];
  revenue_ca_ht: string;
  revenue_ca_ttc: string;
  remuneration_bnc: string;
  remuneration_ik: string;
  provisions: TaxProvision[];
  accounting: AccountingSnapshot | null;
  ecarts: { metric: string; fire: string; accounting: string; delta: string }[];
  year: number;
  revenue_ca: string;
  remunerations: string;
  expenses_pro: string;
  swan_treasury: string;
  open_provisions: TaxProvision[];
  estimation_notice: string;
}

export function fetchProSummary(year?: number): Promise<ApiResult<ProSummary>> {
  const qs = year ? `?year=${year}` : '';
  return apiFetch<ProSummary>(`/api/v1/pro/summary${qs}`);
}

export function fetchTaxProvisions(entity?: 'perso' | 'sasu'): Promise<ApiResult<TaxProvision[]>> {
  const qs = entity ? `?entity=${entity}` : '';
  return apiFetch<TaxProvision[]>(`/api/v1/tax-provisions${qs}`);
}
export function createTaxProvision(draft: TaxProvisionDraft): Promise<ApiResult<TaxProvision>> {
  return apiFetch<TaxProvision>('/api/v1/tax-provisions', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}
export function updateTaxProvision(id: string, draft: TaxProvisionDraft): Promise<ApiResult<TaxProvision>> {
  return apiFetch<TaxProvision>(`/api/v1/tax-provisions/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(draft)
  });
}
export function deleteTaxProvision(id: string): Promise<ApiResult<{ status: string }>> {
  return apiFetch<{ status: string }>(`/api/v1/tax-provisions/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

export interface CategoryRuleTransfer {
  priority: number;
  category_slug: string;
  counterparty_pattern: string | null;
  description_pattern: string | null;
  amount_min: string | null;
  amount_max: string | null;
  entity_slug: string | null;
  account_id: string | null;
}

export function exportCategoryRules() {
  return apiFetch<CategoryRuleTransfer[]>('/api/v1/category-rules/export', undefined, true);
}

export function importCategoryRules(body: string) {
  return apiFetch<{ created: number; skipped: number }>('/api/v1/category-rules/import', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body
  }, true);
}
