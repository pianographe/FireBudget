// Package networth calcule le patrimoine net de fire (jalon V3) : par entité
// et consolidé, à partir des derniers soldes de comptes connus, des
// dernières valorisations d'actifs, et du capital restant dû de chaque passif
// (calculé par échéancier, cf. internal/services/fire/loan.go — JAMAIS lu
// depuis liability_snapshots, qui n'est qu'un historique/recalage manuel
// distinct, cf. son commentaire).
package networth

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/fire"
)

// Repository est le sous-ensemble de repository.Store dont Service a besoin —
// interface étroite, satisfaite structurellement par *repository.Store
// (pattern partagé avec internal/services/{fx,rules,sync}).
type Repository interface {
	ListEntities(ctx context.Context) ([]models.Entity, error)
	LatestBalanceSnapshotsAsOf(ctx context.Context, asOf time.Time) ([]repository.AccountBalance, error)
	LatestAssetValuationsAsOf(ctx context.Context, asOf time.Time) ([]repository.AssetBalance, error)
	ListLiabilities(ctx context.Context) ([]models.Liability, error)
	FxRatesAsOf(ctx context.Context, asOf time.Time) (map[string]string, error)
}

// AccountDetail/AssetDetail/LiabilityDetail sont les postes détaillés d'une
// EntityBreakdown — consommés par GET /api/v1/net-worth/current (spec V3 :
// "détail par poste : comptes, actifs, passifs, non-converti").
type AccountDetail struct {
	AccountID   uuid.UUID `json:"account_id"`
	Name        string    `json:"name"`
	Currency    string    `json:"currency"`
	Balance     string    `json:"balance"`     // dans sa devise d'origine
	BalanceEUR  string    `json:"balance_eur"` // "" si non converti (cf. Unconverted)
	Unconverted bool      `json:"unconverted"`
	// LastBalanceDate (F3, correctif review V3) : date ("YYYY-MM-DD") du
	// solde retenu — le dashboard affiche un badge "désynchronisé" si elle
	// date de plus de 7 jours, jamais un solde présenté comme à jour sans
	// preuve de fraîcheur.
	LastBalanceDate string `json:"last_balance_date"`
	// Kind (correctif 2026-08-06, drill-down patrimoine) : checking|savings|
	// loan|card|investment|other — le front groupe les comptes en grandes
	// masses (Liquidités/Épargne/Autres actifs) à partir de ce champ.
	Kind string `json:"kind"`
}

type AssetDetail struct {
	AssetID  uuid.UUID `json:"asset_id"`
	Name     string    `json:"name"`
	Currency string    `json:"currency"`
	IsLiquid bool      `json:"is_liquid"`
	Value    string    `json:"value"`
	ValueEUR string    `json:"value_eur"`
	// Kind (correctif 2026-08-06, drill-down patrimoine) : real_estate|
	// life_insurance|pea|crypto|other — le front groupe les actifs en
	// grandes masses (Épargne/Placements/Immobilier/Autres actifs).
	Kind string `json:"kind"`
}

type LiabilityDetail struct {
	LiabilityID uuid.UUID `json:"liability_id"`
	Name        string    `json:"name"`
	Remaining   string    `json:"remaining_principal"` // toujours EUR (liabilities.principal_initial n'a pas de devise dédiée, cf. schéma — implicitement EUR)
}

// EntityBreakdown est le patrimoine net d'un périmètre (une entité, ou
// consolidé) à une date donnée.
type EntityBreakdown struct {
	AssetsTotal      string            `json:"assets_total"`
	LiabilitiesTotal string            `json:"liabilities_total"`
	Net              string            `json:"net"`
	Accounts         []AccountDetail   `json:"accounts"`
	Assets           []AssetDetail     `json:"assets"`
	Liabilities      []LiabilityDetail `json:"liabilities"`
	// UnconvertedCount (spec V3 : "mention explicite dont N compte(s) non
	// converti(s)") — jamais une conversion fantaisiste pour une devise sans
	// taux BCE connu (ex. VND, cf. internal/services/fx).
	UnconvertedCount int `json:"unconverted_count"`
}

// Result est le patrimoine complet calculé par Compute : par entité (clé =
// entity_id) et consolidé.
type Result struct {
	Date         time.Time                     `json:"date"`
	ByEntity     map[uuid.UUID]EntityBreakdown `json:"by_entity"`
	Consolidated EntityBreakdown               `json:"consolidated"`
}

// Service calcule le patrimoine net — fonction de lecture PURE côté logique
// (aucune écriture) : internal/services/networth.Runner l'enveloppe pour
// persister le résultat en net_worth_snapshots (job planifié).
type Service struct {
	Repo   Repository
	Logger *slog.Logger
}

