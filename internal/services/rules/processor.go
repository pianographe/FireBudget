package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

// JobNameRulesReplay est le nom de job tracé dans job_runs pour
// POST /api/v1/admin/rules/replay (spec V2 : "202 + job_run, job rules_replay
// via le scheduler, single-flight"). Le VERROU single-flight qui protège son
// exécution, en revanche, n'est PAS gardé sous ce nom — cf. M2, revue
// adversariale du 2026-08-03, et cmd/server/main.go (replayTriggerAdapter).
const JobNameRulesReplay = "rules_replay"

// virementInterneCategorySlug est le slug de la catégorie "Virement interne"
// posée par le seed 002 (kind "internal") — jamais recréée par ce package,
// juste résolue par slug à chaque passage (erreur explicite si absente : un
// seed manquant est une anomalie de déploiement, pas un cas à tolérer
// silencieusement ici, contrairement à une devise FX absente du référentiel
// BCE qui, elle, est un cas normal — cf. internal/services/fx).
const virementInterneCategorySlug = "virement-interne"

// diversExpenseCategorySlug/diversIncomeCategorySlug (politique "révision par
// exception", 2026-08-06) : posées par la migration 010, résolues par slug
// comme virementInterneCategorySlug — erreur explicite si absentes.
const (
	diversExpenseCategorySlug = "divers"
	diversIncomeCategorySlug  = "divers-revenus"
)

// categorizedByRule/categorizedByAuto/categorizedByManual sont les valeurs
// possibles de transactions.categorized_by (chk_transactions_categorized_by,
// migration 010 pour 'auto') — constantes plutôt que des littéraux répétés,
// pour que le compilateur attrape une faute de frappe.
const (
	categorizedByRule   = "rule"
	categorizedByAuto   = "auto"
	categorizedByManual = "manual"
)

// defaultReviewMinAmountCents/defaultReviewMaxAgeDays/defaultReviewMajorAmountCents :
// mêmes valeurs par défaut que config.Config (20€/120j/500€) — appliquées ici
// si Processor est construit sans ces champs (tests existants qui ne les
// positionnent pas, zero-value Go) pour qu'ils se comportent comme la
// production plutôt que de classer silencieusement TOUT en divers
// (MinAmountCents=0 ferait "abs<0" toujours faux, MaxAgeDays=0 ferait "plus
// vieux que 0 jour" presque toujours vrai, MajorAmountCents=0 ferait "abs>=0"
// toujours vrai — un défaut à zéro serait un piège, pas un no-op).
const (
	defaultReviewMinAmountCents   = 2000 // 20,00 €
	defaultReviewMaxAgeDays       = 120
	defaultReviewMajorAmountCents = 50000 // 500,00 €
)

// Candidate est une transaction NON catégorisée (category_id IS NULL) telle
// que fournie par le Repository — assez d'information pour évaluer À LA FOIS
// le détecteur de virements internes et le moteur de règles, sans round-trip
// supplémentaire. Status (G1, revue adversariale du 2026-08-03) sert
// uniquement à EXCLURE les candidats "pending" du détecteur de virements
// internes (cf. categorize ci-dessous) — le moteur de règles, lui, continue
// de s'appliquer aux pending comme avant.
type Candidate struct {
	ID        uuid.UUID
	AccountID uuid.UUID
	EntityID  uuid.UUID
	Status    string // "booked" | "pending"
	// Date est la date EFFECTIVE utilisée pour l'appariement de virement
	// interne (booking_date si connue, sinon value_date — résolue par le
	// repository, cf. SQL COALESCE, jamais recalculée ici).
	Date         time.Time
	Amount       string
	Counterparty string
	Description  string
}

