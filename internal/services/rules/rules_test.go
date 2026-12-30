package rules

import (
	"testing"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

func mustAmount(s string) *string { return &s }

func TestApply_Priority_LowestWins(t *testing.T) {
	catA, catB := uuid.New(), uuid.New()
	ruleLow := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: catA, CounterpartyPattern: "NETFLIX", IsActive: true}
	ruleHigh := models.CategoryRule{ID: uuid.New(), Priority: 10, CategoryID: catB, CounterpartyPattern: "NETFLIX", IsActive: true}

	tx := Transaction{Counterparty: "NETFLIX.COM", Amount: "-15.99"}

	// Ordre d'entrée inversé (priorité haute d'abord) : Apply doit re-trier
	// et faire gagner la priorité la plus basse (1) quel que soit l'ordre
	// d'entrée — invariant documenté dans rules.go.
	gotCat, gotRule, matched := Apply(tx, []models.CategoryRule{ruleHigh, ruleLow})
	if !matched {
		t.Fatal("matched = false, want true")
	}
	if *gotCat != catA {
		t.Errorf("categoryID = %v, want %v (priorité la plus basse)", *gotCat, catA)
	}
	if *gotRule != ruleLow.ID {
		t.Errorf("ruleID = %v, want %v", *gotRule, ruleLow.ID)
	}
}

func TestApply_NoMatch(t *testing.T) {
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: uuid.New(), CounterpartyPattern: "NETFLIX", IsActive: true}
	tx := Transaction{Counterparty: "SPOTIFY", Amount: "-9.99"}

	_, _, matched := Apply(tx, []models.CategoryRule{rule})
	if matched {
		t.Error("matched = true, want false (contrepartie différente)")
	}
}

func TestApply_InactiveRuleNeverMatches(t *testing.T) {
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: uuid.New(), CounterpartyPattern: "NETFLIX", IsActive: false}
	tx := Transaction{Counterparty: "NETFLIX.COM", Amount: "-15.99"}

	_, _, matched := Apply(tx, []models.CategoryRule{rule})
	if matched {
		t.Error("matched = true, want false (règle inactive)")
	}
}

func TestApply_ANDAcrossCriteria(t *testing.T) {
	accountID := uuid.New()
	otherAccountID := uuid.New()
	entityID := uuid.New()
	catID := uuid.New()

	rule := models.CategoryRule{
		ID: uuid.New(), Priority: 1, CategoryID: catID,
		CounterpartyPattern: "EDF", DescriptionPattern: "ELECTRICITE",
		AmountMin: mustAmount("50.00"), AmountMax: mustAmount("200.00"),
		AccountID: &accountID, EntityID: &entityID, IsActive: true,
	}

	base := Transaction{
		AccountID: accountID, EntityID: entityID,
		Counterparty: "EDF SA", Description: "PRELEVEMENT ELECTRICITE AOUT", Amount: "-89.50",
	}

	if _, _, matched := Apply(base, []models.CategoryRule{rule}); !matched {
		t.Fatal("cas de base : matched = false, want true (tous les critères remplis)")
	}

	cases := []struct {
		name string
		mod  func(Transaction) Transaction
	}{
		{"contrepartie ne matche pas", func(tx Transaction) Transaction { tx.Counterparty = "ORANGE SA"; return tx }},
		{"description ne matche pas", func(tx Transaction) Transaction { tx.Description = "ABONNEMENT MOBILE"; return tx }},
		{"montant sous le minimum", func(tx Transaction) Transaction { tx.Amount = "-10.00"; return tx }},
		{"montant au-dessus du maximum", func(tx Transaction) Transaction { tx.Amount = "-250.00"; return tx }},
		{"mauvais compte", func(tx Transaction) Transaction { tx.AccountID = otherAccountID; return tx }},
		{"mauvaise entité", func(tx Transaction) Transaction { tx.EntityID = uuid.New(); return tx }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tx := c.mod(base)
			if _, _, matched := Apply(tx, []models.CategoryRule{rule}); matched {
				t.Errorf("matched = true, want false (%s)", c.name)
			}
		})
	}
}

func TestApply_AmountBounds_AbsoluteValue(t *testing.T) {
	catID := uuid.New()
	// Règle "montant absolu entre 10 et 20" (choix documenté V2, cf. rules.go) :
	// doit matcher un débit (-15.99) ET un crédit (+15.99) du même montant.
	rule := models.CategoryRule{
		ID: uuid.New(), Priority: 1, CategoryID: catID,
		AmountMin: mustAmount("10.00"), AmountMax: mustAmount("20.00"), IsActive: true,
	}

	debit := Transaction{Amount: "-15.99"}
	credit := Transaction{Amount: "15.99"}

	if _, _, matched := Apply(debit, []models.CategoryRule{rule}); !matched {
		t.Error("débit dans les bornes absolues : matched = false, want true")
	}
	if _, _, matched := Apply(credit, []models.CategoryRule{rule}); !matched {
		t.Error("crédit dans les bornes absolues : matched = false, want true")
	}

	outOfBoundsDebit := Transaction{Amount: "-25.00"}
	if _, _, matched := Apply(outOfBoundsDebit, []models.CategoryRule{rule}); matched {
		t.Error("débit hors bornes absolues : matched = true, want false")
	}
}

