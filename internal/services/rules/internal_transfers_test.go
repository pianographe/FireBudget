package rules

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func day(n int) time.Time { return time.Date(2026, 8, n, 0, 0, 0, 0, time.UTC) }

func TestDetectInternalTransfers_ExactPair_AmountDate(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	legA := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-500.00", Counterparty: "Virement vers Livret A", Description: ""}
	legB := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(1), Amount: "500.00", Counterparty: "Virement de Compte courant", Description: ""}

	pairs := DetectInternalTransfers([]TransferCandidate{legA, legB}, nil, testLogger())
	if len(pairs) != 1 {
		t.Fatalf("len(pairs) = %d, want 1", len(pairs))
	}
	got := pairs[0]
	if !((got.LegA == legA.ID && got.LegB == legB.ID) || (got.LegA == legB.ID && got.LegB == legA.ID)) {
		t.Errorf("pair = %+v, want {%v,%v} en un ordre ou l'autre", got, legA.ID, legB.ID)
	}
	if got.Heuristic != "amount_date" {
		t.Errorf("heuristic = %q, want amount_date", got.Heuristic)
	}
	// G3 : heuristique amount_date -> needs_review=true.
	if !got.NeedsReview {
		t.Error("NeedsReview = false, want true (heuristique amount_date, confiance plus faible)")
	}
}

func TestDetectInternalTransfers_IBANInText_PreferredOverAmbiguousAmount(t *testing.T) {
	entity := uuid.New()
	accA, accB, accC := uuid.New(), uuid.New(), uuid.New()
	ibans := []AccountIBAN{
		{AccountID: accB, IBAN: "FR7612345678901234567890123"},
	}
	// legA mentionne explicitement l'IBAN de accB dans sa description — doit
	// être appariée à accB même s'il existe un candidat de même montant sur
	// accC (heuristique IBAN prioritaire, cf. ordre documenté).
	legA := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-100.00", Description: "VIR VERS FR76 1234 5678 9012 3456 7890 123"}
	legB := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(1), Amount: "100.00", Description: "VIR RECU"}
	legC := TransferCandidate{ID: uuid.New(), AccountID: accC, EntityID: entity, Date: day(1), Amount: "100.00", Description: "SANS RAPPORT"}

	pairs := DetectInternalTransfers([]TransferCandidate{legA, legB, legC}, ibans, testLogger())
	if len(pairs) != 1 {
		t.Fatalf("len(pairs) = %d, want 1", len(pairs))
	}
	if pairs[0].Heuristic != "iban" {
		t.Errorf("heuristic = %q, want iban", pairs[0].Heuristic)
	}
	if pairs[0].NeedsReview {
		t.Error("NeedsReview = true, want false (heuristique IBAN, confiance haute)")
	}
	gotIDs := map[uuid.UUID]bool{pairs[0].LegA: true, pairs[0].LegB: true}
	if !gotIDs[legA.ID] || !gotIDs[legB.ID] {
		t.Errorf("pair = %+v, want {%v,%v} (appariée à B via IBAN, jamais C)", pairs[0], legA.ID, legB.ID)
	}
	if gotIDs[legC.ID] {
		t.Error("legC ne doit JAMAIS être appariée (pas d'IBAN, et déjà consommée par le choix IBAN)")
	}
}

func TestDetectInternalTransfers_NeverSameAccount(t *testing.T) {
	entity := uuid.New()
	acc := uuid.New()
	tx1 := TransferCandidate{ID: uuid.New(), AccountID: acc, EntityID: entity, Date: day(1), Amount: "-50.00", Description: "VIR"}
	tx2 := TransferCandidate{ID: uuid.New(), AccountID: acc, EntityID: entity, Date: day(1), Amount: "50.00", Description: "VIR"}

	pairs := DetectInternalTransfers([]TransferCandidate{tx1, tx2}, nil, testLogger())
	if len(pairs) != 0 {
		t.Errorf("len(pairs) = %d, want 0 (jamais deux transactions du même compte appariées)", len(pairs))
	}
}

func TestDetectInternalTransfers_FauxAmi_SameAmountSameSign_NeverPaired(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	// Deux dépenses INDÉPENDANTES du même montant sur deux comptes différents,
	// même jour : un faux ami classique (ex. deux pleins d'essence à 60€) —
	// ne doit JAMAIS être détecté comme un virement interne (signes identiques).
	tx1 := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-60.00", Description: "STATION TOTAL"}
	tx2 := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(1), Amount: "-60.00", Description: "STATION ESSO"}

	pairs := DetectInternalTransfers([]TransferCandidate{tx1, tx2}, nil, testLogger())
	if len(pairs) != 0 {
		t.Errorf("len(pairs) = %d, want 0 (même signe = faux ami, jamais un virement)", len(pairs))
	}
}

