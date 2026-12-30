package rules

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

// fakeProcessorRepo est un Repository en mémoire, fidèle aux invariants
// exercés par processor.go (categorized_by='manual' JAMAIS retouché,
// hit_count incrémenté en lot, hit_count posé atomiquement au replay
// uniquement sur succès — F6) — même esprit que
// internal/services/sync/fakes_test.go.
type fakeProcessorRepo struct {
	candidates map[uuid.UUID]*fakeTxn
	ibans      []AccountIBAN
	rules      []models.CategoryRule
	categories map[string]models.Category // slug -> category

	incrementCalls int // nombre d'APPELS à IncrementRuleHitCounts (pas la somme des deltas) — prouve le batching
	replaySetCalls int // nombre d'APPELS à ReplaySetRuleHitCounts (F6 : jamais si le replay échoue)

	jobRuns map[uuid.UUID]*fakeJobRun
}

type fakeTxn struct {
	Candidate
	CategoryID     *uuid.UUID
	CategorizedBy  string
	RuleID         *uuid.UUID
	NeedsReview    bool
	TransferPeerID *uuid.UUID
}

type fakeJobRun struct {
	Status string
	Error  string
	Stats  []byte
}

func newFakeProcessorRepo() *fakeProcessorRepo {
	return &fakeProcessorRepo{
		candidates: map[uuid.UUID]*fakeTxn{},
		categories: map[string]models.Category{},
		jobRuns:    map[uuid.UUID]*fakeJobRun{},
	}
}

// addUncategorized enregistre un candidat non catégorisé. Status par défaut
// "booked" si non renseigné par l'appelant (les tests G1 qui veulent un
// candidat "pending" le posent explicitement sur le Candidate avant l'appel).
func (f *fakeProcessorRepo) addUncategorized(c Candidate) {
	if c.Status == "" {
		c.Status = "booked"
	}
	f.candidates[c.ID] = &fakeTxn{Candidate: c, NeedsReview: true}
}

func (f *fakeProcessorRepo) addManual(c Candidate, categoryID uuid.UUID) {
	if c.Status == "" {
		c.Status = "booked"
	}
	f.candidates[c.ID] = &fakeTxn{Candidate: c, CategoryID: &categoryID, CategorizedBy: "manual", NeedsReview: false}
}

func (f *fakeProcessorRepo) addRuleCategorized(c Candidate, categoryID, ruleID uuid.UUID) {
	if c.Status == "" {
		c.Status = "booked"
	}
	rid := ruleID
	f.candidates[c.ID] = &fakeTxn{Candidate: c, CategoryID: &categoryID, CategorizedBy: "rule", RuleID: &rid, NeedsReview: false}
}

// addAutoCategorized (2026-08-06, politique "révision par exception")
// enregistre un candidat déjà classé "divers"/"divers revenus" par le
// pipeline (categorized_by='auto', jamais de rule_id).
func (f *fakeProcessorRepo) addAutoCategorized(c Candidate, categoryID uuid.UUID) {
	if c.Status == "" {
		c.Status = "booked"
	}
	f.candidates[c.ID] = &fakeTxn{Candidate: c, CategoryID: &categoryID, CategorizedBy: "auto", NeedsReview: false}
}

func (f *fakeProcessorRepo) ListUncategorizedCandidates(ctx context.Context) ([]Candidate, error) {
	var out []Candidate
	for _, t := range f.candidates {
		if t.CategoryID == nil {
			out = append(out, t.Candidate)
		}
	}
	return out, nil
}

func (f *fakeProcessorRepo) ListReplayCandidates(ctx context.Context) ([]Candidate, error) {
	var out []Candidate
	resetIDs := map[uuid.UUID]bool{}
	for _, t := range f.candidates {
		if t.CategorizedBy == "manual" {
			continue // JAMAIS le lot replay, spec V2
		}
		if t.CategorizedBy == "rule" || t.CategorizedBy == "auto" || t.CategoryID == nil {
			out = append(out, t.Candidate)
			resetIDs[t.ID] = true
			// Remise à zéro immédiate, comme le vrai repository (SELECT+UPDATE
			// dans la même transaction) — le Processor retraite ensuite ce lot.
			t.CategoryID = nil
			t.CategorizedBy = ""
			t.RuleID = nil
			t.NeedsReview = true
			t.TransferPeerID = nil
		}
	}
	// M3 : nettoie aussi le lien inverse porté par une ligne HORS du lot
	// resetée (ex. déjà passée 'manual' entre-temps).
	for _, t := range f.candidates {
		if t.TransferPeerID != nil && resetIDs[*t.TransferPeerID] {
			t.TransferPeerID = nil
		}
	}
	return out, nil
}

func (f *fakeProcessorRepo) ListAccountIBANs(ctx context.Context) ([]AccountIBAN, error) {
	return f.ibans, nil
}

