package fire

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

// --- Taux d'épargne ---------------------------------------------------------

// SavingsTxn est une transaction déjà catégorisée, réduite aux seuls champs
// dont SavingsRate a besoin — le repository (internal/repository) construit
// ce slice depuis transactions/categories, cette fonction reste pure et
// testable sans base.
type SavingsTxn struct {
	Month string // "YYYY-MM", clé de regroupement mensuel
	// CategoryKind reflète categories.kind ("income", "expense", "tax",
	// "reimbursement" — migration 008, correctif review V3 : un remboursement
	// (ex. "remboursements") réduit une dépense, il n'est jamais un revenu,
	// cf. le traitement dédié dans SavingsRate/MonthlyNetFlow ci-dessous —
	// "internal" et "transfer" sont EXCLUS par l'appelant en amont ou ignorés
	// ici, cf. IsInternalOrTransfer).
	CategoryKind string
	// IsTransfer : true si transfer_peer_id n'est pas nil (virement interne
	// APPARIÉ) — exclu du calcul quel que soit CategoryKind, spec V3 : "en
	// EXCLUANT kind=internal et les transferts appariés".
	IsTransfer bool
	Amount     string // décimal signé (revenu positif, dépense/impôt négatif)
}

// SavingsRatePoint contient le taux du mois et le ratio des sommes sur les
// douze mois civils. Une fenêtre sans revenu conserve Avg12 à nil.
type SavingsRatePoint struct {
	Month string   `json:"month"`
	Rate  *float64 `json:"rate,omitempty"`
	Avg12 *float64 `json:"avg_12,omitempty"`
	// ReimbursementClamped (correctif review V3, M4) : true si ce mois avait
	// PLUS de remboursements que de dépenses (dépense nette qui serait
	// devenue positive) — la dépense nette a été plafonnée à 0 plutôt que de
	// laisser un "trop-remboursé" gonfler artificiellement le taux d'épargne
	// comme s'il s'agissait d'un revenu. Exposé pour que l'appelant (handler)
	// puisse le journaliser — ce package reste pur, sans logger.
	ReimbursementClamped bool `json:"reimbursement_clamped,omitempty"`
}

const minIncomeForRate = 500

// SavingsRate calcule, pour chaque mois présent dans txns, le taux
// d'épargne = (revenu − dépenses nettes de remboursements − impôts) / revenu
// — spec V3 + correctif review (M4), sur les transactions CATÉGORISÉES
// uniquement (déjà garanti par construction : un appelant ne doit jamais
// fournir de transaction category_id NULL ici), EXCLUANT kind=internal et
// les virements internes appariés. Les montants sont déjà signés (revenu
// positif, dépense/impôt négatif, remboursement positif dans ce schéma).
//
// kind=reimbursement (migration 008 — ex. "remboursements") se SOUSTRAIT des
// dépenses, JAMAIS ajouté aux revenus (arbitrage rendu, M4) : un remboursement
// la conjointe de 50€ sur une dépense de 100€ donne une dépense NETTE de 50€, pas un
// revenu de 50€ — le revenu (f.income) n'est jamais modifié par cette
// catégorie. Si les remboursements d'un mois dépassent ses dépenses, la
// dépense nette est plafonnée à 0 (ReimbursementClamped=true) plutôt que de
// devenir positive et gonfler artificiellement le taux d'épargne.
//
// Sous 500 € de revenus, seul le taux mensuel est omis.
func SavingsRate(txns []SavingsTxn) []SavingsRatePoint {
	byMonth := aggregateMonthlyFlows(txns)

	months := make([]string, 0, len(byMonth))
	for m := range byMonth {
		months = append(months, m)
	}
	sort.Strings(months) // "YYYY-MM" trie chronologiquement en tri lexical

	points := make([]SavingsRatePoint, len(months))
	for i, m := range months {
		f := byMonth[m]
		netExpense, clamped := netExpenseOf(f)
		p := SavingsRatePoint{Month: m, ReimbursementClamped: clamped}
		if f.income >= minIncomeForRate {
			rate := (f.income + netExpense + f.tax) / f.income
			p.Rate = &rate
		}
		points[i] = p
	}

	// Le ratio des sommes pondère chaque mois par son revenu.
	for i, p := range points {
		month, _ := time.Parse("2006-01", p.Month)
		first := month.AddDate(0, -11, 0).Format("2006-01")
		var income, net float64
		for j := i; j >= 0 && points[j].Month >= first; j-- {
			f := byMonth[points[j].Month]
			expense, _ := netExpenseOf(f)
			income += f.income
			net += f.income + expense + f.tax
		}
		if income != 0 {
			avg := net / income
			points[i].Avg12 = &avg
		}
	}
	return points
}

// --- Nombre FIRE et progression ---------------------------------------------