// TestDetectInternalTransfers_CoincidenceWithoutKeyword_NeverPaired (G3,
// revue adversariale) : l'exemple exact de la revue — un débit restaurant de
// 100€ et un crédit Vinted de 100€ trois jours après, sur deux comptes
// différents, SANS aucun mot-clé de virement : ne doit jamais être apparié
// par l'heuristique montant/date.
func TestDetectInternalTransfers_CoincidenceWithoutKeyword_NeverPaired(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	resto := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-100.00", Counterparty: "RESTAURANT LE BON REPAS"}
	vinted := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(4), Amount: "100.00", Counterparty: "VINTED"}

	pairs := DetectInternalTransfers([]TransferCandidate{resto, vinted}, nil, testLogger())
	if len(pairs) != 0 {
		t.Errorf("len(pairs) = %d, want 0 (coïncidence sans indice textuel)", len(pairs))
	}
}

// TestDetectInternalTransfers_RealTransferWithKeyword_Paired (G3) : même
// scénario mais avec un libellé "VIR" explicite — appariée, ET needs_review.
func TestDetectInternalTransfers_RealTransferWithKeyword_Paired(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	out := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-100.00", Description: "VIR VERS LIVRET A"}
	in := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(2), Amount: "100.00", Description: "VIREMENT RECU"}

	pairs := DetectInternalTransfers([]TransferCandidate{out, in}, nil, testLogger())
	if len(pairs) != 1 {
		t.Fatalf("len(pairs) = %d, want 1 (libellé VIR explicite)", len(pairs))
	}
	if !pairs[0].NeedsReview {
		t.Error("NeedsReview = false, want true (heuristique amount_date)")
	}
}

// TestDetectInternalTransfers_KeywordOnEitherLeg_Sufficient (G3) : le
// mot-clé n'est requis que sur AU MOINS une des deux jambes, pas les deux.
func TestDetectInternalTransfers_KeywordOnEitherLeg_Sufficient(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	// Seule la jambe B porte le mot-clé.
	legA := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-250.00", Description: "SANS INDICE"}
	legB := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(1), Amount: "250.00", Description: "TRANSFERT INTERNE"}

	pairs := DetectInternalTransfers([]TransferCandidate{legA, legB}, nil, testLogger())
	if len(pairs) != 1 {
		t.Fatalf("len(pairs) = %d, want 1 (mot-clé sur une seule jambe suffit)", len(pairs))
	}
}

// TestDetectInternalTransfers_InterEntity_IBAN_NeverPaired (G2) : un IBAN
// trouvé dans le texte mais rattaché à un compte d'une AUTRE entité — jamais
// apparié (ex. la société -> perso, rémunération, pas un mouvement interne).
func TestDetectInternalTransfers_InterEntity_IBAN_NeverPaired(t *testing.T) {
	entitySASU, entityPerso := uuid.New(), uuid.New()
	accSASU, accPerso := uuid.New(), uuid.New()
	ibans := []AccountIBAN{{AccountID: accPerso, IBAN: "FR7600000000000000000000009"}}

	legSASU := TransferCandidate{
		ID: uuid.New(), AccountID: accSASU, EntityID: entitySASU, Date: day(1), Amount: "-2500.00",
		Description: "VIR REMUNERATION FR76 0000 0000 0000 0000 0000 009",
	}
	legPerso := TransferCandidate{ID: uuid.New(), AccountID: accPerso, EntityID: entityPerso, Date: day(1), Amount: "2500.00"}

	pairs := DetectInternalTransfers([]TransferCandidate{legSASU, legPerso}, ibans, testLogger())
	if len(pairs) != 0 {
		t.Errorf("len(pairs) = %d, want 0 (IBAN inter-entités, jamais un mouvement interne)", len(pairs))
	}
}

// TestDetectInternalTransfers_InterEntity_AmountDate_NeverPaired (G2,
// heuristique b).
func TestDetectInternalTransfers_InterEntity_AmountDate_NeverPaired(t *testing.T) {
	entityA, entityB := uuid.New(), uuid.New()
	accA, accB := uuid.New(), uuid.New()
	legA := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entityA, Date: day(1), Amount: "-300.00", Description: "VIR DIVIDENDE"}
	legB := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entityB, Date: day(1), Amount: "300.00", Description: "VIR RECU"}

	pairs := DetectInternalTransfers([]TransferCandidate{legA, legB}, nil, testLogger())
	if len(pairs) != 0 {
		t.Errorf("len(pairs) = %d, want 0 (entités différentes)", len(pairs))
	}
}

// TestDetectInternalTransfers_ZeroAmount_NeverPaired (M4) : les
// pré-autorisations carte (montant 0,00) ne doivent jamais être appariées,
// même "opposées" au sens signé (0 == -0).
func TestDetectInternalTransfers_ZeroAmount_NeverPaired(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	tx1 := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "0.00", Description: "VIR PRE-AUTORISATION"}
	tx2 := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(1), Amount: "0.00", Description: "VIR PRE-AUTORISATION"}

	pairs := DetectInternalTransfers([]TransferCandidate{tx1, tx2}, nil, testLogger())
	if len(pairs) != 0 {
		t.Errorf("len(pairs) = %d, want 0 (montant 0,00 exclu)", len(pairs))
	}
}