func (svc *Service) logger() *slog.Logger {
	if svc.Logger != nil {
		return svc.Logger
	}
	return slog.Default()
}

// Compute calcule le patrimoine net à la date "at" (typiquement "aujourd'hui"
// — spec V3 ne prévoit aucun recalcul rétroactif) :
//   - actifs = derniers balance_snapshots des comptes ACTIFS (convertis en
//     EUR via le taux FxRatesAsOf le plus récent <= at — une devise SANS taux
//     connu, ex. VND, cf. internal/services/fx, est EXCLUE du total mais
//     comptée dans UnconvertedCount, jamais convertie à un taux inventé) +
//     dernière valorisation de chaque actif (même règle de conversion) ;
//   - passifs = capital restant dû de chaque passif, calculé par échéancier
//     (fire.RemainingPrincipalAt) — JAMAIS lu depuis liability_snapshots ;
//   - net = actifs − passifs, par entité ET consolidé (clé nil du map interne
//     matérialisée dans Result.Consolidated, jamais une clé uuid.Nil ambiguë).
func (svc *Service) Compute(ctx context.Context, at time.Time) (*Result, error) {
	entities, err := svc.Repo.ListEntities(ctx)
	if err != nil {
		return nil, fmt.Errorf("networth: liste entités: %w", err)
	}
	balances, err := svc.Repo.LatestBalanceSnapshotsAsOf(ctx, at)
	if err != nil {
		return nil, fmt.Errorf("networth: derniers soldes comptes: %w", err)
	}
	assetBalances, err := svc.Repo.LatestAssetValuationsAsOf(ctx, at)
	if err != nil {
		return nil, fmt.Errorf("networth: dernières valorisations actifs: %w", err)
	}
	liabilities, err := svc.Repo.ListLiabilities(ctx)
	if err != nil {
		return nil, fmt.Errorf("networth: liste passifs: %w", err)
	}
	fxRates, err := svc.Repo.FxRatesAsOf(ctx, at)
	if err != nil {
		return nil, fmt.Errorf("networth: taux de change: %w", err)
	}

	breakdowns := make(map[uuid.UUID]*EntityBreakdown, len(entities))
	for _, e := range entities {
		breakdowns[e.ID] = &EntityBreakdown{}
	}
	consolidated := &EntityBreakdown{}

	toEUR := func(amount, currency string) (string, bool) {
		if currency == "EUR" {
			return amount, true
		}
		rate, ok := fxRates[currency]
		if !ok {
			return "", false
		}
		amountF, err1 := strconv.ParseFloat(amount, 64)
		rateF, err2 := strconv.ParseFloat(rate, 64)
		if err1 != nil || err2 != nil {
			return "", false
		}
		return strconv.FormatFloat(amountF*rateF, 'f', 2, 64), true
	}

	addAssetsTotal := func(b *EntityBreakdown, eur string) {
		b.AssetsTotal = addDecimal(b.AssetsTotal, eur)
	}

	for _, bal := range balances {
		eur, converted := toEUR(bal.Balance, bal.Currency)
		detail := AccountDetail{
			AccountID: bal.AccountID, Name: bal.Name, Currency: bal.Currency, Balance: bal.Balance,
			LastBalanceDate: bal.SnapshotDate.Format("2006-01-02"),
			Kind:            bal.Kind,
		}
		if converted {
			detail.BalanceEUR = eur
		} else {
			detail.Unconverted = true
		}

		b, known := breakdowns[bal.EntityID]
		if !known {
			svc.logger().Warn("networth: compte rattaché à une entité inconnue, ignoré", "account_id", bal.AccountID, "entity_id", bal.EntityID)
			continue
		}
		b.Accounts = append(b.Accounts, detail)
		consolidated.Accounts = append(consolidated.Accounts, detail)
		if converted {
			addAssetsTotal(b, eur)
			addAssetsTotal(consolidated, eur)
		} else {
			b.UnconvertedCount++
			consolidated.UnconvertedCount++
		}
	}

	for _, a := range assetBalances {
		eur, converted := toEUR(a.Value, a.Currency)
		detail := AssetDetail{AssetID: a.AssetID, Name: a.Name, Currency: a.Currency, IsLiquid: a.IsLiquid, Value: a.Value, Kind: a.Kind}
		if converted {
			detail.ValueEUR = eur
		}

		b, known := breakdowns[a.EntityID]
		if !known {
			svc.logger().Warn("networth: actif rattaché à une entité inconnue, ignoré", "asset_id", a.AssetID, "entity_id", a.EntityID)
			continue
		}
		b.Assets = append(b.Assets, detail)
		consolidated.Assets = append(consolidated.Assets, detail)
		if converted {
			addAssetsTotal(b, eur)
			addAssetsTotal(consolidated, eur)
		} else {
			b.UnconvertedCount++
			consolidated.UnconvertedCount++
		}
	}

	for _, l := range liabilities {
		remaining, err := fire.RemainingPrincipalAt(l.PrincipalInitial, l.AnnualRate, l.MonthlyPayment, l.StartDate, at)
		if err != nil {
			svc.logger().Error("networth: échéancier passif illisible, ignoré du calcul", "liability_id", l.ID, "err", err)
			continue
		}
		detail := LiabilityDetail{LiabilityID: l.ID, Name: l.Name, Remaining: remaining}

		b, known := breakdowns[l.EntityID]
		if !known {
			svc.logger().Warn("networth: passif rattaché à une entité inconnue, ignoré", "liability_id", l.ID, "entity_id", l.EntityID)
			continue
		}
		b.Liabilities = append(b.Liabilities, detail)
		consolidated.Liabilities = append(consolidated.Liabilities, detail)
		b.LiabilitiesTotal = addDecimal(b.LiabilitiesTotal, remaining)
		consolidated.LiabilitiesTotal = addDecimal(consolidated.LiabilitiesTotal, remaining)
	}

	result := &Result{Date: at, ByEntity: make(map[uuid.UUID]EntityBreakdown, len(breakdowns))}
	for id, b := range breakdowns {
		finalizeBreakdown(b)
		result.ByEntity[id] = *b
	}
	finalizeBreakdown(consolidated)
	result.Consolidated = *consolidated
	return result, nil
}

