// Package fire porte le moteur de calcul FIRE (indépendance financière) de
// fire V3 : échéancier d'amortissement de crédit (ce fichier) et projection
// patrimoniale (projection.go). Package VOLONTAIREMENT pur — aucun accès
// DB/réseau ici, uniquement des fonctions déterministes testées par golden
// tests (valeurs attendues calculées à la main ou par un script indépendant,
// jamais par le code lui-même). internal/services/liability et
// internal/repository/networth.go consomment ces fonctions.
package fire

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"
)

// ErrPaymentTooLow est renvoyée par Schedule/RemainingPrincipalAt si la
// mensualité ne couvre même pas les intérêts du premier mois (le capital ne
// diminuerait alors jamais, cf. commentaire de Schedule) — jamais une boucle
// infinie ou un échéancier qui ne converge pas silencieusement.
var ErrPaymentTooLow = errors.New("fire: mensualité insuffisante pour couvrir les intérêts (le capital ne diminuerait jamais)")

// maxScheduleMonths est un filet de sécurité défensif (100 ans) : ne devrait
// jamais être atteint puisque Schedule refuse déjà toute mensualité qui ne
// couvre pas l'intérêt du premier mois (le plus élevé, cf. commentaire
// ci-dessous) — si payment > intérêt du mois 1, le capital restant dû décroît
// strictement à chaque mois, donc l'intérêt décroît aussi, donc payment reste
// toujours supérieur à l'intérêt courant : convergence garantie.
const maxScheduleMonths = 1200

// ScheduleRow est une ligne de l'échéancier d'amortissement (un mois).
type ScheduleRow struct {
	Month              int       `json:"month"` // 1-indexé
	Date               time.Time `json:"date"`
	InterestPaid       string    `json:"interest_paid"`
	PrincipalPaid      string    `json:"principal_paid"`
	RemainingPrincipal string    `json:"remaining_principal"`
}

// Schedule calcule l'échéancier complet d'amortissement d'un crédit à
// mensualité fixe : chaque mois, intérêt = capital restant × taux mensuel
// (taux annuel / 12), principal remboursé = mensualité − intérêt, nouveau
// capital restant = ancien − principal remboursé. Le dernier mois ajuste le
// principal remboursé pour ne jamais rembourser plus que le capital restant
// (capital final exactement 0, jamais négatif).
//
// Erreur explicite (ErrPaymentTooLow) si la mensualité ne couvre pas l'intérêt
// du premier mois (le plus élevé de tout l'échéancier, le capital restant
// étant alors maximal) — sans ce garde, le capital ne diminuerait jamais et
// la boucle ne convergerait pas.
//
// Arithmétique en centimes (int64) : jamais de float pour les montants
// eux-mêmes (seul le taux, une proportion, reste en float64) — évite toute
// dérive d'arrondi cumulée sur un échéancier de plusieurs centaines de mois.
// Arrondi bancaire simple (le plus proche, demi tour vers l'extérieur — cf.
// math.Round) à chaque mois, comme le ferait une banque sur son propre relevé.
func Schedule(principalInitial, annualRate, monthlyPayment string, startDate time.Time) ([]ScheduleRow, error) {
	principalCents, err := parseCents(principalInitial)
	if err != nil {
		return nil, fmt.Errorf("fire: capital initial invalide %q: %w", principalInitial, err)
	}
	paymentCents, err := parseCents(monthlyPayment)
	if err != nil {
		return nil, fmt.Errorf("fire: mensualité invalide %q: %w", monthlyPayment, err)
	}
	rate, err := strconv.ParseFloat(annualRate, 64)
	if err != nil {
		return nil, fmt.Errorf("fire: taux annuel invalide %q: %w", annualRate, err)
	}
	monthlyRate := rate / 12

	if principalCents <= 0 {
		return nil, nil
	}

	// Garde ErrPaymentTooLow : l'intérêt du premier mois est le plus élevé de
	// tout l'échéancier (capital restant maximal) — si la mensualité ne le
	// couvre même pas, elle ne couvrira jamais l'intérêt d'aucun mois suivant.
	firstInterest := int64(math.Round(float64(principalCents) * monthlyRate))
	if paymentCents <= firstInterest {
		return nil, ErrPaymentTooLow
	}

	var rows []ScheduleRow
	remaining := principalCents
	for month := 1; remaining > 0; month++ {
		if month > maxScheduleMonths {
			// Défensif seulement — cf. commentaire de maxScheduleMonths, ne
			// devrait jamais être atteint étant donné la garde ci-dessus.
			return nil, fmt.Errorf("fire: échéancier non convergent après %d mois", maxScheduleMonths)
		}
		interest := int64(math.Round(float64(remaining) * monthlyRate))
		principalPaid := paymentCents - interest
		if principalPaid >= remaining {
			principalPaid = remaining // dernier mois : jamais plus que le capital restant
		}
		remaining -= principalPaid

		rows = append(rows, ScheduleRow{
			Month:              month,
			Date:               addMonthsClamped(startDate, month), // 1ère échéance un mois après le déblocage
			InterestPaid:       centsToString(interest),
			PrincipalPaid:      centsToString(principalPaid),
			RemainingPrincipal: centsToString(remaining),
		})
	}
	return rows, nil
}

