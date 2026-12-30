// Package rules porte le moteur de catégorisation automatique de fire V2 :
// application des category_rules aux transactions (rules.go), détection des
// virements internes (internal_transfers.go), et l'orchestration
// base-de-données des deux (processor.go).
//
// rules.go est volontairement PURE (aucun accès DB/réseau) — comme
// internal/services/sync/dedup.go, c'est le cœur logique testable
// exhaustivement sans dépendance externe. processor.go fait le pont avec le
// repository.
package rules

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

// Transaction est l'entrée minimale dont Apply a besoin pour évaluer une
// category_rules — découplée du modèle de transaction complet pour que ce
// package n'ait aucune dépendance vers repository/sync.
type Transaction struct {
	AccountID    uuid.UUID
	EntityID     uuid.UUID
	Counterparty string
	Description  string
	Amount       string // décimal signé, ex. "-42.50" (NUMERIC(14,2) en string, jamais un float)
}

// Apply évalue rules (déjà filtrées is_active=true par l'appelant, cf.
// repository.ListActiveCategoryRules) contre tx et renvoie la première qui
// matche, au sens de la priorité la plus basse (ASC) gagne. matched=false si
// aucune règle ne matche (categoryID/ruleID sont alors nil).
//
// Tri défensif : rules est re-trié ICI (stable, par Priority croissant) même
// si l'appelant est censé fournir un lot déjà trié — l'invariant "priorité la
// plus basse gagne" doit tenir quel que soit l'ordre d'entrée, pas seulement
// quand le repository fait bien son travail. À priorité égale, l'ordre
// d'entrée est conservé (tri stable) : le repository trie lui-même par
// (priority ASC, created_at ASC, id ASC) pour un ordre total déterministe.
func Apply(tx Transaction, rules []models.CategoryRule) (categoryID *uuid.UUID, ruleID *uuid.UUID, matched bool) {
	sorted := sortedByPriority(rules)
	for i := range sorted {
		r := sorted[i]
		if !r.IsActive {
			continue
		}
		if matches(tx, r) {
			cat := r.CategoryID
			rid := r.ID
			return &cat, &rid, true
		}
	}
	return nil, nil, false
}

