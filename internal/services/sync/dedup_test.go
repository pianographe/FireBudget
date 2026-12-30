package sync

import "testing"

func TestNormalizeDescription_UppercaseTrimCollapse(t *testing.T) {
	got := normalizeDescription("  carrefour   market   paris  ")
	want := "CARREFOUR MARKET PARIS"
	if got != want {
		t.Errorf("normalizeDescription = %q, want %q", got, want)
	}
}

func TestNormalizeDescription_StripsLongDigitRuns(t *testing.T) {
	// Numéro de carte masqué à 12 chiffres : doit disparaître (>4 chiffres).
	got := normalizeDescription("CB 123456789012 CARREFOUR")
	want := "CB CARREFOUR"
	if got != want {
		t.Errorf("normalizeDescription = %q, want %q (numéro de carte supprimé)", got, want)
	}
}

func TestNormalizeDescription_KeepsShortDigitRuns(t *testing.T) {
	// 4 chiffres ou moins : conservés (ex. une référence courte à 4 chiffres).
	// 75001 (5 chiffres, code postal) illustrerait au contraire une suppression
	// — cf. TestNormalizeDescription_StripsLongDigitRuns.
	got := normalizeDescription("CARREFOUR REF1234 PARIS")
	want := "CARREFOUR REF1234 PARIS"
	if got != want {
		t.Errorf("normalizeDescription = %q, want %q (4 chiffres conservés)", got, want)
	}
}

func TestNormalizeDescription_VariableCardNumberNormalizesIdentically(t *testing.T) {
	// Deux libellés avec des numéros de carte/références différents (mais tout
	// le reste identique) doivent se normaliser à l'identique — c'est ce qui
	// permet au dédup de reconnaître le "même" prélèvement récurrent malgré
	// une référence variable.
	a := normalizeDescription("PRLV SEPA REF00000000001 EDF")
	b := normalizeDescription("PRLV SEPA REF00000000002 EDF")
	if a != b {
		t.Errorf("normalisations différentes malgré références variables: %q vs %q", a, b)
	}
}

func TestAssignDedupHashes_Idempotent_SameBatchTwice(t *testing.T) {
	items := []dedupInput{
		{EntryReference: "ref-1", BookingDate: "2026-08-01", Amount: "-12.50", Currency: "EUR", Description: "CARREFOUR PARIS"},
		{EntryReference: "ref-2", BookingDate: "2026-08-02", Amount: "1500.00", Currency: "EUR", Description: "SALAIRE AOUT"},
	}
	h1 := assignDedupHashes("acc-1", items)
	h2 := assignDedupHashes("acc-1", items)

	if len(h1) != 2 || len(h2) != 2 {
		t.Fatalf("len(h1)=%d len(h2)=%d, want 2/2", len(h1), len(h2))
	}
	for i := range h1 {
		if h1[i] != h2[i] {
			t.Errorf("hash[%d] non déterministe : %q (run 1) != %q (run 2)", i, h1[i], h2[i])
		}
	}
	if h1[0] == h1[1] {
		t.Error("deux transactions différentes produisent le même hash")
	}
}

func TestAssignDedupHashes_TwoIdenticalSameDay_DistinctStableSuffixes(t *testing.T) {
	// Même compte, même date, même montant, même devise, même libellé : deux
	// achats identiques le même jour (ex. deux cafés à la même boulangerie).
	items := []dedupInput{
		{EntryReference: "", BookingDate: "2026-08-01", Amount: "-2.50", Currency: "EUR", Description: "BOULANGERIE MARTIN"},
		{EntryReference: "", BookingDate: "2026-08-01", Amount: "-2.50", Currency: "EUR", Description: "BOULANGERIE MARTIN"},
	}
	hashes := assignDedupHashes("acc-1", items)
	if len(hashes) != 2 {
		t.Fatalf("len(hashes) = %d, want 2", len(hashes))
	}
	if hashes[0] == hashes[1] {
		t.Fatal("les deux occurrences identiques ont le même hash : elles seraient dédupliquées à tort (ON CONFLICT DO NOTHING sur la 2e)")
	}
	if hashes[1] != hashes[0]+"#2" {
		t.Errorf("hashes[1] = %q, want %q (suffixe déterministe #2)", hashes[1], hashes[0]+"#2")
	}

	// Rejouer le même lot doit produire EXACTEMENT les mêmes deux hash, dans le
	// même ordre — sinon la 2e occurrence ne serait plus reconnue comme déjà
	// insérée lors d'une resynchronisation.
	hashes2 := assignDedupHashes("acc-1", items)
	if hashes[0] != hashes2[0] || hashes[1] != hashes2[1] {
		t.Errorf("suffixage non stable entre deux appels: %v vs %v", hashes, hashes2)
	}
}