// finalizeBreakdown pose les valeurs par défaut ("0.00") des totaux jamais
// alimentés (aucun compte/actif/passif) et calcule Net = Assets - Liabilities.
func finalizeBreakdown(b *EntityBreakdown) {
	if b.AssetsTotal == "" {
		b.AssetsTotal = "0.00"
	}
	if b.LiabilitiesTotal == "" {
		b.LiabilitiesTotal = "0.00"
	}
	assets, _ := strconv.ParseFloat(b.AssetsTotal, 64)
	liabilities, _ := strconv.ParseFloat(b.LiabilitiesTotal, 64)
	b.Net = strconv.FormatFloat(assets-liabilities, 'f', 2, 64)
	// Accounts/Assets/Liabilities restent au zéro-value Go (nil) tant
	// qu'aucun poste n'a été ajouté — un nil slice sérialise en JSON en
	// "null", pas "[]" (correctif 2026-08-06, drill-down patrimoine : une
	// SASU sans aucun actif/passif renvoyait assets:null/liabilities:null,
	// et lib/netWorthMasses.ts, qui fait `for (const a of breakdown.assets)`,
	// plantait avec "is not iterable" — jamais null en JSON, même convention
	// que les endpoints de liste, cf. transactions.go).
	if b.Accounts == nil {
		b.Accounts = []AccountDetail{}
	}
	if b.Assets == nil {
		b.Assets = []AssetDetail{}
	}
	if b.Liabilities == nil {
		b.Liabilities = []LiabilityDetail{}
	}
}

// LiquidTotal additionne les soldes de comptes convertis EUR (tous les
// comptes bancaires sont considérés liquides par construction, cf. schéma —
// aucun flag is_liquid sur accounts) et les actifs marqués IsLiquid=true —
// spec V3 (progression FIRE) : "actifs liquides consolidés perso (comptes +
// assets is_liquid)". Une devise non convertie (BalanceEUR/ValueEUR vide) est
// EXCLUE, jamais comptée à 0€ ni à sa valeur en devise d'origine.
func LiquidTotal(b EntityBreakdown) float64 {
	var total float64
	for _, acc := range b.Accounts {
		if acc.BalanceEUR == "" {
			continue
		}
		if v, err := strconv.ParseFloat(acc.BalanceEUR, 64); err == nil {
			total += v
		}
	}
	for _, a := range b.Assets {
		if !a.IsLiquid || a.ValueEUR == "" {
			continue
		}
		if v, err := strconv.ParseFloat(a.ValueEUR, 64); err == nil {
			total += v
		}
	}
	return total
}

// addDecimal additionne deux décimaux représentés en string (jamais de perte
// de précision au-delà de ce que float64 offre déjà pour des montants de cet
// ordre de grandeur — cohérent avec le reste du calcul, qui convertit déjà
// les devises via float64, cf. toEUR ci-dessus : la précision "au centime
// bancaire garanti" de loan.go n'est pas requise ici, ce total est un
// agrégat/reporting, pas un document contractuel).
func addDecimal(a, b string) string {
	if a == "" {
		a = "0"
	}
	af, _ := strconv.ParseFloat(a, 64)
	bf, _ := strconv.ParseFloat(b, 64)
	return strconv.FormatFloat(af+bf, 'f', 2, 64)
}