// CategorizationUpdate est le résultat de l'évaluation du pipeline pour UNE
// transaction — quatre issues possibles (2026-08-06, politique "révision par
// exception") :
//
//  1. matched par une règle : CategoryID+RuleID renseignés,
//     CategorizedBy=categorizedByRule, NeedsReview=false.
//  2. non matchée, booked, "divers-éligible" (petite ou ancienne) :
//     CategoryID renseigné (divers/divers-revenus), RuleID nil,
//     CategorizedBy=categorizedByAuto, NeedsReview=false.
//  3. non matchée, booked, significative ET récente : tout nil/vide,
//     NeedsReview=true — le résidu humain.
//  4. non matchée, PENDING (quel que soit son montant/âge) : tout nil/vide,
//     NeedsReview=FALSE — jamais de revue pour une ligne volatile, remplacée
//     en bloc à chaque sync (cf. ReplacePendingTransactions).
//
// CategorizedBy explicite (au lieu d'être dérivé de CategoryID!=nil côté
// repository, comme avant le 2026-08-06) : c'est la seule façon de distinguer
// 2 et 3/4 lorsque CategoryID est nil dans un cas et renseigné dans l'autre,
// et de distinguer 1 de 2 quand CategoryID est renseigné dans les deux.
type CategorizationUpdate struct {
	TransactionID uuid.UUID
	CategoryID    *uuid.UUID
	CategorizedBy string // categorizedByRule | categorizedByAuto | "" (non catégorisée)
	RuleID        *uuid.UUID
	NeedsReview   bool
}

// TransferPairUpdate est une paire de jambes à persister comme virement
// interne (cf. TransferPair, résultat pur de DetectInternalTransfers).
type TransferPairUpdate struct {
	LegA, LegB uuid.UUID
	// NeedsReview (G3, revue adversariale) : propagé depuis TransferPair —
	// true pour une paire trouvée par l'heuristique (b) (montant/date, plus
	// faible), false pour l'heuristique (a) (IBAN explicite).
	NeedsReview bool
}

// Repository est le sous-ensemble de repository.Store dont Processor a
// besoin — interface étroite (duck-typing, satisfaite structurellement par
// *repository.Store), pattern identique à internal/services/sync.Repository.
type Repository interface {
	ListUncategorizedCandidates(ctx context.Context) ([]Candidate, error)
	// ListReplayCandidates renvoie les transactions éligibles au replay
	// (categorized_by='rule' OU category_id IS NULL — JAMAIS 'manual', spec
	// V2) et remet À ZÉRO leur catégorisation (category_id/categorized_by/
	// rule_id/needs_review/transfer_peer_id) dans la MÊME opération — un
	// candidat renvoyé par cette méthode a donc déjà transitionné vers l'état
	// "non catégorisé" côté base au moment où Processor le retraite. Le lien
	// INVERSE (une jambe qui pointait vers un candidat resetée mais qui n'est
	// pas elle-même dans le lot resetée, ex. déjà passée 'manual' entre-temps)
	// est aussi nettoyé (M3, revue adversariale).
	ListReplayCandidates(ctx context.Context) ([]Candidate, error)
	ListAccountIBANs(ctx context.Context) ([]AccountIBAN, error)
	ListActiveCategoryRules(ctx context.Context) ([]models.CategoryRule, error)
	GetCategoryBySlug(ctx context.Context, slug string) (*models.Category, error)
	ApplyCategorizations(ctx context.Context, updates []CategorizationUpdate) error
	ApplyTransferPairs(ctx context.Context, pairs []TransferPairUpdate, categoryID uuid.UUID) error
	// IncrementRuleHitCounts AJOUTE (ne remet jamais à 0) — utilisé par le
	// chemin post-sync, où l'on ne rejoue jamais l'historique déjà compté.
	IncrementRuleHitCounts(ctx context.Context, counts map[uuid.UUID]int64) error
	// ReplaySetRuleHitCounts POSE la valeur EXACTE de hit_count pour toutes
	// les règles (0 pour celles absentes de counts), EN UNE SEULE transaction
	// SQL — utilisé UNIQUEMENT par replay(), et UNIQUEMENT après que tout le
	// reste du replay a réussi (F6, revue adversariale : un replay qui échoue
	// en cours de route ne doit JAMAIS laisser hit_count à une valeur
	// intermédiaire/remise à zéro — cf. Processor.replay, qui n'appelle cette
	// méthode qu'en tout dernier, sur le chemin de succès).
	ReplaySetRuleHitCounts(ctx context.Context, counts map[uuid.UUID]int64) error
	StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error)
	FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error
}

