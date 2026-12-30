package rules

import (
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
)

// transferDateWindow est l'écart maximal toléré entre les deux jambes d'un
// virement interne détecté par appariement montant/signe (heuristique b, et
// filet de sécurité pour l'heuristique a) — spec V2 : "≤ 3 jours".
const transferDateWindow = 3 * 24 * time.Hour

// transferKeywords (G3, revue adversariale du 2026-08-03) : l'heuristique (b)
// (montant/signe/date, sans IBAN dans le texte) exige EN PLUS qu'AU MOINS
// UNE des deux jambes porte un indice textuel de virement — sans ce garde,
// une pure coïncidence de montant/date (ex. -100€ resto un jour, +100€
// remboursement Vinted trois jours après, sur deux comptes différents) serait
// appariée à tort. Recherche insensible à la casse, substrings volontairement
// larges : "VIR" couvre "VIR"/"VIREMENT"/"VIRT", "TRANSF" couvre
// "TRANSFERT"/"TRANSFER".
var transferKeywords = []string{"VIR", "TRANSF", "REGULARISATION"}

// TransferCandidate est l'entrée minimale dont DetectInternalTransfers a
// besoin — une transaction NON catégorisée. EntityID est REQUIS (G2, revue
// adversariale) : les deux jambes d'une paire doivent appartenir à la MÊME
// entité patrimoniale (perso ou SASU) — un virement la société → perso
// (rémunération, dividende) n'est PAS un mouvement interne au sens de cette
// détection, même si l'IBAN ou le montant/date coïncident ; il doit rester
// catégorisable par les règles métier (ex. "salaire") ou partir en revue.
// Date est la date EFFECTIVE utilisée pour l'appariement (résolue par
// l'appelant : booking_date si connue, sinon value_date — jamais zero-value
// pour un candidat réellement fourni, cf. processor.go). Le statut
// (booked/pending) N'EST PAS un champ de ce type : processor.go EXCLUT déjà
// les transactions pending de la construction de ce slice (G1, revue
// adversariale — une jambe éphémère, remplacée en bloc à chaque sync via
// ReplacePendingTransactions, n'a pas de sens durable à apparier, et
// provoquait une violation de contrainte FK en boucle).
type TransferCandidate struct {
	ID           uuid.UUID
	AccountID    uuid.UUID
	EntityID     uuid.UUID
	Date         time.Time
	Amount       string // décimal signé
	Counterparty string
	Description  string
}

// AccountIBAN associe un compte connu de la base à son IBAN — IBAN vide si le
// compte n'en a pas (résolu manuellement, ou pas encore renvoyé par la banque).
type AccountIBAN struct {
	AccountID uuid.UUID
	IBAN      string
}

// TransferPair est une paire de jambes reconnues comme un même virement
// interne (ordre non signifiant : LegA/LegB sont symétriques).
type TransferPair struct {
	LegA, LegB uuid.UUID
	// Heuristic documente laquelle des deux heuristiques a produit cette paire
	// ("iban" ou "amount_date").
	Heuristic string
	// NeedsReview (G3, revue adversariale) : true pour une paire trouvée par
	// l'heuristique (b) — signal plus faible (pas de preuve documentaire IBAN,
	// seulement montant+date+mot-clé), l'humain confirme en revue. false pour
	// l'heuristique (a) (IBAN explicite, même entité désormais garantie par
	// construction — cf. TransferCandidate.EntityID) : confiance suffisante
	// pour ne pas exiger de revue.
	NeedsReview bool
}

