// Package tax estime la TVA mensuelle et les provisions annuelles de la SASU.
package tax

import (
	"regexp"
	"strconv"
	"time"
)

func HTFromTTC(ttc, vatRate float64) float64 { return ttc / (1 + vatRate) }

func EstimateCSG(bnc, rate float64) float64 {
	if bnc <= 0 {
		return 0
	}
	return bnc * rate
}

var vatToken = regexp.MustCompile(`(?i)\bTVA[0-9]?-(0[1-9]|1[0-2])([0-9]{4})\b`)

func VATPaymentPeriod(description string) (time.Time, bool) {
	match := vatToken.FindStringSubmatch(description)
	if match == nil {
		return time.Time{}, false
	}
	code, err := time.Parse("012006", match[1]+match[2])
	if err != nil || code.Year() == 0 {
		return time.Time{}, false
	}
	return code.AddDate(0, -1, 0), true
}

// Rates applique les mêmes valeurs de repli au job et à la synthèse.
func Rates(settings map[string]string) (regime string, csg, vat float64) {
	rate := func(key string, fallback float64) float64 {
		v, err := strconv.ParseFloat(settings[key], 64)
		if err == nil && v >= 0 && v <= 1 {
			return v
		}
		return fallback
	}
	regime = "ir"
	if settings["tax_regime"] == "is" {
		regime = "is"
	}
	return regime, rate("csg_rate", 0.097), rate("vat_rate", 0.20)
}

const vatDivisor = 1.2

// isReducedRate/isReducedThreshold/isNormalRate reflètent le barème IS PME
// français (spec V3 : "15% jusqu'à 42 500€ de résultat estimé... puis 25%").
const (
	isReducedRate      = 0.15
	isReducedThreshold = 42500.0
	isNormalRate       = 0.25
)

// EstimateVAT calcule la TVA collectée sur un CA TTC encaissé donné
// (TTC moins HT). CA négatif ou nul (aucun encaissement, ou anomalie de
// saisie) -> 0, jamais une provision négative absurde.
func EstimateVAT(caTTC, vatRate float64) float64 {
	if caTTC <= 0 {
		return 0
	}
	return caTTC - HTFromTTC(caTTC, vatRate)
}

// EstimateISBase calcule le résultat estimé (base de calcul de l'IS) à partir
// de montants TTC/nets (correctif review V3, G2) : CA et frais professionnels
// sont encaissés/payés TTC (même preuve que EstimateVAT) et doivent être
// ramenés en HT (/1,2, approximation documentée — pas de ventilation réelle
// par taux de TVA) AVANT d'être combinés ; les rémunérations versées, elles,
// sont NETTES et ne portent PAS de TVA (un salaire n'est jamais soumis à la
// TVA), donc soustraites TELLES QUELLES, après la division. fraisTTC et
// remunerationNet sont déjà négatifs (convention débit/crédit du reste de
// fire) : (caTTC + fraisTTC) est donc littéralement "CA − frais" avant
// passage en HT.
func EstimateISBase(caTTC, fraisTTC, remunerationNet float64) float64 {
	return (caTTC+fraisTTC)/vatDivisor + remunerationNet
}

// EstimateIS applique le barème réduit (15% jusqu'à 42 500€ de résultat) puis
// normal (25% au-delà) — barème PAR TRANCHE (comme l'impôt sur le revenu),
// PAS un taux unique appliqué à tout le résultat dès que le seuil est
// dépassé : un résultat de 50 000€ paie 15%×42 500 + 25%×(50 000−42 500),
// jamais 25%×50 000. Résultat négatif ou nul (déficit) -> 0, jamais un impôt
// négatif.
func EstimateIS(resultat float64) float64 {
	if resultat <= 0 {
		return 0
	}
	if resultat <= isReducedThreshold {
		return resultat * isReducedRate
	}
	return isReducedThreshold*isReducedRate + (resultat-isReducedThreshold)*isNormalRate
}
