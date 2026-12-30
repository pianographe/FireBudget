package fire

import (
	"errors"
	"testing"
	"time"
)

func mustDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		t.Fatalf("date invalide %q: %v", s, err)
	}
	return d
}

// TestSchedule_HandVerified — taux 12%/an = 1%/mois EXACTEMENT (choisi pour
// que les 3 premiers mois se vérifient de tête) : capital 10 000,00€,
// mensualité 300,00€, taux mensuel 1%.
//
//	mois 1 : intérêt = 10000,00 × 0,01 = 100,00 ; principal = 300,00 − 100,00 = 200,00 ; restant = 9800,00
//	mois 2 : intérêt =  9800,00 × 0,01 =  98,00 ; principal = 300,00 −  98,00 = 202,00 ; restant = 9598,00
//	mois 3 : intérêt =  9598,00 × 0,01 =  95,98 ; principal = 300,00 −  95,98 = 204,02 ; restant = 9393,98
//
// (restant_n = restant_(n-1) × 1,01 − 300 : 10000×1,01−300=9800 ✓,
// 9800×1,01−300=9598 ✓, 9598×1,01−300=9393,98 ✓.)
func TestSchedule_HandVerified(t *testing.T) {
	start := mustDate(t, "2026-01-01")
	rows, err := Schedule("10000.00", "0.12", "300.00", start)
	if err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	if len(rows) < 3 {
		t.Fatalf("échéancier trop court (%d lignes)", len(rows))
	}

	want := []ScheduleRow{
		{Month: 1, InterestPaid: "100.00", PrincipalPaid: "200.00", RemainingPrincipal: "9800.00"},
		{Month: 2, InterestPaid: "98.00", PrincipalPaid: "202.00", RemainingPrincipal: "9598.00"},
		{Month: 3, InterestPaid: "95.98", PrincipalPaid: "204.02", RemainingPrincipal: "9393.98"},
	}
	for i, w := range want {
		got := rows[i]
		if got.InterestPaid != w.InterestPaid || got.PrincipalPaid != w.PrincipalPaid || got.RemainingPrincipal != w.RemainingPrincipal {
			t.Errorf("mois %d = %+v, want interest=%s principal=%s remaining=%s",
				i+1, got, w.InterestPaid, w.PrincipalPaid, w.RemainingPrincipal)
		}
	}

	// La 1ère échéance tombe un mois après le déblocage (spec : "date de
	// début" du prêt, première mensualité un mois plus tard).
	wantFirstDate := mustDate(t, "2026-02-01")
	if !rows[0].Date.Equal(wantFirstDate) {
		t.Errorf("date mois 1 = %v, want %v", rows[0].Date, wantFirstDate)
	}
}

// TestSchedule_LastMonthCapsAtRemaining — capital 1000,00€, taux 12%/an
// (1%/mois), mensualité 1010,00€ : intérêt mois 1 = 1000×0,01 = 10,00 ;
// principal théorique = 1010−10 = 1000,00 = EXACTEMENT le capital restant ->
// un seul mois, restant final 0,00 (jamais négatif).
func TestSchedule_LastMonthCapsAtRemaining(t *testing.T) {
	rows, err := Schedule("1000.00", "0.12", "1010.00", mustDate(t, "2026-01-01"))
	if err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("nombre de mois = %d, want 1 (rows=%+v)", len(rows), rows)
	}
	if rows[0].InterestPaid != "10.00" || rows[0].PrincipalPaid != "1000.00" || rows[0].RemainingPrincipal != "0.00" {
		t.Errorf("mois 1 = %+v, want interest=10.00 principal=1000.00 remaining=0.00", rows[0])
	}
}

// TestSchedule_PaymentTooLow — mensualité (50,00€) inférieure à l'intérêt du
// premier mois (10000×0,01=100,00€) : le capital ne diminuerait jamais,
// ErrPaymentTooLow attendue plutôt qu'une boucle qui ne convergerait pas.
func TestSchedule_PaymentTooLow(t *testing.T) {
	_, err := Schedule("10000.00", "0.12", "50.00", mustDate(t, "2026-01-01"))
	if !errors.Is(err, ErrPaymentTooLow) {
		t.Fatalf("err = %v, want ErrPaymentTooLow", err)
	}
}