func (f *fakeProcessorRepo) ListActiveCategoryRules(ctx context.Context) ([]models.CategoryRule, error) {
	var out []models.CategoryRule
	for _, r := range f.rules {
		if r.IsActive {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeProcessorRepo) GetCategoryBySlug(ctx context.Context, slug string) (*models.Category, error) {
	c, ok := f.categories[slug]
	if !ok {
		return nil, errors.New("catégorie introuvable: " + slug)
	}
	return &c, nil
}

// ApplyCategorizations reproduit le garde M1 (jamais écraser une ligne déjà
// 'manual') — utile pour les tests qui simulent la course décrite par la
// revue adversariale. CategorizedBy vient DIRECTEMENT de l'update (2026-08-06)
// — jamais dérivé de CategoryID!=nil (qui confondrait 'rule' et 'auto').
func (f *fakeProcessorRepo) ApplyCategorizations(ctx context.Context, updates []CategorizationUpdate) error {
	for _, u := range updates {
		t, ok := f.candidates[u.TransactionID]
		if !ok || t.CategorizedBy == "manual" {
			continue
		}
		t.CategoryID = u.CategoryID
		t.RuleID = u.RuleID
		t.NeedsReview = u.NeedsReview
		t.CategorizedBy = u.CategorizedBy
	}
	return nil
}

func (f *fakeProcessorRepo) ApplyTransferPairs(ctx context.Context, pairs []TransferPairUpdate, categoryID uuid.UUID) error {
	for _, p := range pairs {
		legs := []uuid.UUID{p.LegA, p.LegB}
		peers := []uuid.UUID{p.LegB, p.LegA}
		for i, id := range legs {
			t, ok := f.candidates[id]
			if !ok || t.CategorizedBy == "manual" {
				continue
			}
			cat := categoryID
			peer := peers[i]
			t.CategoryID = &cat
			t.CategorizedBy = "rule"
			t.RuleID = nil
			t.NeedsReview = p.NeedsReview
			t.TransferPeerID = &peer
		}
	}
	return nil
}

func (f *fakeProcessorRepo) IncrementRuleHitCounts(ctx context.Context, counts map[uuid.UUID]int64) error {
	f.incrementCalls++
	for i := range f.rules {
		if delta, ok := counts[f.rules[i].ID]; ok {
			f.rules[i].HitCount += delta
		}
	}
	return nil
}

// ReplaySetRuleHitCounts reproduit la sémantique atomique du vrai repository
// (F6) : pose la valeur EXACTE pour toutes les règles (0 pour celles
// absentes de counts). Les tests F6 vérifient que cette méthode n'est PAS
// appelée quand categorize() échoue (replaySetCalls reste à 0).
func (f *fakeProcessorRepo) ReplaySetRuleHitCounts(ctx context.Context, counts map[uuid.UUID]int64) error {
	f.replaySetCalls++
	for i := range f.rules {
		if v, ok := counts[f.rules[i].ID]; ok {
			f.rules[i].HitCount = v
		} else {
			f.rules[i].HitCount = 0
		}
	}
	return nil
}

func (f *fakeProcessorRepo) StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error) {
	id := uuid.New()
	f.jobRuns[id] = &fakeJobRun{Status: "running"}
	return id, nil
}

func (f *fakeProcessorRepo) FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error {
	f.jobRuns[id] = &fakeJobRun{Status: status, Error: errMsg, Stats: stats}
	return nil
}

func newVirementCategory() (models.Category, uuid.UUID) {
	id := uuid.New()
	return models.Category{ID: id, Slug: virementInterneCategorySlug, Name: "Virement interne", Kind: "internal"}, id
}

// registerDiversCategories (2026-08-06) enregistre "divers"/"divers revenus"
// dans repo.categories — nécessaire dès qu'un test peut produire un candidat
// booked non matché/non apparié dans les bornes par défaut (20€/120j, cf.
// defaultReviewMinAmountCents/defaultReviewMaxAgeDays), sans quoi
// GetCategoryBySlug échoue (catégorie introuvable, comme en base réelle sans
// la migration 010).
func registerDiversCategories(repo *fakeProcessorRepo) (expenseID, incomeID uuid.UUID) {
	expenseID, incomeID = uuid.New(), uuid.New()
	repo.categories[diversExpenseCategorySlug] = models.Category{ID: expenseID, Slug: diversExpenseCategorySlug, Name: "Divers", Kind: "expense"}
	repo.categories[diversIncomeCategorySlug] = models.Category{ID: incomeID, Slug: diversIncomeCategorySlug, Name: "Divers revenus", Kind: "income"}
	return expenseID, incomeID
}

// day returns a stable date within same-day granularity, used across tests.
func procDay(n int) time.Time { return time.Date(2026, 8, n, 0, 0, 0, 0, time.UTC) }

func TestProcessor_ProcessUncategorized_TransferBeforeRules(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, virCatID := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	repo.ibans = []AccountIBAN{{AccountID: accB, IBAN: "FR7600000000000000000000002"}}
	// Une paire de virement interne (heuristique IBAN, même entité) qui, PAR
	// COÏNCIDENCE, matcherait aussi une règle très permissive (sans aucun
	// critère) — le détecteur doit gagner car il tourne AVANT le moteur de
	// règles (spec V2).
	legA := Candidate{
		ID: uuid.New(), AccountID: accA, EntityID: entity, Date: procDay(1), Amount: "-500.00",
		Description: "VIR FR76 0000 0000 0000 0000 0000 002",
	}
	legB := Candidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: procDay(1), Amount: "500.00"}
	repo.addUncategorized(legA)
	repo.addUncategorized(legB)

	catchAllCat := uuid.New()
	repo.rules = []models.CategoryRule{{ID: uuid.New(), Priority: 1, CategoryID: catchAllCat, IsActive: true}}

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.TransfersPaired != 1 {
		t.Errorf("TransfersPaired = %d, want 1", stats.TransfersPaired)
	}
	if stats.RuleMatched != 0 {
		t.Errorf("RuleMatched = %d, want 0 (les deux jambes doivent être consommées par le détecteur)", stats.RuleMatched)
	}
	for _, id := range []uuid.UUID{legA.ID, legB.ID} {
		got := repo.candidates[id]
		if got.CategoryID == nil || *got.CategoryID != virCatID {
			t.Errorf("transaction %v : category_id = %v, want %v (virement interne)", id, got.CategoryID, virCatID)
		}
		if got.CategorizedBy != "rule" {
			t.Errorf("transaction %v : categorized_by = %q, want rule", id, got.CategorizedBy)
		}
		if got.RuleID != nil {
			t.Errorf("transaction %v : rule_id = %v, want nil (virement interne, jamais une règle)", id, got.RuleID)
		}
	}
	// Heuristique IBAN, même entité : confiance haute, needs_review=false (G3).
	if repo.candidates[legA.ID].NeedsReview || repo.candidates[legB.ID].NeedsReview {
		t.Error("needs_review doit être false après appariement virement interne (heuristique IBAN)")
	}
}

