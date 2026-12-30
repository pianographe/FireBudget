package fire

import (
	"sort"
	"strconv"
)

// monthlyFlow agrège les montants signés d'un mois par kind de catégorie —
// socle PARTAGÉ par SavingsRate et MonthlyNetFlow (factorisé ici, correctif
// review V3 M4 : les deux fonctions doivent appliquer EXACTEMENT la même
// règle de plafonnement des remboursements, une divergence entre deux copies
// aurait été un bug latent).
type monthlyFlow struct {
	income, expense, tax, reimbursement float64
}

// aggregateMonthlyFlows regroupe txns par mois, EXCLUANT kind=internal/transfer
// et les virements internes appariés (mêmes règles que la spec V3 d'origine).
func aggregateMonthlyFlows(txns []SavingsTxn) map[string]*monthlyFlow {
	byMonth := make(map[string]*monthlyFlow)
	for _, t := range txns {
		if t.IsTransfer || t.CategoryKind == "internal" || t.CategoryKind == "transfer" {
			continue
		}
		amount, err := strconv.ParseFloat(t.Amount, 64)
		if err != nil {
			continue // défensif : un montant illisible ne doit jamais planter l'agrégat, juste être ignoré
		}
		f, ok := byMonth[t.Month]
		if !ok {
			f = &monthlyFlow{}
			byMonth[t.Month] = f
		}
		switch t.CategoryKind {
		case "income":
			f.income += amount
		case "expense":
			f.expense += amount
		case "tax":
			f.tax += amount
		case "reimbursement":
			f.reimbursement += amount
		}
	}
	return byMonth
}

// netExpenseOf combine dépenses et remboursements d'un mois (M4, correctif
// review V3) : net = expense (négatif) + reimbursement (positif) — un
// remboursement RÉDUIT la dépense, il n'est JAMAIS ajouté au revenu. Si le
// résultat devient positif (plus remboursé que dépensé ce mois-ci), il est
// plafonné à 0 (clamped=true) plutôt que de compter comme un gain — un
// "trop-remboursé" un mois donné ne doit jamais se comporter comme un revenu
// dans le taux d'épargne ou la moyenne mensuelle observée.
func netExpenseOf(f *monthlyFlow) (net float64, clamped bool) {
	net = f.expense + f.reimbursement
	if net > 0 {
		return 0, true
	}
	return net, false
}

// MonthlyFlowPoint est le flux net mensuel (revenu + dépense nette de
// remboursements + impôt, sommes SIGNÉES — mêmes exclusions que SavingsRate)
// d'un mois donné. Distinct de SavingsRatePoint : celui-ci exprime un montant
// en EUR, pas un ratio — consommé par Project pour la moyenne d'épargne
// mensuelle observée sur 12 mois quand un scénario n'a pas de
// MonthlySavingsOverride (spec V3).
type MonthlyFlowPoint struct {
	Month                string
	Net                  float64
	ReimbursementClamped bool
}

// MonthlyNetFlow calcule, pour chaque mois présent dans txns, le flux net —
// partage l'agrégation ET la règle de plafonnement des remboursements avec
// SavingsRate (aggregateMonthlyFlows/netExpenseOf), pour qu'elles ne puissent
// jamais diverger silencieusement.
func MonthlyNetFlow(txns []SavingsTxn) []MonthlyFlowPoint {
	byMonth := aggregateMonthlyFlows(txns)

	months := make([]string, 0, len(byMonth))
	for m := range byMonth {
		months = append(months, m)
	}
	sort.Strings(months)

	points := make([]MonthlyFlowPoint, len(months))
	for i, m := range months {
		f := byMonth[m]
		netExpense, clamped := netExpenseOf(f)
		points[i] = MonthlyFlowPoint{Month: m, Net: f.income + netExpense + f.tax, ReimbursementClamped: clamped}
	}
	return points
}

// AverageLast12 moyenne les N (<=12) derniers points de flux net — moyenne
// d'épargne mensuelle observée (spec V3). 0 si points est vide (aucune
// transaction catégorisée sur la fenêtre — jamais une division par zéro).
func AverageLast12(points []MonthlyFlowPoint) float64 {
	if len(points) == 0 {
		return 0
	}
	start := len(points) - 12
	if start < 0 {
		start = 0
	}
	window := points[start:]
	var sum float64
	for _, p := range window {
		sum += p.Net
	}
	return sum / float64(len(window))
}