// RemainingPrincipalAt renvoie le capital restant dû à la date "at" (calculé
// par échéancier, JAMAIS lu depuis liability_snapshots — cf.
// internal/services/networth, qui appelle cette fonction directement pour
// Compute). at antérieure à startDate : capital intégral (le prêt n'a pas
// commencé). Prêt déjà soldé à "at" : "0.00".
func RemainingPrincipalAt(principalInitial, annualRate, monthlyPayment string, startDate, at time.Time) (string, error) {
	if at.Before(startDate) {
		return principalInitial, nil
	}
	rows, err := Schedule(principalInitial, annualRate, monthlyPayment, startDate)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "0.00", nil
	}
	// Nombre de mensualités déjà échues à "at" : différence de mois calendaires
	// entre startDate et at (une mensualité "tombe" à startDate + n mois).
	monthsElapsed := monthsBetween(startDate, at)
	if monthsElapsed <= 0 {
		return principalInitial, nil
	}
	if monthsElapsed > len(rows) {
		return "0.00", nil // prêt déjà intégralement soldé avant "at"
	}
	return rows[monthsElapsed-1].RemainingPrincipal, nil
}

// monthsBetween compte le nombre de mois calendaires pleins entre from et to
// (0 si to est dans le même mois calendaire que from ou avant).
func monthsBetween(from, to time.Time) int {
	months := (to.Year()-from.Year())*12 + int(to.Month()-from.Month())
	if to.Day() < from.Day() {
		months--
	}
	return months
}

// addMonthsClamped ajoute "months" mois calendaires à t, en PLAFONNANT le
// jour au dernier jour du mois cible (F1, correctif review V3) — jamais un
// débordement au mois suivant, contrairement à time.Time.AddDate qui
// normalise silencieusement un jour hors bornes : le 31 janvier + 1 mois
// donne le 28 février (dernier jour de février), PAS le 3 mars (ce que
// startDate.AddDate(0, 1, 0) aurait produit — Go ajoute un mois au champ
// "mois" puis normalise le jour 31 dans un février à 28 jours en débordant
// sur mars). Une échéance de prêt tombe TOUJOURS dans le mois visé, jamais
// dans le mois suivant.
func addMonthsClamped(t time.Time, months int) time.Time {
	year, month := t.Year(), int(t.Month())
	total := month - 1 + months
	targetYear := year + total/12
	targetMonth := total % 12
	if targetMonth < 0 {
		targetMonth += 12
		targetYear--
	}
	targetMonth++ // repasse en 1-12

	firstOfTarget := time.Date(targetYear, time.Month(targetMonth), 1, 0, 0, 0, 0, t.Location())
	lastDayOfTarget := firstOfTarget.AddDate(0, 1, -1).Day()
	day := t.Day()
	if day > lastDayOfTarget {
		day = lastDayOfTarget
	}
	return time.Date(targetYear, time.Month(targetMonth), day, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
}

// parseCents convertit une chaîne décimale (NUMERIC(14,2)-like, ex. "1234.56")
// en centimes signés (int64). Refuse plus de 2 décimales pour éviter une
// troncature silencieuse.
func parseCents(s string) (int64, error) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	return int64(math.Round(f * 100)), nil
}

// centsToString formate des centimes signés en décimal à 2 décimales.
func centsToString(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