// Processor orchestre le pipeline de catégorisation automatique V2 :
// détecteur de virements internes PUIS moteur de règles, sur un lot de
// Candidate — partagé entre le post-sync (internal/services/sync.Runner) et
// le replay administratif (POST /api/v1/admin/rules/replay).
type Processor struct {
	Repo   Repository
	Logger *slog.Logger
	Now    func() time.Time

	// ReviewMinAmountCents/ReviewMaxAgeDays (2026-08-06, politique "révision
	// par exception") : seuils de classement automatique en divers — cf.
	// isDiversEligible. Zero-value (Processor construit sans les poser, ex.
	// tests existants) retombe sur defaultReviewMinAmountCents/defaultReviewMaxAgeDays
	// (mêmes valeurs que config.Config par défaut), jamais sur 0 littéral.
	ReviewMinAmountCents int64
	ReviewMaxAgeDays     int
	// ReviewMajorAmountCents (correctif 2026-08-07, "Divers" resserré) :
	// au-delà de ce montant absolu, une transaction booked non matchée part
	// TOUJOURS en revue, quel que soit son âge — cf. isDiversEligible. Bug
	// prod corrigé : un vieux virement non apparié de plusieurs milliers
	// d'euros passait "divers" (donc compté en dépense) simplement parce
	// qu'il était plus vieux que ReviewMaxAgeDays ; l'ancienneté seule ne
	// suffit plus à faire passer un GROS montant en divers. Zero-value
	// retombe sur defaultReviewMajorAmountCents (500€), même logique que les
	// deux champs ci-dessus.
	ReviewMajorAmountCents int64
}

func (p *Processor) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Processor) logger() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}

func (p *Processor) minAmountCents() int64 {
	if p.ReviewMinAmountCents > 0 {
		return p.ReviewMinAmountCents
	}
	return defaultReviewMinAmountCents
}

func (p *Processor) maxAgeDays() int {
	if p.ReviewMaxAgeDays > 0 {
		return p.ReviewMaxAgeDays
	}
	return defaultReviewMaxAgeDays
}

func (p *Processor) majorAmountCents() int64 {
	if p.ReviewMajorAmountCents > 0 {
		return p.ReviewMajorAmountCents
	}
	return defaultReviewMajorAmountCents
}

// Stats résume un passage du pipeline de catégorisation (post-sync ou replay).
type Stats struct {
	CandidatesTotal int `json:"candidates_total"`
	// TransfersPaired compte les PAIRES (2 transactions par paire) — le
	// nombre de transactions effectivement taguées "virement interne" est
	// TransfersPaired*2.
	TransfersPaired int `json:"transfers_paired"`
	RuleMatched     int `json:"rule_matched"`
	// AutoCategorized (2026-08-06) compte les transactions classées "divers"/
	// "divers revenus" automatiquement (categorized_by='auto') — jamais une
	// règle, jamais un résidu de revue.
	AutoCategorized int `json:"auto_categorized"`
	NeedsReview     int `json:"needs_review"`
}

// ProcessUncategorized traite toutes les transactions actuellement
// category_id IS NULL (typiquement : fraîchement insérées par un sync, ou
// des pending remplacées — cf. ReplacePendingTransactions qui repart
// toujours de category_id NULL). Appelé en fin de sync
// (internal/services/sync.Runner.execute), jamais bloquant pour la sync
// elle-même : une erreur ici est journalisée par l'appelant, pas fatale.
// hit_count est incrémenté (ADDITIF, jamais remis à 0 — cf. ReplaySetRuleHitCounts
// pour le replay, qui a une sémantique différente).
func (p *Processor) ProcessUncategorized(ctx context.Context) (Stats, error) {
	candidates, err := p.Repo.ListUncategorizedCandidates(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("rules: liste des transactions non catégorisées: %w", err)
	}
	stats, hitCounts, err := p.categorize(ctx, candidates)
	if err != nil {
		return stats, err
	}
	if len(hitCounts) > 0 {
		if err := p.Repo.IncrementRuleHitCounts(ctx, hitCounts); err != nil {
			return stats, fmt.Errorf("rules: incrément hit_count: %w", err)
		}
	}
	return stats, nil
}

