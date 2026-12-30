// Package sync synchronise les comptes/transactions Enable Banking vers
// PostgreSQL : c'est le cœur métier du jalon V1 de fire.
//
// dedup.go porte la logique de déduplication (spec V1, "cœur critique") —
// entièrement PURE (aucun accès DB/réseau), pour rester testable
// exhaustivement sans dépendance externe.
package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// digitRun5Plus détecte les séquences de 5 chiffres consécutifs ou plus
// (numéros de carte masqués, références de paiement variables d'un relevé à
// l'autre pour un même prélèvement récurrent) — spec : "suppression des
// séquences de chiffres > 4".
var digitRun5Plus = regexp.MustCompile(`\d{5,}`)

// whitespaceRun collapse toute suite d'espaces (y compris tabulations/retours
// à la ligne résiduels d'un remittance_information multi-lignes) en un seul
// espace.
var whitespaceRun = regexp.MustCompile(`\s+`)

// normalizeDescription applique, dans cet ordre : passage en MAJUSCULES,
// suppression des séquences de 5+ chiffres, effondrement des espaces,
// puis trim final. L'ordre (digits avant collapse) garantit qu'une séquence
// de chiffres entourée d'espaces ne laisse pas un double-espace résiduel non
// recollé.
func normalizeDescription(s string) string {
	up := strings.ToUpper(s)
	stripped := digitRun5Plus.ReplaceAllString(up, "")
	collapsed := whitespaceRun.ReplaceAllString(stripped, " ")
	return strings.TrimSpace(collapsed)
}

// computeBaseDedupHash calcule sha256(account_id|booking_date|amount|currency|norm(description))
// en hex. bookingDate est la date ISO (YYYY-MM-DD) telle que renvoyée par
// l'API ; amount est le montant SIGNÉ (débit négatif, cf. signedAmount) —
// jamais le montant brut Enable Banking (qui peut être positif pour un
// débit selon l'ASPSP, cf. credit_debit_indicator).
func computeBaseDedupHash(accountID, bookingDate, amount, currency, description string) string {
	norm := normalizeDescription(description)
	raw := accountID + "|" + bookingDate + "|" + amount + "|" + currency + "|" + norm
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// dedupInput est l'entrée minimale de assignDedupHashes — découplée du type
// Enable Banking pour que dedup.go n'ait aucune dépendance externe.
type dedupInput struct {
	EntryReference string // clé de tri stable, peut être vide
	BookingDate    string // ISO YYYY-MM-DD
	Amount         string // signé
	Currency       string
	Description    string
}

// assignDedupHashes calcule le dedup_hash de chaque élément d'un lot, avec
// suffixage déterministe des doublons (spec) :
//
//  1. Tri STABLE du lot par EntryReference croissant (les éléments sans
//     EntryReference, chaîne vide, se trient avant tout élément qui en a un —
//     entre eux, l'ordre d'apparition original du lot API est conservé grâce
//     à la stabilité du tri).
//  2. Hash de base = sha256(account_id|booking_date|amount|currency|norm(description)).
//  3. En cas de collision (plusieurs éléments du lot partagent le même hash
//     de base — vrais doublons le même jour), la 1ère occurrence garde le
//     hash de base tel quel, les suivantes reçoivent le suffixe "#2", "#3"...
//     par ordre d'apparition APRÈS le tri de l'étape 1. Déterministe : rejouer
//     le même lot (même ordre après tri) produit exactement les mêmes hash,
//     donc ON CONFLICT (dedup_hash) reconnaît bien les doublons entre deux
//     synchronisations successives (idempotence).
//
// Renvoie, dans l'ordre trié, le hash final (avec suffixe éventuel) pour
// chaque élément du lot d'entrée (même longueur, même index logique après tri
// — l'appelant doit réassocier via l'ordre renvoyé, cf. sync.go).
func assignDedupHashes(accountID string, items []dedupInput) []string {
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return items[order[a]].EntryReference < items[order[b]].EntryReference
	})

	counts := make(map[string]int, len(items))
	hashes := make([]string, len(items)) // indexé comme items (ordre d'ENTRÉE), pas comme "order"
	for _, idx := range order {
		it := items[idx]
		base := computeBaseDedupHash(accountID, it.BookingDate, it.Amount, it.Currency, it.Description)
		counts[base]++
		if n := counts[base]; n > 1 {
			hashes[idx] = fmt.Sprintf("%s#%d", base, n)
		} else {
			hashes[idx] = base
		}
	}
	return hashes
}