func TestProcessor_ProcessUncategorized_RuleMatch_NeedsReviewOtherwise(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	catID := uuid.New()
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: catID, CounterpartyPattern: "NETFLIX", IsActive: true}
	repo.rules = []models.CategoryRule{rule}

	matched := Candidate{ID: uuid.New(), AccountID: uuid.New(), Date: time.Now(), Amount: "-15.99", Counterparty: "NETFLIX.COM"}
	unmatched := Candidate{ID: uuid.New(), AccountID: uuid.New(), Date: time.Now(), Amount: "-42.00", Counterparty: "INCONNU SARL"}
	repo.addUncategorized(matched)
	repo.addUncategorized(unmatched)

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.RuleMatched != 1 || stats.NeedsReview != 1 {
		t.Errorf("stats = %+v, want RuleMatched=1 NeedsReview=1", stats)
	}
	if repo.candidates[matched.ID].CategoryID == nil || *repo.candidates[matched.ID].CategoryID != catID {
		t.Error("transaction matchée : category_id incorrect")
	}
	if !repo.candidates[unmatched.ID].NeedsReview {
		t.Error("transaction non matchée : needs_review doit rester true")
	}

	// hit_count incrémenté EN BATCH : une seule transaction non catégorisée a
	// matché -> une seule invocation d'IncrementRuleHitCounts pour tout le lot
	// (jamais un appel par transaction — même s'il n'y en a qu'une ici, le test
	// ci-dessous avec plusieurs matches de la même règle prouve le batching réel).
	if repo.incrementCalls != 1 {
		t.Errorf("incrementCalls = %d, want 1", repo.incrementCalls)
	}
	if repo.rules[0].HitCount != 1 {
		t.Errorf("hit_count = %d, want 1", repo.rules[0].HitCount)
	}
}

func TestProcessor_ProcessUncategorized_HitCountBatchedNotPerTransaction(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	catID := uuid.New()
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: catID, CounterpartyPattern: "EDF", IsActive: true}
	repo.rules = []models.CategoryRule{rule}

	// 5 transactions matchent la MÊME règle dans un seul passage (toutes
	// négatives : aucun risque de coïncider avec le détecteur de virements,
	// qui exige un montant EXACTEMENT opposé).
	for i := 0; i < 5; i++ {
		repo.addUncategorized(Candidate{ID: uuid.New(), AccountID: uuid.New(), Date: time.Now(), Amount: "-10.00", Counterparty: "EDF"})
	}

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.RuleMatched != 5 {
		t.Fatalf("RuleMatched = %d, want 5", stats.RuleMatched)
	}
	// UN SEUL appel à IncrementRuleHitCounts pour les 5 matches (spec V2 :
	// "hit_count incrémenté en batch après application, pas par tx").
	if repo.incrementCalls != 1 {
		t.Errorf("incrementCalls = %d, want 1 (batché, pas 5)", repo.incrementCalls)
	}
	if repo.rules[0].HitCount != 5 {
		t.Errorf("hit_count = %d, want 5", repo.rules[0].HitCount)
	}
}

// TestProcessor_PendingNeverPaired (G1, revue adversariale) : un candidat
// pending, même parfaitement appariable (montant opposé, même entité, date
// proche, mot-clé), n'est JAMAIS retenu par le détecteur — seul le booked
// reste éligible aux règles/needs_review classique.
func TestProcessor_PendingNeverPaired(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	legA := Candidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Status: "booked", Date: procDay(1), Amount: "-500.00", Description: "VIR EPARGNE"}
	legB := Candidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Status: "pending", Date: procDay(1), Amount: "500.00", Description: "VIR RECU"}
	repo.addUncategorized(legA)
	repo.addUncategorized(legB)

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.TransfersPaired != 0 {
		t.Errorf("TransfersPaired = %d, want 0 (une jambe pending ne doit jamais être appariée)", stats.TransfersPaired)
	}
	if repo.candidates[legA.ID].TransferPeerID != nil || repo.candidates[legB.ID].TransferPeerID != nil {
		t.Error("transfer_peer_id posé alors qu'une jambe est pending")
	}
}

// TestProcessor_InterEntity_IBAN_NeverPaired (G2) : un match IBAN inter-
// entités (ex. la société -> perso) n'est PAS apparié — reste éligible aux
// règles métier (ex. "salaire"/"rémunération").
func TestProcessor_InterEntity_IBAN_NeverPaired(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	entitySASU, entityPerso := uuid.New(), uuid.New()
	accSASU, accPerso := uuid.New(), uuid.New()
	repo.ibans = []AccountIBAN{{AccountID: accPerso, IBAN: "FR7600000000000000000000009"}}

	legSASU := Candidate{
		ID: uuid.New(), AccountID: accSASU, EntityID: entitySASU, Status: "booked", Date: procDay(1), Amount: "-2500.00",
		Description: "VIR REMUNERATION FR76 0000 0000 0000 0000 0000 009",
	}
	legPerso := Candidate{ID: uuid.New(), AccountID: accPerso, EntityID: entityPerso, Status: "booked", Date: procDay(1), Amount: "2500.00"}
	repo.addUncategorized(legSASU)
	repo.addUncategorized(legPerso)

	// Règle "salaire" qui doit prendre le relais puisque le détecteur ne doit
	// PAS apparier (entités différentes).
	salaireCat := uuid.New()
	repo.rules = []models.CategoryRule{{ID: uuid.New(), Priority: 1, CategoryID: salaireCat, DescriptionPattern: "REMUNERATION", IsActive: true}}

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.TransfersPaired != 0 {
		t.Errorf("TransfersPaired = %d, want 0 (IBAN inter-entités, jamais apparié)", stats.TransfersPaired)
	}
	got := repo.candidates[legSASU.ID]
	if got.CategoryID == nil || *got.CategoryID != salaireCat {
		t.Errorf("transaction SASU->perso doit être catégorisée par la règle salaire, got %+v", got)
	}
}