// PrepareReplay démarre immédiatement la ligne job_runs (status running,
// job "rules_replay") et renvoie une closure qui porte le travail réel —
// même partition synchrone/asynchrone que sync.Runner.PrepareScheduled, pour
// que l'appelant (handler admin) réponde 202 {job_run_id} sans attendre la
// fin du replay.
func (p *Processor) PrepareReplay(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
	jobID, err := p.Repo.StartJobRun(ctx, JobNameRulesReplay)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("rules: démarrage job_run replay: %w", err)
	}
	exec := func(execCtx context.Context) error { return p.executeReplay(execCtx, jobID) }
	return jobID, exec, nil
}

// RunReplay est l'équivalent SYNCHRONE de PrepareReplay (tests, et tout
// appelant qui veut attendre la fin).
func (p *Processor) RunReplay(ctx context.Context) error {
	_, exec, err := p.PrepareReplay(ctx)
	if err != nil {
		return err
	}
	return exec(ctx)
}

func (p *Processor) executeReplay(ctx context.Context, jobID uuid.UUID) error {
	start := p.now()

	stats, err := p.replay(ctx)

	statsJSON, marshalErr := json.Marshal(stats)
	if marshalErr != nil {
		p.logger().Error("rules: encodage stats job_run replay échoué", "err", marshalErr)
	}

	status := "success"
	errMsg := ""
	if err != nil {
		status = "error"
		errMsg = err.Error()
	}
	if finishErr := p.Repo.FinishJobRun(ctx, jobID, status, errMsg, statsJSON); finishErr != nil {
		p.logger().Error("rules: clôture job_run replay échouée", "job_id", jobID, "err", finishErr)
	}

	p.logger().Info("rules: replay terminé",
		"job_id", jobID, "status", status, "candidates_total", stats.CandidatesTotal,
		"transfers_paired", stats.TransfersPaired, "rule_matched", stats.RuleMatched,
		"needs_review", stats.NeedsReview, "duration_seconds", p.now().Sub(start).Seconds(),
	)
	return err
}

// replay rejoue le pipeline complet sur le lot éligible (categorized_by='rule'
// OU non catégorisées — jamais 'manual', déjà garanti par
// ListReplayCandidates) et ne pose hit_count qu'EN TOUT DERNIER, sur le
// chemin de succès (F6, revue adversariale — cf. commentaire de
// Repository.ReplaySetRuleHitCounts). Si categorize échoue, hit_count n'a
// ENCORE JAMAIS été touché par ce replay : aucune remise à zéro prématurée
// à annuler, l'état précédent reste intact tel quel.
func (p *Processor) replay(ctx context.Context) (Stats, error) {
	candidates, err := p.Repo.ListReplayCandidates(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("rules: liste des candidats replay: %w", err)
	}
	stats, hitCounts, err := p.categorize(ctx, candidates)
	if err != nil {
		return stats, err
	}
	if err := p.Repo.ReplaySetRuleHitCounts(ctx, hitCounts); err != nil {
		return stats, fmt.Errorf("rules: pose hit_count replay: %w", err)
	}
	return stats, nil
}