func TestApply_AmountBounds_ExactEdges(t *testing.T) {
	catID := uuid.New()
	rule := models.CategoryRule{
		ID: uuid.New(), Priority: 1, CategoryID: catID,
		AmountMin: mustAmount("10.00"), AmountMax: mustAmount("20.00"), IsActive: true,
	}
	for _, amount := range []string{"-10.00", "-20.00", "10.00", "20.00"} {
		tx := Transaction{Amount: amount}
		if _, _, matched := Apply(tx, []models.CategoryRule{rule}); !matched {
			t.Errorf("montant=%s (borne incluse) : matched = false, want true", amount)
		}
	}
	for _, amount := range []string{"-9.99", "-20.01", "9.99", "20.01"} {
		tx := Transaction{Amount: amount}
		if _, _, matched := Apply(tx, []models.CategoryRule{rule}); matched {
			t.Errorf("montant=%s (juste hors borne) : matched = true, want false", amount)
		}
	}
}

func TestApply_AmountMinOnly_NoMax(t *testing.T) {
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: uuid.New(), AmountMin: mustAmount("100.00"), IsActive: true}
	big := Transaction{Amount: "-999.00"}
	small := Transaction{Amount: "-5.00"}
	if _, _, matched := Apply(big, []models.CategoryRule{rule}); !matched {
		t.Error("montant élevé, amount_min seul : matched = false, want true")
	}
	if _, _, matched := Apply(small, []models.CategoryRule{rule}); matched {
		t.Error("montant faible, amount_min seul : matched = true, want false")
	}
}

func TestApply_EmptyCriteria_MatchesEverything(t *testing.T) {
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: uuid.New(), IsActive: true}
	tx := Transaction{Counterparty: "N'IMPORTE QUOI", Amount: "-1.00"}
	if _, _, matched := Apply(tx, []models.CategoryRule{rule}); !matched {
		t.Error("règle sans aucun critère : matched = false, want true (comportement documenté)")
	}
}

func TestApply_SamePriority_StableOrder(t *testing.T) {
	catA, catB := uuid.New(), uuid.New()
	ruleA := models.CategoryRule{ID: uuid.New(), Priority: 5, CategoryID: catA, IsActive: true}
	ruleB := models.CategoryRule{ID: uuid.New(), Priority: 5, CategoryID: catB, IsActive: true}
	tx := Transaction{Amount: "-1.00"}

	gotCat, _, matched := Apply(tx, []models.CategoryRule{ruleA, ruleB})
	if !matched || *gotCat != catA {
		t.Errorf("à priorité égale, categoryID = %v, want %v (premier de la liste, tri stable)", gotCat, catA)
	}
}

func TestContainsFold_CaseAndAccentInsensitive(t *testing.T) {
	cases := []struct {
		haystack, needle string
		want             bool
	}{
		{"Café de Paris", "cafe", true},
		{"ÉLECTRICITÉ EDF", "electricite", true},
		{"boulangerie", "BOULANGERIE", true},
		{"Orange SA", "EDF", false},
		{"", "EDF", false},
		{"EDF SA", "", true}, // pattern vide -> match trivial (cf. matches(), jamais appelé ainsi en pratique)
	}
	for _, c := range cases {
		if got := containsFold(c.haystack, c.needle); got != c.want {
			t.Errorf("containsFold(%q, %q) = %v, want %v", c.haystack, c.needle, got, c.want)
		}
	}
}

func TestParseAmountCents(t *testing.T) {
	cases := []struct {
		in     string
		want   int64
		wantOK bool
	}{
		{"-15.99", -1599, true},
		{"15.99", 1599, true},
		{"+15.99", 1599, true},
		{"100", 10000, true},
		{"100.5", 10050, true},
		{"0.00", 0, true},
		{"-0.01", -1, true},
		{"", 0, false},
		{"abc", 0, false},
		{"12.345", 0, false}, // plus de 2 décimales
		{"-", 0, false},
	}
	for _, c := range cases {
		got, ok := parseAmountCents(c.in)
		if ok != c.wantOK || (ok && got != c.want) {
			t.Errorf("parseAmountCents(%q) = (%d, %v), want (%d, %v)", c.in, got, ok, c.want, c.wantOK)
		}
	}
}

func TestApply_UnreadableAmount_FailsClosedOnBoundedRule(t *testing.T) {
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: uuid.New(), AmountMin: mustAmount("1.00"), IsActive: true}
	tx := Transaction{Amount: "n'importe quoi"}
	if _, _, matched := Apply(tx, []models.CategoryRule{rule}); matched {
		t.Error("montant illisible sur une règle à bornes : matched = true, want false (fail-closed)")
	}
}

func TestMatches_ExportedWrapper_UsedByPreview(t *testing.T) {
	rule := models.CategoryRule{ID: uuid.New(), Priority: 1, CategoryID: uuid.New(), CounterpartyPattern: "NETFLIX", IsActive: true}
	tx := Transaction{Counterparty: "NETFLIX.COM", Amount: "-15.99"}
	if !Matches(tx, rule) {
		t.Error("Matches(...) = false, want true")
	}
}