// TestSchedule_PaymentExactlyAtInterest_TooLow — cas limite : mensualité
// égale (pas seulement inférieure) à l'intérêt du premier mois — le capital
// ne diminuerait toujours JAMAIS (principal remboursé = 0 indéfiniment),
// donc ErrPaymentTooLow également (comparaison stricte <=, pas <, dans Schedule).
func TestSchedule_PaymentExactlyAtInterest_TooLow(t *testing.T) {
	_, err := Schedule("10000.00", "0.12", "100.00", mustDate(t, "2026-01-01"))
	if !errors.Is(err, ErrPaymentTooLow) {
		t.Fatalf("err = %v, want ErrPaymentTooLow", err)
	}
}

func TestRemainingPrincipalAt_BeforeStart_FullPrincipal(t *testing.T) {
	got, err := RemainingPrincipalAt("10000.00", "0.12", "300.00", mustDate(t, "2026-01-01"), mustDate(t, "2025-12-01"))
	if err != nil {
		t.Fatalf("RemainingPrincipalAt: %v", err)
	}
	if got != "10000.00" {
		t.Errorf("got = %s, want 10000.00 (avant le début du prêt)", got)
	}
}

func TestRemainingPrincipalAt_SameMonthAsStart_FullPrincipal(t *testing.T) {
	got, err := RemainingPrincipalAt("10000.00", "0.12", "300.00", mustDate(t, "2026-01-01"), mustDate(t, "2026-01-15"))
	if err != nil {
		t.Fatalf("RemainingPrincipalAt: %v", err)
	}
	if got != "10000.00" {
		t.Errorf("got = %s, want 10000.00 (aucune échéance encore passée)", got)
	}
}

// TestRemainingPrincipalAt_ThreeMonthsElapsed vérifie la cohérence avec
// TestSchedule_HandVerified : les échéances tombent le 1er février, mars et
// avril (début 1er janvier + 1/2/3 mois) — au 1er avril, 3 échéances sont
// déjà passées -> restant = 9393,98€ (mois 3 de l'échéancier).
func TestRemainingPrincipalAt_ThreeMonthsElapsed(t *testing.T) {
	got, err := RemainingPrincipalAt("10000.00", "0.12", "300.00", mustDate(t, "2026-01-01"), mustDate(t, "2026-04-01"))
	if err != nil {
		t.Fatalf("RemainingPrincipalAt: %v", err)
	}
	if got != "9393.98" {
		t.Errorf("got = %s, want 9393.98", got)
	}
}

func TestRemainingPrincipalAt_AfterPayoff_Zero(t *testing.T) {
	got, err := RemainingPrincipalAt("1000.00", "0.12", "1010.00", mustDate(t, "2026-01-01"), mustDate(t, "2027-01-01"))
	if err != nil {
		t.Fatalf("RemainingPrincipalAt: %v", err)
	}
	if got != "0.00" {
		t.Errorf("got = %s, want 0.00 (prêt déjà soldé)", got)
	}
}

// TestSchedule_DateClamped_EndOfMonth_F1 — correctif review V3 (F1) : un
// départ au 31 janvier 2026 (2026 n'est pas bissextile, février a 28 jours) +
// 1 mois doit tomber le 28 février, JAMAIS le 3 mars (ce que produirait
// startDate.AddDate(0, 1, 0) brut : Go ajoute 1 au champ "mois" puis
// normalise le jour 31 dans un février à 28 jours en débordant de 3 jours
// sur mars — vérifié indépendamment : 31/01 + 1 mois "naïf" = 03/03).
func TestSchedule_DateClamped_EndOfMonth_F1(t *testing.T) {
	rows, err := Schedule("1000.00", "0.12", "1010.00", mustDate(t, "2026-01-31"))
	if err != nil {
		t.Fatalf("Schedule: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	want := mustDate(t, "2026-02-28")
	if !rows[0].Date.Equal(want) {
		t.Errorf("Date mois 1 = %v, want %v (dernier jour de février, pas le 3 mars)", rows[0].Date, want)
	}
}

// TestSchedule_DateClamped_NoOverflowWhenDayFits_F1 — cas de contrôle : si le
// jour de départ tient dans le mois cible (31 janvier + 2 mois = mars, qui a
// aussi 31 jours), AUCUN plafonnement ne doit se produire.
func TestSchedule_DateClamped_NoOverflowWhenDayFits_F1(t *testing.T) {
	got := addMonthsClamped(mustDate(t, "2026-01-31"), 2)
	want := mustDate(t, "2026-03-31")
	if !got.Equal(want) {
		t.Errorf("addMonthsClamped(31/01, 2) = %v, want %v (mars a 31 jours, pas de plafonnement)", got, want)
	}
}