// categorize applique le pipeline complet (détecteur PUIS moteur de règles,
// spec V2 : "AVANT le moteur de règles") à candidates, persiste les
// catégorisations et les paires de virement interne, et renvoie les deltas
// hit_count CALCULÉS SANS LES APPLIQUER — c'est à l'appelant (ProcessUncategorized
// ou replay) de décider comment les persister (incrément additif vs pose
// exacte, cf. Repository). Partagé par les deux chemins.
func (p *Processor) categorize(ctx context.Context, candidates []Candidate) (Stats, map[uuid.UUID]int64, error) {
	stats := Stats{CandidatesTotal: len(candidates)}
	hitCounts := make(map[uuid.UUID]int64)
	if len(candidates) == 0 {
		return stats, hitCounts, nil
	}

	ibans, err := p.Repo.ListAccountIBANs(ctx)
	if err != nil {
		return stats, nil, fmt.Errorf("rules: liste des IBAN de comptes: %w", err)
	}

	// G1 (revue adversariale) : les candidats "pending" sont EXCLUS de la
	// construction du lot soumis au détecteur de virements internes — une
	// jambe éphémère (remplacée en bloc à chaque sync, cf.
	// ReplacePendingTransactions) n'a pas de sens durable à apparier, et
	// provoquait une violation de contrainte FK en boucle (cf. migration 005).
	// Elles restent en revanche pleinement éligibles au moteur de règles
	// ci-dessous, comme avant.
	var transferCandidates []TransferCandidate
	for _, c := range candidates {
		if c.Status != "booked" {
			continue
		}
		transferCandidates = append(transferCandidates, TransferCandidate{
			ID: c.ID, AccountID: c.AccountID, EntityID: c.EntityID, Date: c.Date,
			Amount: c.Amount, Counterparty: c.Counterparty, Description: c.Description,
		})
	}

	pairs := DetectInternalTransfers(transferCandidates, ibans, p.logger())
	paired := make(map[uuid.UUID]bool, len(pairs)*2)
	if len(pairs) > 0 {
		virementCat, err := p.Repo.GetCategoryBySlug(ctx, virementInterneCategorySlug)
		if err != nil {
			return stats, nil, fmt.Errorf("rules: résolution catégorie %q: %w", virementInterneCategorySlug, err)
		}
		updates := make([]TransferPairUpdate, len(pairs))
		for i, pair := range pairs {
			updates[i] = TransferPairUpdate{LegA: pair.LegA, LegB: pair.LegB, NeedsReview: pair.NeedsReview}
			paired[pair.LegA] = true
			paired[pair.LegB] = true
		}
		if err := p.Repo.ApplyTransferPairs(ctx, updates, virementCat.ID); err != nil {
			return stats, nil, fmt.Errorf("rules: application des paires de virement interne: %w", err)
		}
		stats.TransfersPaired = len(pairs)
	}

	activeRules, err := p.Repo.ListActiveCategoryRules(ctx)
	if err != nil {
		return stats, nil, fmt.Errorf("rules: liste des règles actives: %w", err)
	}

	// diversCategoryIDs mémorise les deux catégories "divers"/"divers revenus"
	// UNE SEULE fois par appel de categorize (résolues à la demande, jamais si
	// aucun candidat n'en a besoin — cf. resolveDiversCategory).
	diversCategoryIDs := map[string]uuid.UUID{}

	var catUpdates []CategorizationUpdate
	for _, c := range candidates {
		if paired[c.ID] {
			continue // déjà catégorisé par le détecteur de virements internes
		}
		txn := Transaction{AccountID: c.AccountID, EntityID: c.EntityID, Counterparty: c.Counterparty, Description: c.Description, Amount: c.Amount}
		categoryID, ruleID, matched := Apply(txn, activeRules)
		if matched {
			// Une règle gagne TOUJOURS, y compris sur une transaction
			// précédemment classée "divers" par ce même pipeline (replay) —
			// spec 2026-08-06 : "une nouvelle règle gagne toujours sur divers".
			catUpdates = append(catUpdates, CategorizationUpdate{TransactionID: c.ID, CategoryID: categoryID, CategorizedBy: categorizedByRule, RuleID: ruleID, NeedsReview: false})
			hitCounts[*ruleID]++
			stats.RuleMatched++
			continue
		}

		if c.Status != "booked" {
			// Politique "révision par exception" (2026-08-06, item 1) : une
			// transaction pending non matchée par une règle N'EST JAMAIS mise
			// en revue — volatile (remplacée en bloc à chaque sync, cf.
			// ReplacePendingTransactions) et 8 fois sur 9 sans date connue en
			// pratique : du bruit à l'écran, pas un résidu actionnable. Reste
			// non catégorisée SANS flag, réévaluée par les règles à chaque sync.
			catUpdates = append(catUpdates, CategorizationUpdate{TransactionID: c.ID, NeedsReview: false})
			continue
		}

		diversSlug, eligible := p.isDiversEligible(c)
		if !eligible {
			// Significative ET récente : le résidu humain (spec :
			// "~260 lignes aujourd'hui au lieu de 1 915").
			catUpdates = append(catUpdates, CategorizationUpdate{TransactionID: c.ID, NeedsReview: true})
			stats.NeedsReview++
			continue
		}
		diversCatID, err := p.resolveDiversCategory(ctx, diversSlug, diversCategoryIDs)
		if err != nil {
			return stats, nil, err
		}
		catUpdates = append(catUpdates, CategorizationUpdate{TransactionID: c.ID, CategoryID: &diversCatID, CategorizedBy: categorizedByAuto, NeedsReview: false})
		stats.AutoCategorized++
	}

	if len(catUpdates) > 0 {
		if err := p.Repo.ApplyCategorizations(ctx, catUpdates); err != nil {
			return stats, nil, fmt.Errorf("rules: application des catégorisations: %w", err)
		}
	}

	return stats, hitCounts, nil
}