func TestDetectInternalTransfers_DateWindow_Within3Days_Paired(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	tx1 := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-200.00", Description: "VIR"}
	tx2 := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(4), Amount: "200.00"} // exactement 3 jours

	pairs := DetectInternalTransfers([]TransferCandidate{tx1, tx2}, nil, testLogger())
	if len(pairs) != 1 {
		t.Fatalf("len(pairs) = %d, want 1 (3 jours = borne incluse)", len(pairs))
	}
}

func TestDetectInternalTransfers_DateWindow_Beyond3Days_NotPaired(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	tx1 := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-200.00", Description: "VIR"}
	tx2 := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(5), Amount: "200.00"} // 4 jours

	pairs := DetectInternalTransfers([]TransferCandidate{tx1, tx2}, nil, testLogger())
	if len(pairs) != 0 {
		t.Errorf("len(pairs) = %d, want 0 (au-delà de la fenêtre de 3 jours)", len(pairs))
	}
}

func TestDetectInternalTransfers_Ambiguous_ClosestDateWins(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	source := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(5), Amount: "-300.00", Description: "VIR"}
	// Deux candidats possibles sur accB, même montant opposé : l'un à J-1,
	// l'autre à J-3 — le plus proche (J-1) doit être retenu.
	far := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(2), Amount: "300.00"}
	near := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(4), Amount: "300.00"}

	pairs := DetectInternalTransfers([]TransferCandidate{source, far, near}, nil, testLogger())
	if len(pairs) != 1 {
		t.Fatalf("len(pairs) = %d, want 1", len(pairs))
	}
	gotIDs := map[uuid.UUID]bool{pairs[0].LegA: true, pairs[0].LegB: true}
	if !gotIDs[near.ID] {
		t.Errorf("pair = %+v, want la date la plus proche (%v)", pairs[0], near.ID)
	}
	if gotIDs[far.ID] {
		t.Error("le candidat le plus éloigné ne doit pas être choisi")
	}
}

func TestDetectInternalTransfers_NeverReuseAlreadyPairedLeg(t *testing.T) {
	entity := uuid.New()
	accA, accB, accC := uuid.New(), uuid.New(), uuid.New()
	// tx1(-100, accA) apparié à tx2(+100, accB) le même jour ; tx3(+100, accC)
	// existe aussi mais tx2 doit déjà être "consommée" par le premier
	// appariement — tx3 doit rester SEULE (jamais un troisième candidat
	// rattaché à une jambe déjà utilisée).
	tx1 := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-100.00", Description: "VIR"}
	tx2 := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(1), Amount: "100.00"}
	tx3 := TransferCandidate{ID: uuid.New(), AccountID: accC, EntityID: entity, Date: day(1), Amount: "100.00"}

	pairs := DetectInternalTransfers([]TransferCandidate{tx1, tx2, tx3}, nil, testLogger())
	if len(pairs) != 1 {
		t.Fatalf("len(pairs) = %d, want 1 (un seul appariement possible, tx3 reste seule)", len(pairs))
	}
	for _, p := range pairs {
		if p.LegA == tx3.ID || p.LegB == tx3.ID {
			t.Error("tx3 ne doit jamais être appariée (aucune contrepartie disponible restante)")
		}
	}
}

func TestDetectInternalTransfers_NoCandidates_NoPairs(t *testing.T) {
	if pairs := DetectInternalTransfers(nil, nil, testLogger()); len(pairs) != 0 {
		t.Errorf("len(pairs) = %d, want 0", len(pairs))
	}
}

func TestDetectInternalTransfers_NilLogger_DoesNotPanic(t *testing.T) {
	entity := uuid.New()
	accA, accB := uuid.New(), uuid.New()
	tx1 := TransferCandidate{ID: uuid.New(), AccountID: accA, EntityID: entity, Date: day(1), Amount: "-10.00", Description: "VIR"}
	tx2 := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(1), Amount: "10.00"}
	tx3 := TransferCandidate{ID: uuid.New(), AccountID: accB, EntityID: entity, Date: day(1), Amount: "10.00"} // ambigu -> log INFO

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panique avec logger nil: %v", r)
		}
	}()
	DetectInternalTransfers([]TransferCandidate{tx1, tx2, tx3}, nil, nil)
}

func TestNormalizeIBAN(t *testing.T) {
	got := normalizeIBAN("fr76 1234 5678 9012 3456 7890 123")
	want := "FR7612345678901234567890123"
	if got != want {
		t.Errorf("normalizeIBAN = %q, want %q", got, want)
	}
}

func TestHasTransferKeyword(t *testing.T) {
	cases := []struct {
		counterparty, description string
		want                      bool
	}{
		{"", "VIR VERS LIVRET", true},
		{"", "virement recu", true}, // insensible à la casse
		{"", "TRANSFERT INTERNE", true},
		{"", "REGULARISATION SOLDE", true},
		{"RESTAURANT LE BON REPAS", "", false},
		{"VINTED", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got := hasTransferKeyword(TransferCandidate{Counterparty: c.counterparty, Description: c.description})
		if got != c.want {
			t.Errorf("hasTransferKeyword(%q, %q) = %v, want %v", c.counterparty, c.description, got, c.want)
		}
	}
}