// TestProcessor_InterEntity_AmountDate_NeverPaired (G2, heuristique b).
func TestProcessor_InterEntity_AmountDate_NeverPaired(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	entityA, entityB := uuid.New(), uuid.New()
	accA, accB := uuid.New(), uuid.New()
	legA := Candidate{ID: uuid.New(), AccountID: accA, EntityID: entityA, Status: "booked", Date: procDay(1), Amount: "-300.00", Description: "VIR DIVIDENDE"}
	legB := Candidate{ID: uuid.New(), AccountID: accB, EntityID: entityB, Status: "booked", Date: procDay(2), Amount: "300.00"}
	repo.addUncategorized(legA)
	repo.addUncategorized(legB)

	// Horloge figée sur la semaine des candidats : sans elle, les dates fixes
	// d'août 2026 finissent par dépasser le seuil de 120 jours et le pipeline
	// tente un classement « divers » que ce fake ne déclare pas.
	p := &Processor{Repo: repo, Logger: testLogger(), Now: func() time.Time { return procDay(6) }}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.TransfersPaired != 0 {
		t.Errorf("TransfersPaired = %d, want 0 (montant/date inter-entités, jamais apparié)", stats.TransfersPaired)
	}
}

// TestProcessor_HeuristicB_KeywordRequired_SetsNeedsReview (G3) : une paire
// montant/date de même entité, AVEC mot-clé de virement, est appariée mais
// needs_review=true (confiance plus faible que l'heuristique IBAN).
func TestProcessor_HeuristicB_KeywordRequired_SetsNeedsReview(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, virCatID := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	legA := Candidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Status: "booked", Date: procDay(1), Amount: "-300.00", Description: "VIR VERS LIVRET"}
	legB := Candidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Status: "booked", Date: procDay(2), Amount: "300.00"}
	repo.addUncategorized(legA)
	repo.addUncategorized(legB)

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.TransfersPaired != 1 {
		t.Fatalf("TransfersPaired = %d, want 1", stats.TransfersPaired)
	}
	for _, id := range []uuid.UUID{legA.ID, legB.ID} {
		got := repo.candidates[id]
		if got.CategoryID == nil || *got.CategoryID != virCatID {
			t.Errorf("%v : category_id incorrect", id)
		}
		if !got.NeedsReview {
			t.Errorf("%v : needs_review = false, want true (heuristique amount_date, confiance plus faible)", id)
		}
	}
}

// TestProcessor_HeuristicB_NoKeyword_NotPaired (G3) : coïncidence de montant
// et de date sans AUCUN indice textuel de virement — jamais appariée
// (exemple de la revue : -100€ resto / +100€ remboursement Vinted).
func TestProcessor_HeuristicB_NoKeyword_NotPaired(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	legA := Candidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Status: "booked", Date: procDay(1), Amount: "-100.00", Counterparty: "RESTAURANT LE BON REPAS"}
	legB := Candidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Status: "booked", Date: procDay(4), Amount: "100.00", Counterparty: "VINTED"}
	repo.addUncategorized(legA)
	repo.addUncategorized(legB)

	// Horloge figée sur la semaine des candidats : sans elle, les dates fixes
	// d'août 2026 finissent par dépasser le seuil de 120 jours et le pipeline
	// tente un classement « divers » que ce fake ne déclare pas.
	p := &Processor{Repo: repo, Logger: testLogger(), Now: func() time.Time { return procDay(6) }}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.TransfersPaired != 0 {
		t.Errorf("TransfersPaired = %d, want 0 (coïncidence sans mot-clé, jamais un virement)", stats.TransfersPaired)
	}
	if repo.candidates[legA.ID].TransferPeerID != nil || repo.candidates[legB.ID].TransferPeerID != nil {
		t.Error("transfer_peer_id posé alors qu'aucun indice textuel n'était présent")
	}
}

// TestProcessor_ZeroAmountNeverPaired (M4) : deux candidats à 0,00€ (typique
// d'une pré-autorisation carte) ne sont jamais appariés, même si "opposés"
// au sens signé (0 == -0).
func TestProcessor_ZeroAmountNeverPaired(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat
	_, diversIncomeID := registerDiversCategories(repo)

	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	legA := Candidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Status: "booked", Date: procDay(1), Amount: "0.00", Description: "VIR PRE-AUTORISATION"}
	legB := Candidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Status: "booked", Date: procDay(1), Amount: "0.00", Description: "VIR PRE-AUTORISATION"}
	repo.addUncategorized(legA)
	repo.addUncategorized(legB)

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.TransfersPaired != 0 {
		t.Errorf("TransfersPaired = %d, want 0 (montant 0,00 exclu de l'appariement)", stats.TransfersPaired)
	}
	// Non appariées, non matchées par une règle, montant sous le seuil (0 <
	// 20€ par défaut) : divers-éligibles (0 non négatif -> "divers revenus").
	for _, id := range []uuid.UUID{legA.ID, legB.ID} {
		got := repo.candidates[id]
		if got.CategorizedBy != categorizedByAuto || got.CategoryID == nil || *got.CategoryID != diversIncomeID {
			t.Errorf("%v = %+v, want categorized_by=auto, category=divers-revenus", id, got)
		}
	}
}