// isDiversEligible (2026-08-06, resserré le 2026-08-07) évalue une
// transaction BOOKED non matchée par une règle. Revue humaine (eligible=false)
// si :
//   - RÉCENTE (moins de ReviewMaxAgeDays jours) ET significative (montant
//     absolu >= ReviewMinAmountCents) — la règle d'origine ; OU
//   - "MAJEURE" (montant absolu >= ReviewMajorAmountCents), QUEL QUE SOIT
//     L'ÂGE — correctif bug prod : un vieux virement non apparié de
//     plusieurs milliers d'euros passait "divers" (donc compté en dépense
//     dans /budget) simplement parce qu'il était plus vieux que
//     ReviewMaxAgeDays ; l'ancienneté seule ne suffit plus à faire passer un
//     GROS montant en divers, même à une valeur bien au-delà du seuil de
//     revue "récent" habituel.
//
// "divers-éligible" (eligible=true) sinon — typiquement : vieux ET modeste,
// ou petit et récent. slug indique la catégorie cible selon le SIGNE du
// montant (jamais sa valeur absolue) : un débit va en "divers" (expense), un
// crédit (ou un montant à 0, exactement nul — choix arbitraire mais
// inoffensif, cf. M4 qui exclut déjà 0 de l'appariement de virement interne)
// va en "divers revenus" (income). eligible=false si le montant est illisible
// (fail-closed, cohérent avec rules.go : jamais un classement automatique sur
// une donnée qu'on ne sait pas interpréter) — la transaction part alors en
// revue humaine.
func (p *Processor) isDiversEligible(c Candidate) (slug string, eligible bool) {
	cents, ok := parseAmountCents(c.Amount)
	if !ok {
		return "", false
	}
	abs := cents
	if abs < 0 {
		abs = -abs
	}
	recent := !c.Date.Before(p.now().AddDate(0, 0, -p.maxAgeDays()))
	needsReview := (recent && abs >= p.minAmountCents()) || abs >= p.majorAmountCents()
	if needsReview {
		return "", false
	}
	if cents < 0 {
		return diversExpenseCategorySlug, true
	}
	return diversIncomeCategorySlug, true
}

// resolveDiversCategory résout diversExpenseCategorySlug/diversIncomeCategorySlug
// par slug, mémoïsé dans cache (partagé entre tous les candidats d'un même
// appel à categorize — au plus 2 requêtes SQL quel que soit le nombre de
// transactions divers-éligibles du lot).
func (p *Processor) resolveDiversCategory(ctx context.Context, slug string, cache map[string]uuid.UUID) (uuid.UUID, error) {
	if id, ok := cache[slug]; ok {
		return id, nil
	}
	cat, err := p.Repo.GetCategoryBySlug(ctx, slug)
	if err != nil {
		return uuid.Nil, fmt.Errorf("rules: résolution catégorie %q: %w", slug, err)
	}
	cache[slug] = cat.ID
	return cat.ID, nil
}