func TestAssignDedupHashes_ThreeIdenticalSameDay_SequentialSuffixes(t *testing.T) {
	items := make([]dedupInput, 3)
	for i := range items {
		items[i] = dedupInput{BookingDate: "2026-08-01", Amount: "-5.00", Currency: "EUR", Description: "PARKING"}
	}
	hashes := assignDedupHashes("acc-1", items)
	seen := map[string]bool{}
	for _, h := range hashes {
		if seen[h] {
			t.Fatalf("hash dupliqué dans le lot: %q (hashes=%v)", h, hashes)
		}
		seen[h] = true
	}
	if hashes[1] != hashes[0]+"#2" {
		t.Errorf("hashes[1] = %q, want %s#2", hashes[1], hashes[0])
	}
	if hashes[2] != hashes[0]+"#3" {
		t.Errorf("hashes[2] = %q, want %s#3", hashes[2], hashes[0])
	}
}

func TestAssignDedupHashes_SortsByEntryReferenceStably(t *testing.T) {
	// Deux occurrences identiques, mais reçues dans le lot API dans un ordre
	// différent de leur entry_reference : le tri doit réordonner par
	// entry_reference avant d'attribuer les suffixes, de façon déterministe
	// quel que soit l'ordre d'arrivée du lot.
	itemsA := []dedupInput{
		{EntryReference: "ref-b", BookingDate: "2026-08-01", Amount: "-2.50", Currency: "EUR", Description: "BOULANGERIE"},
		{EntryReference: "ref-a", BookingDate: "2026-08-01", Amount: "-2.50", Currency: "EUR", Description: "BOULANGERIE"},
	}
	itemsB := []dedupInput{
		{EntryReference: "ref-a", BookingDate: "2026-08-01", Amount: "-2.50", Currency: "EUR", Description: "BOULANGERIE"},
		{EntryReference: "ref-b", BookingDate: "2026-08-01", Amount: "-2.50", Currency: "EUR", Description: "BOULANGERIE"},
	}

	hashesA := assignDedupHashes("acc-1", itemsA) // [ref-b, ref-a] en entrée
	hashesB := assignDedupHashes("acc-1", itemsB) // [ref-a, ref-b] en entrée

	// Dans les deux cas, l'élément dont EntryReference == "ref-a" doit recevoir
	// le hash de base (1er après tri), et "ref-b" le hash suffixé "#2".
	hashRefAFromA := hashesA[1] // itemsA[1] = ref-a
	hashRefBFromA := hashesA[0] // itemsA[0] = ref-b
	hashRefAFromB := hashesB[0] // itemsB[0] = ref-a
	hashRefBFromB := hashesB[1] // itemsB[1] = ref-b

	if hashRefAFromA != hashRefAFromB {
		t.Errorf("ref-a: hash dépend de l'ordre d'arrivée du lot: %q vs %q", hashRefAFromA, hashRefAFromB)
	}
	if hashRefBFromA != hashRefBFromB {
		t.Errorf("ref-b: hash dépend de l'ordre d'arrivée du lot: %q vs %q", hashRefBFromA, hashRefBFromB)
	}
	if hashRefBFromA != hashRefAFromA+"#2" {
		t.Errorf("ref-b (2e après tri par entry_reference) devrait être suffixé #2: got %q, base %q", hashRefBFromA, hashRefAFromA)
	}
}

func TestComputeBaseDedupHash_DifferentAccountsNeverCollide(t *testing.T) {
	h1 := computeBaseDedupHash("acc-1", "2026-08-01", "-2.50", "EUR", "BOULANGERIE")
	h2 := computeBaseDedupHash("acc-2", "2026-08-01", "-2.50", "EUR", "BOULANGERIE")
	if h1 == h2 {
		t.Error("deux comptes différents produisent le même dedup_hash")
	}
}