func TestProcessor_Replay_NeverTouchesManual(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	manualCatID := uuid.New()
	manual := Candidate{ID: uuid.New(), AccountID: uuid.New(), Date: time.Now(), Amount: "-1000.00", Counterparty: "VIREMENT SUSPECT"}
	repo.addManual(manual, manualCatID)

	// Une règle qui matcherait CETTE transaction si elle était rejouée — sert
	// à prouver que le replay ne la touche PAS (sinon categorized_by
	// deviendrait 'rule').
	repo.rules = []models.CategoryRule{{ID: uuid.New(), Priority: 1, CategoryID: uuid.New(), IsActive: true}}

	p := &Processor{Repo: repo, Logger: testLogger()}
	if err := p.RunReplay(context.Background()); err != nil {
		t.Fatalf("RunReplay: %v", err)
	}

	got := repo.candidates[manual.ID]
	if got.CategorizedBy != "manual" {
		t.Errorf("categorized_by = %q, want manual (JAMAIS touché par un replay)", got.CategorizedBy)
	}
	if got.CategoryID == nil || *got.CategoryID != manualCatID {
		t.Error("category_id manuel modifié par le replay — jamais attendu")
	}
}

func TestProcessor_Replay_HitCountExact_SetAtomically(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	catID := uuid.New()
	ruleID := uuid.New()
	rule := models.CategoryRule{ID: ruleID, Priority: 1, CategoryID: catID, CounterpartyPattern: "EDF", IsActive: true, HitCount: 999} // hit_count "sale", pré-replay
	repo.rules = []models.CategoryRule{rule}

	// 3 transactions déjà catégorisées PAR CETTE RÈGLE (categorized_by='rule')
	// — le replay doit les retraiter et le hit_count final doit être EXACTEMENT
	// 3, pas 999+3 (double comptage) ni un autre nombre.
	for i := 0; i < 3; i++ {
		repo.addRuleCategorized(Candidate{ID: uuid.New(), AccountID: uuid.New(), Date: time.Now(), Amount: "-10.00", Counterparty: "EDF"}, catID, ruleID)
	}

	p := &Processor{Repo: repo, Logger: testLogger()}
	if err := p.RunReplay(context.Background()); err != nil {
		t.Fatalf("RunReplay: %v", err)
	}

	if repo.replaySetCalls != 1 {
		t.Errorf("replaySetCalls = %d, want 1 (une seule pose atomique, F6)", repo.replaySetCalls)
	}
	if repo.rules[0].HitCount != 3 {
		t.Errorf("hit_count après replay = %d, want 3 (exact, ni 999+3 ni autre chose)", repo.rules[0].HitCount)
	}
}

// TestProcessor_Replay_FailureLeavesHitCountUntouched (F6, revue
// adversariale) : un replay qui échoue (ici : catégorie "virement-interne"
// absente, forçant categorize() à retourner une erreur au moment d'appliquer
// une paire détectée) ne doit JAMAIS poser hit_count à 0 ou à une valeur
// intermédiaire — l'état d'avant la tentative reste intact.
func TestProcessor_Replay_FailureLeavesHitCountUntouched(t *testing.T) {
	repo := newFakeProcessorRepo()
	// PAS de repo.categories[virementInterneCategorySlug] : la résolution de
	// la catégorie échouera dès qu'une paire est détectée.

	catID := uuid.New()
	ruleID := uuid.New()
	repo.rules = []models.CategoryRule{{ID: ruleID, Priority: 1, CategoryID: catID, IsActive: true, HitCount: 7}}

	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	legA := Candidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Status: "booked", Date: procDay(1), Amount: "-10.00", Description: "VIR X"}
	legB := Candidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Status: "booked", Date: procDay(1), Amount: "10.00", Description: "VIR Y"}
	repo.addRuleCategorized(legA, catID, ruleID)
	repo.addRuleCategorized(legB, catID, ruleID)

	p := &Processor{Repo: repo, Logger: testLogger()}
	if err := p.RunReplay(context.Background()); err == nil {
		t.Fatal("RunReplay: err = nil, want une erreur (catégorie virement-interne absente)")
	}

	if repo.replaySetCalls != 0 {
		t.Errorf("replaySetCalls = %d, want 0 (jamais appelé sur un replay en échec)", repo.replaySetCalls)
	}
	if repo.rules[0].HitCount != 7 {
		t.Errorf("hit_count = %d, want 7 (inchangé, replay en échec — F6)", repo.rules[0].HitCount)
	}
}

func TestProcessor_Replay_ReconsidersUncategorizedToo(t *testing.T) {
	repo := newFakeProcessorRepo()
	virCat, _ := newVirementCategory()
	repo.categories[virementInterneCategorySlug] = virCat

	catID := uuid.New()
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: catID, CounterpartyPattern: "EDF", IsActive: true}
	repo.rules = []models.CategoryRule{rule}

	uncategorized := Candidate{ID: uuid.New(), AccountID: uuid.New(), Date: time.Now(), Amount: "-10.00", Counterparty: "EDF"}
	repo.addUncategorized(uncategorized)

	p := &Processor{Repo: repo, Logger: testLogger()}
	// replay() est un détail d'implémentation privé, appelé directement ici
	// (même package) pour récupérer Stats — RunReplay (exporté) ne renvoie
	// que l'erreur, cf. PrepareReplay/exécution job_run asynchrone.
	stats, err := p.replay(context.Background())
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if stats.RuleMatched != 1 {
		t.Errorf("RuleMatched = %d, want 1", stats.RuleMatched)
	}
	if repo.candidates[uncategorized.ID].CategoryID == nil {
		t.Error("transaction non catégorisée : le replay doit aussi la traiter (spec : categorized_by='rule' OU non catégorisée)")
	}
}