// DetectInternalTransfers détecte les virements internes parmi candidates —
// fonction PURE (aucun accès DB/réseau, comme rules.go), testable
// exhaustivement. candidates DOIT être fourni dans un ordre stable et
// déterministe par l'appelant (ex. trié par id croissant) : à égalité
// d'écart de date entre plusieurs candidats possibles pour une même jambe, le
// premier rencontré dans cet ordre est retenu — reproductible d'un run à
// l'autre sur le même jeu de données, jamais un choix arbitraire dépendant de
// l'ordre d'itération d'une map.
//
// Deux heuristiques, appliquées DANS CET ORDRE (spec V2) :
//
//  1. IBAN dans le texte : la contrepartie ou la description d'une
//     transaction contient l'IBAN d'un AUTRE compte connu de cette base — signal
//     fort (la banque a documenté explicitement le compte destinataire/source).
//     On cherche alors, sur CE compte identifié ET DE MÊME ENTITÉ (G2), la
//     transaction candidate de montant exactement opposé (même valeur
//     absolue, signe inverse) la plus proche en date (≤ transferDateWindow).
//  2. Paire montant/signe/date DE MÊME ENTITÉ, avec un indice textuel de
//     virement sur au moins une jambe (G3, cf. transferKeywords) : parmi les
//     transactions non encore appariées d'un AUTRE compte de la MÊME entité,
//     celle de montant exactement opposé la plus proche en date
//     (≤ transferDateWindow).
//
// Prudence (spec V2 + revue adversariale) : jamais deux transactions du même
// compte appariées ; jamais deux transactions d'entités DIFFÉRENTES appariées
// (G2 — un virement la société→perso doit rester catégorisable par les
// règles métier, pas absorbé silencieusement comme "interne") ; jamais un
// montant de 0,00 apparié (M4 — pré-autorisations carte, qui se compensent
// souvent en 0 sans être un virement) ; jamais une jambe déjà appariée
// re-sollicitée (used, tenu à jour au fil de l'algorithme, sur les DEUX
// heuristiques) ; une transaction de même montant ET même signe (faux ami)
// n'est JAMAIS retenue (comparaison à un montant EXACTEMENT opposé) ; en cas
// d'ambiguïté (plusieurs candidats à égalité de date la plus proche), la
// paire choisie est loggée en INFO pour audit a posteriori.
//
// Performance : le montant de chaque candidat est parsé UNE SEULE fois
// (amountIndex, ci-dessous) et indexé par valeur en centimes — la recherche
// d'une contrepartie de montant opposé (heuristique b, potentiellement sur
// tout le lot) est ainsi en moyenne O(taille du bucket), pas O(n) par
// candidat, ce qui compte pour un rejeu complet sur l'historique existant
// (~5000 transactions en prod au moment du jalon V2).
func DetectInternalTransfers(candidates []TransferCandidate, ibans []AccountIBAN, logger *slog.Logger) []TransferPair {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	ibanByAccount := make(map[uuid.UUID]string, len(ibans))
	for _, a := range ibans {
		if n := normalizeIBAN(a.IBAN); n != "" {
			ibanByAccount[a.AccountID] = n
		}
	}

	// cents[i] / centsOK[i] : montant de candidates[i] en centimes, parsé une
	// seule fois. amountIndex[cents] : indices (dans l'ordre d'entrée) de tous
	// les candidats de ce montant EXACT (signé) — la contrepartie recherchée
	// pour un candidat de montant c est toujours dans amountIndex[-c]. M4 :
	// un montant à 0 n'est JAMAIS indexé (ne peut donc jamais être trouvé
	// comme contrepartie) — cf. boucle ci-dessous.
	cents := make([]int64, len(candidates))
	centsOK := make([]bool, len(candidates))
	amountIndex := make(map[int64][]int, len(candidates))
	for i, c := range candidates {
		v, ok := parseAmountCents(c.Amount)
		cents[i], centsOK[i] = v, ok
		if ok && v != 0 {
			amountIndex[v] = append(amountIndex[v], i)
		}
	}

	used := make(map[uuid.UUID]bool, len(candidates))
	var pairs []TransferPair

	finder := &peerFinder{candidates: candidates, cents: cents, centsOK: centsOK, amountIndex: amountIndex, used: used}

	// --- Heuristique (a) : IBAN dans le texte, même entité ----------------
	for i := range candidates {
		c := candidates[i]
		// M4 : un candidat de montant 0 ne peut jamais être LUI-MÊME source
		// d'un appariement (même si, par construction, il ne peut de toute
		// façon jamais être trouvé comme contrepartie — cf. amountIndex).
		if used[c.ID] || cents[i] == 0 || !centsOK[i] {
			continue
		}
		peerAccountID, found := findIBANInText(c, ibanByAccount)
		if !found || peerAccountID == c.AccountID {
			continue
		}
		peerIdx, ambiguous := finder.findBestPeer(i, func(other TransferCandidate) bool {
			return other.AccountID == peerAccountID && other.EntityID == c.EntityID
		})
		if peerIdx < 0 {
			continue
		}
		peer := candidates[peerIdx]
		if ambiguous {
			logger.Info("rules: appariement virement interne ambigu (IBAN), date la plus proche retenue",
				"leg_a", c.ID, "leg_b", peer.ID, "account_a", c.AccountID, "account_b", peer.AccountID)
		}
		used[c.ID] = true
		used[peer.ID] = true
		pairs = append(pairs, TransferPair{LegA: c.ID, LegB: peer.ID, Heuristic: "iban", NeedsReview: false})
	}

	// --- Heuristique (b) : paire montant/signe/date, même entité, ---------
	// --- indice textuel de virement requis sur au moins une jambe ---------
	for i := range candidates {
		c := candidates[i]
		if used[c.ID] || cents[i] == 0 || !centsOK[i] {
			continue
		}
		peerIdx, ambiguous := finder.findBestPeer(i, func(other TransferCandidate) bool {
			return other.AccountID != c.AccountID && other.EntityID == c.EntityID
		})
		if peerIdx < 0 {
			continue
		}
		peer := candidates[peerIdx]
		// G3 : sans indice textuel sur AU MOINS une jambe, une coïncidence de
		// montant/date n'est JAMAIS appariée par cette heuristique plus faible
		// (elle reste éligible aux règles métier / needs_review classique).
		if !hasTransferKeyword(c) && !hasTransferKeyword(peer) {
			continue
		}
		if ambiguous {
			logger.Info("rules: appariement virement interne ambigu (montant/date), date la plus proche retenue",
				"leg_a", c.ID, "leg_b", peer.ID, "account_a", c.AccountID, "account_b", peer.AccountID)
		}
		used[c.ID] = true
		used[peer.ID] = true
		pairs = append(pairs, TransferPair{LegA: c.ID, LegB: peer.ID, Heuristic: "amount_date", NeedsReview: true})
	}

	return pairs
}