// FireNumber = dépenses annuelles / taux de retrait (règle des 4% par défaut).
func FireNumber(annualExpenses, withdrawalRate string) (float64, error) {
	expenses, err := strconv.ParseFloat(annualExpenses, 64)
	if err != nil {
		return 0, fmt.Errorf("fire: dépenses annuelles invalides %q: %w", annualExpenses, err)
	}
	rate, err := strconv.ParseFloat(withdrawalRate, 64)
	if err != nil {
		return 0, fmt.Errorf("fire: taux de retrait invalide %q: %w", withdrawalRate, err)
	}
	if rate <= 0 {
		return 0, fmt.Errorf("fire: taux de retrait doit être positif (reçu %v)", rate)
	}
	return expenses / rate, nil
}

// Progression = actifs liquides / nombre FIRE (spec V3 : "actifs liquides
// consolidés perso (comptes + assets is_liquid)"). fireNumber <= 0 renvoie une
// erreur explicite plutôt qu'une division par zéro ou un ratio négatif absurde.
func Progression(liquidAssets float64, fireNumber float64) (float64, error) {
	if fireNumber <= 0 {
		return 0, fmt.Errorf("fire: nombre FIRE doit être positif (reçu %v)", fireNumber)
	}
	return liquidAssets / fireNumber, nil
}

// --- Projection --------------------------------------------------------------

// ProjectionYear est le capital projeté à une date annuelle donnée (Year=0 :
// capital de départ, à startDate — Year=1..30 : après n années de projection).
type ProjectionYear struct {
	Year    int    `json:"year"`
	Date    string `json:"date"` // "YYYY-MM-DD"
	Capital string `json:"capital"`
}

// ProjectionResult est le résultat complet d'un scénario projeté.
type ProjectionResult struct {
	FireNumber  string           `json:"fire_number"`
	Years       []ProjectionYear `json:"years"`
	ReachedDate *string          `json:"reached_date,omitempty"` // nil si jamais atteint en 30 ans
}

// projectionYears est l'horizon de projection (spec V3 : "série annuelle 30 ans").
const projectionYears = 30

// Project simule un scénario FIRE mois par mois sur 30 ans : chaque mois,
// capital = capital × (1+r_réel)^(1/12) + épargne_mensuelle, où
// r_réel = (1+rendement_attendu)/(1+inflation) − 1 (taux réel ANNUEL, converti
// en facteur mensuel par sa racine 12-ième — spec V3 exacte). La série de
// sortie ne retient que les instantanés annuels (tous les 12 mois), mais la
// recherche de la date d'atteinte du nombre FIRE (capital >= fireNumber) est
// faite MOIS PAR MOIS (sinon une atteinte en cours d'année serait manquée ou
// retardée d'jusqu'à 11 mois dans le rapport).
//
// initialCapital et monthlySavings sont déjà des float64 (pas des string
// NUMERIC) : contrairement à loan.go (échéancier exact au centime, comparé
// à un relevé bancaire réel), une projection à 30 ans est une SIMULATION
// approximative par construction (rendement/inflation attendus, pas mesurés)
// — la précision du centime n'a pas de sens ici, capital est arrondi à 2
// décimales uniquement à l'affichage (jamais à chaque itération, pour ne pas
// cumuler d'erreur d'arrondi sur 360 mois, cf. golden test).
func Project(initialCapital, monthlySavings, expectedReturn, inflation, withdrawalRate, annualExpenses float64, startDate time.Time) (ProjectionResult, error) {
	if withdrawalRate <= 0 {
		return ProjectionResult{}, fmt.Errorf("fire: taux de retrait doit être positif (reçu %v)", withdrawalRate)
	}
	fireNumber := annualExpenses / withdrawalRate

	rReal := (1+expectedReturn)/(1+inflation) - 1
	monthlyFactor := math.Pow(1+rReal, 1.0/12.0)

	result := ProjectionResult{
		FireNumber: formatAmount(fireNumber),
		Years:      make([]ProjectionYear, 0, projectionYears+1),
	}
	result.Years = append(result.Years, ProjectionYear{Year: 0, Date: startDate.Format("2006-01-02"), Capital: formatAmount(initialCapital)})

	capital := initialCapital
	var reachedDate *string
	if capital >= fireNumber {
		d := startDate.Format("2006-01-02")
		reachedDate = &d
	}

	totalMonths := projectionYears * 12
	for month := 1; month <= totalMonths; month++ {
		capital = capital*monthlyFactor + monthlySavings
		date := startDate.AddDate(0, month, 0)
		if reachedDate == nil && capital >= fireNumber {
			d := date.Format("2006-01-02")
			reachedDate = &d
		}
		if month%12 == 0 {
			result.Years = append(result.Years, ProjectionYear{
				Year: month / 12, Date: date.Format("2006-01-02"), Capital: formatAmount(capital),
			})
		}
	}
	result.ReachedDate = reachedDate
	return result, nil
}

// formatAmount arrondit à 2 décimales à l'AFFICHAGE seulement (jamais en
// cours de simulation, cf. commentaire de Project).
func formatAmount(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', 2, 64)
}