func TestProcessor_EmptyCandidates_NoOp(t *testing.T) {
	repo := newFakeProcessorRepo()
	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.CandidatesTotal != 0 {
		t.Errorf("CandidatesTotal = %d, want 0", stats.CandidatesTotal)
	}
	// Aucune transaction -> aucun besoin de résoudre la catégorie virement
	// interne (qui n'existe même pas dans ce repo) : ne doit PAS échouer.
}

// --- Politique "révision par exception" (2026-08-06) -----------------------

// TestProcessor_Pending_NeverNeedsReview_NeverCategorized (item 1) : une
// pending non matchée par une règle reste NON catégorisée, SANS flag —
// jamais needs_review=true (volatile, remplacée en bloc à chaque sync),
// jamais divers non plus (spec : "les laisse non catégorisées SANS flag").
func TestProcessor_Pending_NeverNeedsReview_NeverCategorized(t *testing.T) {
	repo := newFakeProcessorRepo()
	// Pas de catégories divers enregistrées : si le pipeline tentait quand
	// même de divers-catégoriser une pending, le test échouerait sur l'erreur
	// "catégorie introuvable" — preuve additionnelle qu'aucune tentative n'a
	// lieu pour une pending.
	pending := Candidate{ID: uuid.New(), AccountID: uuid.New(), Status: "pending", Date: time.Now(), Amount: "-3.50", Counterparty: "CB EN COURS"}
	repo.addUncategorized(pending)

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.NeedsReview != 0 || stats.AutoCategorized != 0 {
		t.Errorf("stats = %+v, want NeedsReview=0 AutoCategorized=0", stats)
	}
	got := repo.candidates[pending.ID]
	if got.NeedsReview {
		t.Error("NeedsReview = true, want false (une pending n'est JAMAIS mise en revue)")
	}
	if got.CategoryID != nil || got.CategorizedBy != "" {
		t.Errorf("pending catégorisée à tort : %+v", got)
	}
}

// TestProcessor_SmallAmount_AutoCategorized_Divers (item 3, "petite") : un
// débit sous le seuil (20€ par défaut), récent, non matché par une règle ->
// "divers", categorized_by='auto', needs_review=false.
func TestProcessor_SmallAmount_AutoCategorized_Divers(t *testing.T) {
	repo := newFakeProcessorRepo()
	diversExpenseID, _ := registerDiversCategories(repo)

	tx := Candidate{ID: uuid.New(), AccountID: uuid.New(), Status: "booked", Date: time.Now(), Amount: "-4.50", Counterparty: "BOULANGERIE"}
	repo.addUncategorized(tx)

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.AutoCategorized != 1 || stats.NeedsReview != 0 {
		t.Errorf("stats = %+v, want AutoCategorized=1 NeedsReview=0", stats)
	}
	got := repo.candidates[tx.ID]
	if got.CategorizedBy != categorizedByAuto || got.CategoryID == nil || *got.CategoryID != diversExpenseID {
		t.Errorf("got = %+v, want categorized_by=auto, category=divers", got)
	}
	if got.NeedsReview {
		t.Error("NeedsReview = true, want false (classée divers automatiquement)")
	}
}

// TestProcessor_OldAmount_AutoCategorized_DiversRevenus (item 3, "vieux") :
// un crédit significatif mais plus vieux que le seuil d'âge (120j par
// défaut), non matché par une règle -> "divers revenus" (signe positif).
func TestProcessor_OldAmount_AutoCategorized_DiversRevenus(t *testing.T) {
	repo := newFakeProcessorRepo()
	_, diversIncomeID := registerDiversCategories(repo)

	old := time.Now().AddDate(0, 0, -200) // bien au-delà de 120 jours
	tx := Candidate{ID: uuid.New(), AccountID: uuid.New(), Status: "booked", Date: old, Amount: "350.00", Counterparty: "REMBOURSEMENT ANCIEN"}
	repo.addUncategorized(tx)

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.AutoCategorized != 1 {
		t.Errorf("AutoCategorized = %d, want 1", stats.AutoCategorized)
	}
	got := repo.candidates[tx.ID]
	if got.CategorizedBy != categorizedByAuto || got.CategoryID == nil || *got.CategoryID != diversIncomeID {
		t.Errorf("got = %+v, want categorized_by=auto, category=divers-revenus", got)
	}
}

// TestProcessor_SignificantAndRecent_NeedsReview (item 3, "sinon") : ni
// petite ni vieille -> reste le résidu humain.
func TestProcessor_SignificantAndRecent_NeedsReview(t *testing.T) {
	repo := newFakeProcessorRepo()
	registerDiversCategories(repo) // présentes mais ne doivent PAS être utilisées

	tx := Candidate{ID: uuid.New(), AccountID: uuid.New(), Status: "booked", Date: time.Now(), Amount: "-1250.00", Counterparty: "GROS ACHAT INCONNU"}
	repo.addUncategorized(tx)

	p := &Processor{Repo: repo, Logger: testLogger()}
	stats, err := p.ProcessUncategorized(context.Background())
	if err != nil {
		t.Fatalf("ProcessUncategorized: %v", err)
	}
	if stats.NeedsReview != 1 || stats.AutoCategorized != 0 {
		t.Errorf("stats = %+v, want NeedsReview=1 AutoCategorized=0", stats)
	}
	got := repo.candidates[tx.ID]
	if !got.NeedsReview || got.CategoryID != nil || got.CategorizedBy != "" {
		t.Errorf("got = %+v, want needs_review=true, non catégorisée", got)
	}
}