// hasTransferKeyword (G3) teste si la contrepartie OU la description de c
// contient un des transferKeywords, insensible à la casse (comparaison
// simple ToUpper — ces mots-clés n'ont pas de diacritique, contrairement au
// matching général du moteur de règles, cf. containsFold dans rules.go).
func hasTransferKeyword(c TransferCandidate) bool {
	haystack := strings.ToUpper(c.Counterparty + " " + c.Description)
	for _, kw := range transferKeywords {
		if strings.Contains(haystack, kw) {
			return true
		}
	}
	return false
}

// findIBANInText cherche l'IBAN d'un AUTRE compte (jamais le sien) dans le
// texte contrepartie+description de c, normalisé (majuscules, espaces
// retirés — les IBAN sont parfois affichés avec des espaces tous les 4
// caractères dans un libellé bancaire). Renvoie le premier compte trouvé —
// en pratique une seule occurrence est attendue dans un libellé réel.
func findIBANInText(c TransferCandidate, ibanByAccount map[uuid.UUID]string) (uuid.UUID, bool) {
	haystack := normalizeIBAN(c.Counterparty + " " + c.Description)
	if haystack == "" {
		return uuid.Nil, false
	}
	for accountID, iban := range ibanByAccount {
		if accountID == c.AccountID {
			continue
		}
		if iban != "" && strings.Contains(haystack, iban) {
			return accountID, true
		}
	}
	return uuid.Nil, false
}

// normalizeIBAN met en majuscules et retire tous les espaces — un IBAN
// affiché dans un libellé bancaire l'est souvent par blocs de 4
// ("FR76 1234 5678 9012 3456 7890 123"), jamais collé à l'IBAN stocké en base
// (accounts.iban, toujours sans espace) sans cette normalisation.
func normalizeIBAN(s string) string {
	upper := strings.ToUpper(s)
	return strings.Join(strings.Fields(upper), "")
}

// peerFinder porte l'état partagé (montants pré-parsés, index par montant,
// jambes déjà utilisées) entre les deux heuristiques de DetectInternalTransfers.
type peerFinder struct {
	candidates  []TransferCandidate
	cents       []int64
	centsOK     []bool
	amountIndex map[int64][]int
	used        map[uuid.UUID]bool
}

// findBestPeer cherche, parmi les candidats de montant EXACTEMENT opposé à
// candidates[idx] (via amountIndex — jamais un scan linéaire de tout le lot)
// et satisfaisant accountFilter (compte différent ET même entité, posé par
// l'appelant — cf. G2), celui dont la date est la plus proche
// (≤ transferDateWindow). Renvoie l'index dans candidates (-1 si aucun), et
// ambiguous=true si plusieurs candidats étaient à égalité de meilleure
// distance (le premier rencontré dans amountIndex, donc dans l'ordre
// d'entrée d'origine, gagne — cf. commentaire de DetectInternalTransfers).
func (f *peerFinder) findBestPeer(idx int, accountFilter func(TransferCandidate) bool) (bestIdx int, ambiguous bool) {
	if !f.centsOK[idx] || f.cents[idx] == 0 {
		return -1, false
	}
	c := f.candidates[idx]
	bucket := f.amountIndex[-f.cents[idx]]

	bestIdx = -1
	var bestDelta time.Duration
	matchCount := 0

	for _, j := range bucket {
		if j == idx {
			continue
		}
		other := f.candidates[j]
		if f.used[other.ID] {
			continue
		}
		if !accountFilter(other) {
			continue
		}
		delta := c.Date.Sub(other.Date)
		if delta < 0 {
			delta = -delta
		}
		if delta > transferDateWindow {
			continue
		}
		matchCount++
		if bestIdx == -1 || delta < bestDelta {
			bestIdx = j
			bestDelta = delta
		}
	}

	return bestIdx, matchCount > 1
}