// sortedByPriority renvoie une copie de rules triée par Priority croissant
// (tri stable — cf. commentaire de Apply).
func sortedByPriority(rules []models.CategoryRule) []models.CategoryRule {
	out := make([]models.CategoryRule, len(rules))
	copy(out, rules)
	// Tri par insertion stable : le lot est toujours petit (dizaines de
	// règles, jamais des milliers) — pas besoin de sort.Slice ici, une
	// implémentation manuelle évite un import supplémentaire pour un tri
	// trivial. Stable par construction (insertion classique).
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && out[j].Priority < out[j-1].Priority {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
	return out
}

// Matches expose matches() publiquement pour POST /api/v1/category-rules/preview
// (internal/handlers/category_rules.go) : la preview d'une règle en cours de
// rédaction (pas encore enregistrée, donc pas dans un lot passé à Apply) doit
// réutiliser EXACTEMENT la même logique de matching que le moteur réel —
// jamais une réplique divergente en SQL ou en JS côté front.
func Matches(tx Transaction, r models.CategoryRule) bool {
	return matches(tx, r)
}

// matches applique un AND logique sur tous les critères NON-NULS de la
// règle : un critère absent (pattern vide, borne nil, id nil) est ignoré,
// jamais traité comme "ne matche jamais" — une règle sans aucun critère rempli
// matcherait donc TOUT, ce qui est intentionnel (à l'appelant de ne pas créer
// une telle règle par erreur ; le front avertit via /preview avant sauvegarde).
func matches(tx Transaction, r models.CategoryRule) bool {
	if r.CounterpartyPattern != "" && !containsFold(tx.Counterparty, r.CounterpartyPattern) {
		return false
	}
	if r.DescriptionPattern != "" && !containsFold(tx.Description, r.DescriptionPattern) {
		return false
	}
	if r.AmountMin != nil || r.AmountMax != nil {
		// Montant absolu (V2, choix documenté) : les bornes amount_min/amount_max
		// d'une règle s'appliquent à la VALEUR ABSOLUE du montant de la
		// transaction, jamais au montant signé. Raison : côté opérateur (l’utilisateur
		// créant une règle depuis l'UI), le signe débit/négatif est une
		// convention bancaire, pas un critère métier — "abonnement Netflix entre
		// 10€ et 20€" doit matcher le débit -15.99€ sans que l'utilisateur ait à
		// se souvenir d'inverser le signe des bornes. Un même seuil couvre aussi
		// le cas rare d'un remboursement/avoir de la même contrepartie (montant
		// positif) sans qu'il faille une seconde règle.
		amountCents, ok := parseAmountCents(tx.Amount)
		if !ok {
			return false // montant illisible : ne matche jamais une règle à bornes (fail-closed)
		}
		abs := amountCents
		if abs < 0 {
			abs = -abs
		}
		if r.AmountMin != nil {
			minCents, ok := parseAmountCents(*r.AmountMin)
			if !ok || abs < minCents {
				return false
			}
		}
		if r.AmountMax != nil {
			maxCents, ok := parseAmountCents(*r.AmountMax)
			if !ok || abs > maxCents {
				return false
			}
		}
	}
	if r.AccountID != nil && *r.AccountID != tx.AccountID {
		return false
	}
	if r.EntityID != nil && *r.EntityID != tx.EntityID {
		return false
	}
	return true
}

// containsFold teste si needle apparaît dans haystack, insensible à la casse
// ET aux accents ("si simple" — spec V2) : normalisation = majuscules +
// suppression des diacritiques (NFD-like manuel, sans dépendance
// golang.org/x/text/unicode/norm — la table de correspondance ci-dessous
// couvre les lettres accentuées françaises usuelles dans un libellé bancaire,
// largement suffisant pour ce cas d'usage ; pas une normalisation Unicode
// générale).
//
// C'est un `strings.Contains` sur du texte normalisé, PAS un SQL
// ILIKE — correctif d'un commentaire trompeur (F4, revue adversariale du
// 2026-08-03) qui prétendait à tort qu'un chemin SQL `ILIKE` équivalent
// existait quelque part en base pour le matching de règles. Il n'existe pas :
// TOUT le matching (moteur réel ET preview) passe par CETTE fonction, en Go,
// jamais en SQL. La différence de sémantique compte si jamais le pattern
// saisi par l'utilisateur contient littéralement un caractère `%` ou `_` :
// `ILIKE` les traiterait comme des jokers, `containsFold` les traite comme
// des caractères LITTÉRAUX (comportement de `strings.Contains`) — jamais de
// pattern-matching façon LIKE ici, volontairement, pour rester prévisible
// dans l'UI de création de règle.
func containsFold(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(foldAccents(haystack), foldAccents(needle))
}

// foldAccents met en majuscules et retire les diacritiques des lettres
// accentuées françaises courantes.
func foldAccents(s string) string {
	upper := strings.ToUpper(s)
	var b strings.Builder
	b.Grow(len(upper))
	for _, r := range upper {
		b.WriteRune(stripDiacritic(r))
	}
	return b.String()
}

// diacriticMap couvre les lettres accentuées majuscules françaises usuelles
// (libellés bancaires : contreparties/descriptions FR).
var diacriticMap = map[rune]rune{
	'À': 'A', 'Á': 'A', 'Â': 'A', 'Ã': 'A', 'Ä': 'A', 'Å': 'A',
	'È': 'E', 'É': 'E', 'Ê': 'E', 'Ë': 'E',
	'Ì': 'I', 'Í': 'I', 'Î': 'I', 'Ï': 'I',
	'Ò': 'O', 'Ó': 'O', 'Ô': 'O', 'Õ': 'O', 'Ö': 'O',
	'Ù': 'U', 'Ú': 'U', 'Û': 'U', 'Ü': 'U',
	'Ç': 'C', 'Ñ': 'N', 'Ý': 'Y', 'Œ': 'O', 'Æ': 'A',
}

func stripDiacritic(r rune) rune {
	if mapped, ok := diacriticMap[r]; ok {
		return mapped
	}
	if unicode.Is(unicode.Mn, r) {
		return -1 // ne devrait pas arriver (entrée déjà composée), défensif
	}
	return r
}

// ParseAmountCents expose parseAmountCents publiquement — utilisé par
// cmd/server/main.go pour convertir FIRE_REVIEW_MIN_AMOUNT (config.Config,
// une chaîne comme les autres montants de fire) en centimes AVANT de
// construire Processor.ReviewMinAmountCents, en réutilisant le même
// parseur EXACT (jamais un float64) que le reste du moteur.
func ParseAmountCents(s string) (int64, bool) {
	return parseAmountCents(s)
}

// parseAmountCents parse un décimal NUMERIC(14,2)-like (signe optionnel,
// point décimal, au plus 2 décimales) en centimes entiers — comparaison
// EXACTE sans les arrondis d'un float64, cohérent avec le reste du code (les
// montants voyagent toujours en string, jamais convertis en float ailleurs
// dans fire, cf. internal/services/sync). ok=false si s n'est pas un décimal
// valide dans ce format.
func parseAmountCents(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	neg := false
	if s[0] == '+' || s[0] == '-' {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" {
		return 0, false
	}
	intPart, fracPart, hasFrac := strings.Cut(s, ".")
	if intPart == "" {
		intPart = "0"
	}
	if hasFrac {
		if len(fracPart) > 2 {
			return 0, false // plus de 2 décimales : hors du format NUMERIC(14,2)
		}
		for len(fracPart) < 2 {
			fracPart += "0"
		}
	} else {
		fracPart = "00"
	}
	digits := intPart + fracPart
	for _, c := range digits {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, false
	}
	if neg {
		n = -n
	}
	return n, true
}