// TestProcessor_DiversThreshold_Boundaries (limites exactes du seuil
// min/âge, "<" strict côté montant, cf. isDiversEligible). Les cas d'âge
// utilisent un montant de -100.00 (significatif au sens de ReviewMinAmountCents,
// mais SOUS ReviewMajorAmountCents=500€ posé explicitement) — le seuil
// "majeur" (>= 500€, quel que soit l'âge) est testé isolément par
// TestProcessor_MajorAmountThreshold_Boundaries ci-dessous, jamais mélangé
// ici pour ne pas faire dépendre ce test-ci d'une valeur par défaut qui
// pourrait changer ailleurs.
func TestProcessor_DiversThreshold_Boundaries(t *testing.T) {
	// Horloge FIXE (2026-08-06T12:00:00Z) : les cas de bornes d'âge comparent
	// une date construite par le test à "now - maxAgeDays" recalculé par
	// Processor — avec deux appels indépendants à time.Now() (l'un dans le
	// test, l'autre dans isDiversEligible), le cas "exactement à la limite"
	// est intrinsèquement instable (quelques microsecondes d'écart suffisent
	// à faire basculer la comparaison). Une horloge injectée élimine cette
	// course : les deux lectures renvoient EXACTEMENT la même valeur.
	fixedNow := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name       string
		amount     string
		ageDays    int
		wantDivers bool
	}{
		{"juste sous le seuil de montant", "-19.99", 0, true},
		{"exactement au seuil de montant (non éligible, < strict)", "-20.00", 0, false},
		{"juste au-dessus du seuil de montant", "-20.01", 0, false},
		{"exactement à la limite d'âge (120j, pas encore dépassée)", "-100.00", 120, false},
		{"un jour au-delà de la limite d'âge", "-100.00", 121, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := newFakeProcessorRepo()
			registerDiversCategories(repo)
			tx := Candidate{
				ID: uuid.New(), AccountID: uuid.New(), Status: "booked",
				Date: fixedNow.AddDate(0, 0, -c.ageDays), Amount: c.amount, Counterparty: "TEST",
			}
			repo.addUncategorized(tx)
			p := &Processor{
				Repo: repo, Logger: testLogger(), Now: func() time.Time { return fixedNow },
				ReviewMinAmountCents: 2000, ReviewMaxAgeDays: 120, ReviewMajorAmountCents: 50000,
			}
			stats, err := p.ProcessUncategorized(context.Background())
			if err != nil {
				t.Fatalf("ProcessUncategorized: %v", err)
			}
			gotDivers := stats.AutoCategorized == 1
			if gotDivers != c.wantDivers {
				t.Errorf("divers-éligible = %v, want %v (stats=%+v)", gotDivers, c.wantDivers, stats)
			}
		})
	}
}

// TestProcessor_MajorAmountThreshold_Boundaries (correctif 2026-08-07, bug
// prod "Divers" resserré) : au-delà de ReviewMajorAmountCents, une
// transaction part TOUJOURS en revue, quel que soit son âge — reproduit
// exactement le scénario constaté ("vieux virement non apparié de plusieurs
// milliers d'euros compté en dépense divers").
func TestProcessor_MajorAmountThreshold_Boundaries(t *testing.T) {
	fixedNow := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	const veryOldDays = 400 // très au-delà de ReviewMaxAgeDays (120j)

	cases := []struct {
		name       string
		amount     string
		ageDays    int
		wantDivers bool
	}{
		{"vieux + juste sous le seuil majeur (499,99€) -> divers", "-499.99", veryOldDays, true},
		{"vieux + exactement au seuil majeur (500,00€, >= large) -> revue", "-500.00", veryOldDays, false},
		{"vieux + bien au-delà du seuil majeur (5000€, le scénario du bug prod) -> revue", "-5000.00", veryOldDays, false},
		{"récent + majeur -> revue (déjà vrai via le seuil min, non-régression)", "-5000.00", 0, false},
		{"vieux + petit (10€, sous le seuil min) -> divers, inchangé", "-10.00", veryOldDays, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := newFakeProcessorRepo()
			registerDiversCategories(repo)
			tx := Candidate{
				ID: uuid.New(), AccountID: uuid.New(), Status: "booked",
				Date: fixedNow.AddDate(0, 0, -c.ageDays), Amount: c.amount, Counterparty: "VIREMENT ANCIEN",
			}
			repo.addUncategorized(tx)
			p := &Processor{
				Repo: repo, Logger: testLogger(), Now: func() time.Time { return fixedNow },
				ReviewMinAmountCents: 2000, ReviewMaxAgeDays: 120, ReviewMajorAmountCents: 50000,
			}
			stats, err := p.ProcessUncategorized(context.Background())
			if err != nil {
				t.Fatalf("ProcessUncategorized: %v", err)
			}
			gotDivers := stats.AutoCategorized == 1
			if gotDivers != c.wantDivers {
				t.Errorf("divers-éligible = %v, want %v (stats=%+v)", gotDivers, c.wantDivers, stats)
			}
			if !c.wantDivers && stats.NeedsReview != 1 {
				t.Errorf("NeedsReview = %d, want 1", stats.NeedsReview)
			}
		})
	}
}

