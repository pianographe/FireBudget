package sync

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// --- Bug prod 2026-08-03 (BoursoBank, carte à débit différé) ---

func TestMapTransactions_PendingWithoutBookingDate_NullBookingDate(t *testing.T) {
	accID := uuid.New()
	txs := []enablebanking.Transaction{
		{
			EntryReference: "e1", BookingDate: "", ValueDate: "2026-08-10",
			TransactionAmount:    enablebanking.AmountType{Amount: "42.00", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "PDNG",
			RemittanceInformation: []string{"CB DIFFEREE"},
		},
	}
	rows, err := mapTransactions(discardLogger(), accID, txs)
	if err != nil {
		t.Fatalf("mapTransactions: %v (ne doit JAMAIS échouer sur un pending sans booking_date)", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if rows[0].BookingDate != nil {
		t.Errorf("BookingDate = %v, want nil", rows[0].BookingDate)
	}
	if rows[0].ValueDate == nil {
		t.Error("ValueDate = nil, want conservée (2026-08-10)")
	}
}

// TestMapTransactions_BookedWithoutBookingDate_UsesValueDateFallback_NotSkipped
// (amendement 2026-08-03, bug prod PayPal : TOUTES ses transactions booked
// arrivent sans booking_date — un skip les perdrait intégralement) : une
// booked sans booking_date MAIS avec value_date doit être insérée, avec
// booking_date = value_date, pas ignorée.
func TestMapTransactions_BookedWithoutBookingDate_UsesValueDateFallback_NotSkipped(t *testing.T) {
	accID := uuid.New()
	txs := []enablebanking.Transaction{
		{
			EntryReference: "paypal-1", BookingDate: "", ValueDate: "2026-08-05",
			TransactionAmount:    enablebanking.AmountType{Amount: "10.00", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "BOOK",
		},
		{
			EntryReference: "e-valide", BookingDate: "2026-08-01",
			TransactionAmount:    enablebanking.AmountType{Amount: "20.00", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "BOOK",
		},
	}
	rows, err := mapTransactions(discardLogger(), accID, txs)
	if err != nil {
		t.Fatalf("mapTransactions: %v (ne doit jamais échouer sur une booked sans booking_date mais avec value_date)", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2 (la transaction PayPal-like N'EST PAS skippée)", len(rows))
	}
	var paypalRow *repository.TransactionRow
	for i := range rows {
		if rows[i].EBEntryReference == "paypal-1" {
			paypalRow = &rows[i]
		}
	}
	if paypalRow == nil {
		t.Fatal("la transaction paypal-1 est absente du résultat")
	}
	if paypalRow.BookingDate == nil {
		t.Fatal("BookingDate = nil, want le repli value_date (2026-08-05)")
	}
	wantDate := time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC)
	if !paypalRow.BookingDate.Equal(wantDate) {
		t.Errorf("BookingDate = %v, want %v (= value_date)", paypalRow.BookingDate, wantDate)
	}
}

// TestMapTransactions_BookedWithoutBookingDateOrValueDate_SkippedNotError :
// SEUL le cas où NI booking_date NI value_date ne sont disponibles reste un
// skip loggé (anormal, isolé) — pas un échec du compte entier.
func TestMapTransactions_BookedWithoutBookingDateOrValueDate_SkippedNotError(t *testing.T) {
	accID := uuid.New()
	txs := []enablebanking.Transaction{
		{
			EntryReference: "e-invalide", BookingDate: "", ValueDate: "", // NI l'une NI l'autre : anormal
			TransactionAmount:    enablebanking.AmountType{Amount: "10.00", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "BOOK",
		},
		{
			EntryReference: "e-valide", BookingDate: "2026-08-01",
			TransactionAmount:    enablebanking.AmountType{Amount: "20.00", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "BOOK",
		},
	}
	rows, err := mapTransactions(discardLogger(), accID, txs)
	if err != nil {
		t.Fatalf("mapTransactions: %v (le compte entier ne doit jamais échouer sur UNE transaction anormale)", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (seule la transaction sans AUCUNE date est skippée)", len(rows))
	}
	if rows[0].EBEntryReference != "e-valide" {
		t.Errorf("EBEntryReference = %q, want e-valide", rows[0].EBEntryReference)
	}
}

func TestMapTransactions_AllBookedWithoutAnyDate_ReturnsEmptyNoError(t *testing.T) {
	accID := uuid.New()
	txs := []enablebanking.Transaction{
		{EntryReference: "e1", BookingDate: "", ValueDate: "", TransactionAmount: enablebanking.AmountType{Amount: "1.00", Currency: "EUR"}, CreditDebitIndicator: "DBIT", Status: "BOOK"},
	}
	rows, err := mapTransactions(discardLogger(), accID, txs)
	if err != nil {
		t.Fatalf("mapTransactions: %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Errorf("len(rows) = %d, want 0", len(rows))
	}
}

// TestMapTransactions_BookedFallbackDate_StableHashAcrossSyncs (amendement
// 2026-08-03) : la même transaction PayPal-like (booked, sans booking_date,
// même value_date) mappée deux fois de suite — comme lors de deux
// synchronisations successives — doit produire EXACTEMENT le même
// dedup_hash, condition nécessaire pour que ON CONFLICT (dedup_hash) la
// reconnaisse comme déjà connue au 2e passage (idempotence).
func TestMapTransactions_BookedFallbackDate_StableHashAcrossSyncs(t *testing.T) {
	accID := uuid.New()
	tx := enablebanking.Transaction{
		EntryReference: "paypal-stable", BookingDate: "", ValueDate: "2026-08-05",
		TransactionAmount:    enablebanking.AmountType{Amount: "15.00", Currency: "EUR"},
		CreditDebitIndicator: "DBIT", Status: "BOOK",
	}

	rows1, err := mapTransactions(discardLogger(), accID, []enablebanking.Transaction{tx})
	if err != nil {
		t.Fatalf("mapTransactions (1er passage): %v", err)
	}
	rows2, err := mapTransactions(discardLogger(), accID, []enablebanking.Transaction{tx})
	if err != nil {
		t.Fatalf("mapTransactions (2e passage): %v", err)
	}
	if len(rows1) != 1 || len(rows2) != 1 {
		t.Fatalf("len(rows1)=%d len(rows2)=%d, want 1/1", len(rows1), len(rows2))
	}
	if rows1[0].DedupHash != rows2[0].DedupHash {
		t.Errorf("dedup_hash instable entre deux syncs : %q vs %q", rows1[0].DedupHash, rows2[0].DedupHash)
	}
}

func TestToDedupInput_FallsBackBookingDateThenValueDateThenEmpty(t *testing.T) {
	withBooking := enablebanking.Transaction{BookingDate: "2026-08-01", ValueDate: "2026-08-02"}
	if got := toDedupInput(withBooking, "-1.00").BookingDate; got != "2026-08-01" {
		t.Errorf("avec booking_date: got %q, want 2026-08-01", got)
	}

	onlyValueDate := enablebanking.Transaction{BookingDate: "", ValueDate: "2026-08-02"}
	if got := toDedupInput(onlyValueDate, "-1.00").BookingDate; got != "2026-08-02" {
		t.Errorf("sans booking_date, avec value_date: got %q, want 2026-08-02 (repli)", got)
	}

	neither := enablebanking.Transaction{BookingDate: "", ValueDate: ""}
	if got := toDedupInput(neither, "-1.00").BookingDate; got != "" {
		t.Errorf("sans aucune date: got %q, want chaîne vide (dernier repli)", got)
	}
}

func TestMapTransactions_PendingSameDayNoDate_StillDeduped(t *testing.T) {
	// Deux pending strictement identiques, toutes deux sans booking_date : le
	// repli sur value_date (ou chaîne vide) doit rester déterministe pour le
	// suffixage des doublons du même lot (cf. dedup.go).
	accID := uuid.New()
	mk := func(ref string) enablebanking.Transaction {
		return enablebanking.Transaction{
			EntryReference: ref, BookingDate: "", ValueDate: "",
			TransactionAmount:    enablebanking.AmountType{Amount: "2.50", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "PDNG",
			RemittanceInformation: []string{"BOULANGERIE"},
		}
	}
	txs := []enablebanking.Transaction{mk("a"), mk("b")}
	rows, err := mapTransactions(discardLogger(), accID, txs)
	if err != nil {
		t.Fatalf("mapTransactions: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(rows))
	}
	if rows[0].DedupHash == rows[1].DedupHash {
		t.Error("les deux pending identiques partagent le même dedup_hash, want des hash distincts (suffixage)")
	}
}

// --- Bug prod 2026-08-03 (BoursoBank, currency="XXX") ---

func TestIsRealCurrency(t *testing.T) {
	cases := map[string]bool{
		"EUR": true,
		"USD": true,
		"XXX": false,
		"":    false,
		"   ": false,
	}
	for in, want := range cases {
		if got := isRealCurrency(in); got != want {
			t.Errorf("isRealCurrency(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestDeduceAccountCurrency_PrefersBalanceOverTransaction(t *testing.T) {
	balances := []enablebanking.Balance{{BalanceAmount: enablebanking.AmountType{Currency: "EUR"}}}
	txs := []enablebanking.Transaction{{TransactionAmount: enablebanking.AmountType{Currency: "USD"}}}
	if got := deduceAccountCurrency(balances, txs); got != "EUR" {
		t.Errorf("deduceAccountCurrency = %q, want EUR (priorité au solde)", got)
	}
}

func TestDeduceAccountCurrency_FallsBackToTransactionWhenBalanceIsXXX(t *testing.T) {
	balances := []enablebanking.Balance{{BalanceAmount: enablebanking.AmountType{Currency: "XXX"}}}
	txs := []enablebanking.Transaction{{TransactionAmount: enablebanking.AmountType{Currency: "EUR"}}}
	if got := deduceAccountCurrency(balances, txs); got != "EUR" {
		t.Errorf("deduceAccountCurrency = %q, want EUR (repli transaction, solde=XXX)", got)
	}
}

func TestDeduceAccountCurrency_NoRealCurrencyAnywhere_ReturnsEmpty(t *testing.T) {
	balances := []enablebanking.Balance{{BalanceAmount: enablebanking.AmountType{Currency: "XXX"}}}
	txs := []enablebanking.Transaction{{TransactionAmount: enablebanking.AmountType{Currency: ""}}}
	if got := deduceAccountCurrency(balances, txs); got != "" {
		t.Errorf("deduceAccountCurrency = %q, want chaîne vide (rien d'exploitable)", got)
	}
}

func TestDeduceAccountCurrency_EmptyBalances_UsesTransaction(t *testing.T) {
	txs := []enablebanking.Transaction{{TransactionAmount: enablebanking.AmountType{Currency: "GBP"}}}
	if got := deduceAccountCurrency(nil, txs); got != "GBP" {
		t.Errorf("deduceAccountCurrency = %q, want GBP", got)
	}
}