// TestProcessor_Replay_MajorAmount_AutoRevertsToNeedsReview (correctif
// 2026-08-07) : une transaction DÉJÀ classée "divers" par l'ancienne règle
// (vieille ET >= seuil majeur) doit RESSORTIR de divers vers needs_review au
// prochain replay, avec la nouvelle règle — c'est exactement le mécanisme
// que l’utilisateur déclenche après déploiement pour rattraper la prod (spec :
// "vérifie qu'ils RESSORTENT de divers avec la nouvelle règle").
func TestProcessor_Replay_MajorAmount_AutoRevertsToNeedsReview(t *testing.T) {
	fixedNow := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	repo := newFakeProcessorRepo()
	diversExpenseID, _ := registerDiversCategories(repo)

	// Déjà catégorisée "divers" (état hérité de l'ancienne règle, avant ce
	// correctif) : vieux virement non apparié de 3 200€.
	old := fixedNow.AddDate(0, 0, -400)
	tx := Candidate{ID: uuid.New(), AccountID: uuid.New(), Status: "booked", Date: old, Amount: "-3200.00", Counterparty: "VIREMENT SORTANT ANCIEN"}
	repo.addAutoCategorized(tx, diversExpenseID)

	p := &Processor{
		Repo: repo, Logger: testLogger(), Now: func() time.Time { return fixedNow },
		ReviewMinAmountCents: 2000, ReviewMaxAgeDays: 120, ReviewMajorAmountCents: 50000,
	}
	if err := p.RunReplay(context.Background()); err != nil {
		t.Fatalf("RunReplay: %v", err)
	}

	got := repo.candidates[tx.ID]
	if !got.NeedsReview {
		t.Error("NeedsReview = false, want true (le replay doit faire RESSORTIR ce montant majeur de divers)")
	}
	if got.CategoryID != nil || got.CategorizedBy != "" {
		t.Errorf("got = %+v, want non catégorisée (le classement divers antérieur doit être effacé)", got)
	}
}

// TestProcessor_Replay_RuleAlwaysWinsOverDivers (item 4) : une transaction
// déjà classée "divers" automatiquement (categorized_by='auto') est
// reprise par un replay — si une NOUVELLE règle matche désormais, elle
// l'emporte toujours sur le classement divers antérieur.
func TestProcessor_Replay_RuleAlwaysWinsOverDivers(t *testing.T) {
	repo := newFakeProcessorRepo()
	diversExpenseID, _ := registerDiversCategories(repo)

	tx := Candidate{ID: uuid.New(), AccountID: uuid.New(), Status: "booked", Date: time.Now(), Amount: "-4.50", Counterparty: "NETFLIX.COM"}
	repo.addAutoCategorized(tx, diversExpenseID)

	// La règle NETFLIX est créée APRÈS coup (n'existait pas au premier passage).
	netflixCat := uuid.New()
	ruleID := uuid.New()
	repo.rules = []models.CategoryRule{{ID: ruleID, Priority: 1, CategoryID: netflixCat, CounterpartyPattern: "NETFLIX", IsActive: true}}

	p := &Processor{Repo: repo, Logger: testLogger()}
	if err := p.RunReplay(context.Background()); err != nil {
		t.Fatalf("RunReplay: %v", err)
	}

	got := repo.candidates[tx.ID]
	if got.CategorizedBy != categorizedByRule || got.CategoryID == nil || *got.CategoryID != netflixCat || got.RuleID == nil || *got.RuleID != ruleID {
		t.Errorf("got = %+v, want categorized_by=rule, category=netflix (la règle doit gagner sur divers)", got)
	}
	// hit_count : exactement 1 (le seul match), jamais influencé par l'ancien
	// classement divers (spec : "hit_count inchangé pour 'auto', pas de règle").
	if repo.rules[0].HitCount != 1 {
		t.Errorf("hit_count = %d, want 1", repo.rules[0].HitCount)
	}
}

// TestProcessor_Replay_AutoNeverTouchesHitCount (item 4, "hit_count
// inchangé pour 'auto'") : un candidat qui reste divers-éligible après
// replay (aucune règle ne matche) ne doit incrémenter/affecter hit_count
// d'AUCUNE règle.
func TestProcessor_Replay_AutoNeverTouchesHitCount(t *testing.T) {
	repo := newFakeProcessorRepo()
	diversExpenseID, _ := registerDiversCategories(repo)

	tx := Candidate{ID: uuid.New(), AccountID: uuid.New(), Status: "booked", Date: time.Now(), Amount: "-4.50", Counterparty: "BOULANGERIE"}
	repo.addAutoCategorized(tx, diversExpenseID)

	unrelatedRuleID := uuid.New()
	repo.rules = []models.CategoryRule{{ID: unrelatedRuleID, Priority: 1, CategoryID: uuid.New(), CounterpartyPattern: "EDF", IsActive: true, HitCount: 12}}

	p := &Processor{Repo: repo, Logger: testLogger()}
	if err := p.RunReplay(context.Background()); err != nil {
		t.Fatalf("RunReplay: %v", err)
	}

	got := repo.candidates[tx.ID]
	if got.CategorizedBy != categorizedByAuto || got.CategoryID == nil || *got.CategoryID != diversExpenseID {
		t.Errorf("got = %+v, want toujours categorized_by=auto, category=divers", got)
	}
	// ReplaySetRuleHitCounts pose 0 pour toute règle absente de counts (F6) —
	// la règle EDF n'a matché aucune transaction dans ce lot, donc 0, ET
	// c'est cohérent : le classement divers ne l'a jamais incrémentée.
	if repo.rules[0].HitCount != 0 {
		t.Errorf("hit_count règle EDF = %d, want 0 (jamais affectée par le classement divers)", repo.rules[0].HitCount)
	}
}
