package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // image distroless sans base de fuseaux : Europe/Paris embarqué

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/fire"
	"github.com/pianographe/firebudget/internal/services/networth"
)

// Bornes de sortie : l'assistant reçoit des résumés, jamais un export complet.
const (
	maxResultBytes        = 128 * 1024
	defaultTxLimit        = 25
	maxTxLimit            = 100
	maxTextFilter         = 100
	maxPeriodDays         = 3660 // ~10 ans
	toolCallTimeout       = 20 * time.Second
	personalEntitySlug    = "perso"
	defaultSavingsMonths  = 12
	maxSavingsMonths      = 60
	defaultHistoryMonths  = 12
	maxHistoryMonths      = 120
	projectionMilestoneYr = 5
)

var parisLoc = mustLoadParis()

func mustLoadParis() *time.Location {
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		return time.UTC
	}
	return loc
}

// nowFunc est surchargeable par les tests (dates déterministes).
var nowFunc = func() time.Time { return time.Now().In(parisLoc) }

type toolEnv struct {
	pool  *pgxpool.Pool
	store *repository.Store
	now   time.Time
}

type toolDef struct {
	Name        string
	Title       string
	Description string
	Properties  map[string]any
	run         func(ctx context.Context, env *toolEnv, a args) (any, error)
}

// userError signale une erreur d'argument : son message est renvoyé tel quel à
// l'assistant (les erreurs internes, elles, sont résumées pour ne rien divulguer).
type userError struct{ msg string }

func (e userError) Error() string { return e.msg }

func badArg(format string, v ...any) error { return userError{fmt.Sprintf(format, v...)} }

func (s *Server) toolList() []map[string]any {
	out := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		props := t.Properties
		if props == nil {
			props = map[string]any{}
		}
		out = append(out, map[string]any{
			"name":        t.Name,
			"title":       t.Title,
			"description": t.Description,
			"inputSchema": map[string]any{
				"type":                 "object",
				"properties":           props,
				"additionalProperties": false,
			},
			"annotations": map[string]any{
				"title":           t.Title,
				"readOnlyHint":    true,
				"destructiveHint": false,
				"idempotentHint":  true,
				"openWorldHint":   false,
			},
		})
	}
	return out
}

func (s *Server) callTool(ctx context.Context, t toolDef, raw json.RawMessage) map[string]any {
	a, err := parseArgs(raw, t.Properties)
	if err != nil {
		return toolError(err.Error())
	}
	if s.backend == nil {
		return toolError("base FireBudget non configurée (FIRE_MCP_DSN absent)")
	}
	ctx, cancel := context.WithTimeout(ctx, toolCallTimeout)
	defer cancel()
	pool, err := s.backend.Pool(ctx)
	if err != nil {
		s.logger.Error("mcp: connexion base", "err", err)
		if errors.Is(err, ErrWritableRole) {
			return toolError(err.Error())
		}
		return toolError("base FireBudget indisponible : " + err.Error())
	}
	env := &toolEnv{pool: pool, store: repository.New(pool), now: nowFunc()}
	result, err := t.run(ctx, env, a)
	if err != nil {
		var ue userError
		if errors.As(err, &ue) {
			return toolError(ue.msg)
		}
		s.logger.Error("mcp: outil en échec", "tool", t.Name, "err", err)
		return toolError("erreur interne pendant " + t.Name + " (détail dans les journaux du serveur MCP)")
	}
	buf, err := json.Marshal(result)
	if err != nil {
		return toolError("sérialisation du résultat impossible")
	}
	if len(buf) > maxResultBytes {
		return toolError(fmt.Sprintf("résultat trop volumineux (%d octets > %d) : restreindre la période ou les filtres", len(buf), maxResultBytes))
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(buf)}},
		"isError": false,
	}
}

func toolError(msg string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": msg}},
		"isError": true,
	}
}

// --- Arguments -----------------------------------------------------------------

type args map[string]any

// parseArgs décode les arguments (nombres en json.Number) et refuse toute clé non
// déclarée : une faute de frappe dans un filtre ne doit jamais élargir silencieusement
// le résultat.
func parseArgs(raw json.RawMessage, props map[string]any) (args, error) {
	a := args{}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&a); err != nil {
			return nil, badArg("arguments invalides : objet JSON attendu")
		}
	}
	for k := range a {
		if _, ok := props[k]; !ok {
			return nil, badArg("argument inconnu : %q", k)
		}
	}
	return a, nil
}

func (a args) str(key string) (string, error) {
	v, ok := a[key]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", badArg("%s : texte attendu", key)
	}
	s = strings.TrimSpace(s)
	if len(s) > maxTextFilter {
		return "", badArg("%s : %d caractères maximum", key, maxTextFilter)
	}
	return s, nil
}

func (a args) enum(key, def string, allowed ...string) (string, error) {
	s, err := a.str(key)
	if err != nil {
		return "", err
	}
	if s == "" {
		return def, nil
	}
	s = strings.ToLower(s)
	for _, v := range allowed {
		if s == v {
			return s, nil
		}
	}
	return "", badArg("%s : valeurs admises %s", key, strings.Join(allowed, ", "))
}

func (a args) num(key string) (*float64, error) {
	v, ok := a[key]
	if !ok || v == nil {
		return nil, nil
	}
	var f float64
	switch x := v.(type) {
	case json.Number:
		p, err := x.Float64()
		if err != nil {
			return nil, badArg("%s : nombre attendu", key)
		}
		f = p
	case string:
		p, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(x), ",", "."), 64)
		if err != nil {
			return nil, badArg("%s : nombre attendu", key)
		}
		f = p
	default:
		return nil, badArg("%s : nombre attendu", key)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, badArg("%s : nombre fini attendu", key)
	}
	return &f, nil
}

func (a args) integer(key string, def, min, max int) (int, error) {
	f, err := a.num(key)
	if err != nil {
		return 0, err
	}
	if f == nil {
		return def, nil
	}
	if *f != math.Trunc(*f) || *f < float64(min) || *f > float64(max) {
		return 0, badArg("%s : entier entre %d et %d attendu", key, min, max)
	}
	return int(*f), nil
}

func (a args) boolean(key string, def bool) (bool, error) {
	v, ok := a[key]
	if !ok || v == nil {
		return def, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, badArg("%s : booléen attendu", key)
	}
	return b, nil
}

var monthRe = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

func (a args) date(key string) (*time.Time, error) {
	s, err := a.str(key)
	if err != nil || s == "" {
		return nil, err
	}
	d, err := time.ParseInLocation("2006-01-02", s, parisLoc)
	if err != nil {
		return nil, badArg("%s : date AAAA-MM-JJ attendue", key)
	}
	return &d, nil
}

// period résout {mois} ou {date_debut, date_fin} ; défaut = mois en cours jusqu'à
// aujourd'hui. Bornes incluses.
type period struct {
	From, To time.Time
	Label    string
}

func (a args) period(now time.Time) (period, error) {
	month, err := a.str("mois")
	if err != nil {
		return period{}, err
	}
	from, err := a.date("date_debut")
	if err != nil {
		return period{}, err
	}
	to, err := a.date("date_fin")
	if err != nil {
		return period{}, err
	}
	if month != "" {
		if from != nil || to != nil {
			return period{}, badArg("mois et date_debut/date_fin sont exclusifs")
		}
		if !monthRe.MatchString(month) {
			return period{}, badArg("mois : format AAAA-MM attendu")
		}
		start, _ := time.ParseInLocation("2006-01", month, parisLoc)
		return period{From: start, To: start.AddDate(0, 1, -1), Label: month}, nil
	}
	today := dateOnly(now)
	p := period{From: startOfMonth(today), To: today}
	if from != nil {
		p.From = *from
	}
	if to != nil {
		p.To = *to
	}
	if p.To.Before(p.From) {
		return period{}, badArg("date_fin antérieure à date_debut")
	}
	if p.To.Sub(p.From) > maxPeriodDays*24*time.Hour {
		return period{}, badArg("période limitée à 10 ans")
	}
	p.Label = p.From.Format("2006-01-02") + " → " + p.To.Format("2006-01-02")
	return p, nil
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, parisLoc)
}

func startOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, parisLoc)
}

func money(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return round2(f)
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
func round1(f float64) float64 { return math.Round(f*10) / 10 }

func pct(r *float64) *float64 {
	if r == nil {
		return nil
	}
	v := round1(*r * 100)
	return &v
}

// --- Schémas d'arguments partagés ----------------------------------------------

func propString(desc string, enum ...string) map[string]any {
	m := map[string]any{"type": "string", "description": desc}
	if len(enum) > 0 {
		m["enum"] = enum
	}
	return m
}

func propInt(desc string, min, max int) map[string]any {
	return map[string]any{"type": "integer", "description": desc, "minimum": min, "maximum": max}
}

func propNumber(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}

func propBool(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

var periodProps = map[string]any{
	"mois":       propString("Mois civil AAAA-MM (ex. 2026-10). Exclusif de date_debut/date_fin. Défaut : mois en cours."),
	"date_debut": propString("Date de début incluse AAAA-MM-JJ."),
	"date_fin":   propString("Date de fin incluse AAAA-MM-JJ (défaut : aujourd'hui)."),
}

func merge(ms ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// --- Catalogue -----------------------------------------------------------------

func catalog() []toolDef {
	return []toolDef{
		{
			Name:        "categories",
			Title:       "Catégories",
			Description: "Liste les catégories de dépenses/revenus (slug, nom, type). À appeler d'abord pour trouver le slug à passer aux autres outils (ex. « courses »).",
			Properties:  map[string]any{},
			run:         toolCategories,
		},
		{
			Name:        "comptes",
			Title:       "Comptes bancaires",
			Description: "Comptes bancaires avec banque, entité (perso/sasu), type, dernier solde connu et sa date. IBAN masqué.",
			Properties: map[string]any{
				"entite":           propString("perso, sasu ou tous (défaut).", "perso", "sasu", "tous"),
				"inclure_inactifs": propBool("Inclure les comptes inactifs (détachés, compte-miroir carte). Défaut : non."),
			},
			run: toolComptes,
		},
		{
			Name:  "transactions",
			Title: "Recherche de transactions",
			Description: "Transactions filtrées (période, entité, compte, catégorie, texte, montant, sens), triées de la plus récente à la plus ancienne, paginées (" +
				strconv.Itoa(maxTxLimit) + " max par page). Renvoie aussi le nombre total et la somme EUR de TOUTES les lignes filtrées. Montants signés : négatif = sortie.",
			Properties: merge(periodProps, map[string]any{
				"entite":           propString("perso, sasu ou tous (défaut).", "perso", "sasu", "tous"),
				"compte":           propString("Nom (partiel) ou identifiant du compte."),
				"categorie":        propString("Slug de catégorie (cf. outil categories), ou « non-categorisees »."),
				"recherche":        propString("Texte cherché dans la contrepartie et le libellé (insensible à la casse)."),
				"montant_min":      propNumber("Montant absolu minimal en euros."),
				"montant_max":      propNumber("Montant absolu maximal en euros."),
				"sens":             propString("debit (sorties) ou credit (entrées).", "debit", "credit"),
				"a_revoir":         propBool("true : seulement les transactions en attente de revue."),
				"inclure_inactifs": propBool("Inclure les comptes inactifs. Défaut : non."),
				"limite":           propInt("Lignes par page (défaut 25).", 1, maxTxLimit),
				"page":             propInt("Numéro de page (défaut 1).", 1, 10000),
			}),
			run: toolTransactions,
		},
		{
			Name:  "depenses_par_categorie",
			Title: "Dépenses par catégorie",
			Description: "Agrégat par catégorie sur une période (défaut : mois en cours, entité perso) : montant signé et nombre de transactions, " +
				"plus les totaux dépenses, remboursements, revenus, impôts. Répond à « combien en courses ce mois-ci ». Seules les transactions EUR sont sommées.",
			Properties: merge(periodProps, map[string]any{
				"entite":    propString("perso (défaut), sasu ou tous (consolidé : la rémunération SASU→perso est neutralisée).", "perso", "sasu", "tous"),
				"categorie": propString("Slug de catégorie pour ne garder qu'une ligne (ex. courses)."),
			}),
			run: toolDepensesParCategorie,
		},
		{
			Name:  "patrimoine",
			Title: "Patrimoine net",
			Description: "Patrimoine net calculé maintenant : actifs (soldes bancaires + biens valorisés), passifs (capital restant dû des crédits), net et liquidités, " +
				"par entité et consolidé. detail=true ajoute les postes un par un.",
			Properties: map[string]any{
				"entite": propString("perso, sasu, consolide ou tous (défaut : les trois).", "perso", "sasu", "consolide", "tous"),
				"detail": propBool("Ajouter le détail par compte, actif et crédit. Défaut : non."),
			},
			run: toolPatrimoine,
		},
		{
			Name:        "historique_patrimoine",
			Title:       "Historique du patrimoine",
			Description: "Évolution du patrimoine net (un point par mois, dernier instantané du mois) sur N mois, avec la variation sur la période.",
			Properties: map[string]any{
				"entite": propString("consolide (défaut), perso ou sasu.", "consolide", "perso", "sasu"),
				"mois":   propInt("Nombre de mois d'historique (défaut 12).", 1, maxHistoryMonths),
			},
			run: toolHistoriquePatrimoine,
		},
		{
			Name:  "taux_epargne",
			Title: "Taux d'épargne",
			Description: "Taux d'épargne mensuel de l'entité perso = (revenus − dépenses nettes − impôts) / revenus, hors virements internes, " +
				"avec moyenne glissante 12 mois et épargne nette en euros. Le mois en cours est partiel.",
			Properties: map[string]any{
				"mois": propInt("Nombre de mois (défaut 12).", 1, maxSavingsMonths),
			},
			run: toolTauxEpargne,
		},
		{
			Name:  "projection_fire",
			Title: "Projection FIRE",
			Description: "Projection vers l'indépendance financière selon un scénario (défaut : scénario par défaut) : nombre FIRE, capital liquide actuel, " +
				"progression, épargne mensuelle retenue, date d'atteinte estimée et jalons tous les 5 ans.",
			Properties: map[string]any{
				"scenario": propString("Nom du scénario (défaut : celui marqué par défaut)."),
			},
			run: toolProjectionFire,
		},
	}
}

// --- Outils --------------------------------------------------------------------

func toolCategories(ctx context.Context, env *toolEnv, _ args) (any, error) {
	cats, err := env.store.ListCategories(ctx)
	if err != nil {
		return nil, err
	}
	slugByID := make(map[uuid.UUID]string, len(cats))
	for _, c := range cats {
		slugByID[c.ID] = c.Slug
	}
	type cat struct {
		Slug   string `json:"slug"`
		Nom    string `json:"nom"`
		Type   string `json:"type"`
		Parent string `json:"parent,omitempty"`
	}
	out := make([]cat, 0, len(cats))
	for _, c := range cats {
		item := cat{Slug: c.Slug, Nom: c.Name, Type: c.Kind}
		if c.ParentID != nil {
			item.Parent = slugByID[*c.ParentID]
		}
		out = append(out, item)
	}
	return map[string]any{
		"categories": out,
		"types":      "expense=dépense, income=revenu, reimbursement=remboursement (réduit les dépenses), tax=impôt/taxe, internal/transfer=mouvement interne (exclu des calculs)",
	}, nil
}

func toolComptes(ctx context.Context, env *toolEnv, a args) (any, error) {
	entite, err := a.enum("entite", "tous", "perso", "sasu", "tous")
	if err != nil {
		return nil, err
	}
	inactifs, err := a.boolean("inclure_inactifs", false)
	if err != nil {
		return nil, err
	}
	if entite == "tous" {
		entite = ""
	}
	rows, err := env.pool.Query(ctx, `
		SELECT a.id, a.name, COALESCE(c.aspsp_name, 'Manuel'), e.slug, a.kind, a.currency, a.is_active,
		       COALESCE(a.iban, ''), bs.balance::text, bs.snapshot_date
		  FROM accounts a
		  JOIN entities e ON e.id = a.entity_id
		  LEFT JOIN eb_connections c ON c.id = a.connection_id
		  LEFT JOIN LATERAL (
		       SELECT balance, snapshot_date FROM balance_snapshots
		        WHERE account_id = a.id ORDER BY snapshot_date DESC LIMIT 1) bs ON TRUE
		 WHERE ($1 OR a.is_active) AND ($2 = '' OR e.slug = $2)
		 ORDER BY e.slug, a.is_active DESC, a.name
		 LIMIT 200`, inactifs, entite)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type compte struct {
		ID        uuid.UUID `json:"id"`
		Nom       string    `json:"nom"`
		Banque    string    `json:"banque"`
		Entite    string    `json:"entite"`
		Type      string    `json:"type"`
		Devise    string    `json:"devise"`
		Actif     bool      `json:"actif"`
		IBAN      string    `json:"iban,omitempty"`
		Solde     *float64  `json:"solde"`
		DateSolde string    `json:"date_solde,omitempty"`
	}
	out := []compte{}
	for rows.Next() {
		var c compte
		var iban string
		var bal *string
		var balDate *time.Time
		if err := rows.Scan(&c.ID, &c.Nom, &c.Banque, &c.Entite, &c.Type, &c.Devise, &c.Actif, &iban, &bal, &balDate); err != nil {
			return nil, err
		}
		c.IBAN = maskIBAN(iban)
		if bal != nil {
			v := money(*bal)
			c.Solde = &v
		}
		if balDate != nil {
			c.DateSolde = balDate.Format("2006-01-02")
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"comptes": out, "nombre": len(out)}, nil
}

func maskIBAN(iban string) string {
	iban = strings.ReplaceAll(iban, " ", "")
	if len(iban) < 8 {
		return ""
	}
	return iban[:4] + "…" + iban[len(iban)-4:]
}

func toolTransactions(ctx context.Context, env *toolEnv, a args) (any, error) {
	var where []string
	var params []any
	arg := func(v any) string {
		params = append(params, v)
		return "$" + strconv.Itoa(len(params))
	}

	// Période : seulement si l'appelant en donne une (sinon toutes dates confondues).
	if a["mois"] != nil || a["date_debut"] != nil || a["date_fin"] != nil {
		p, err := a.period(env.now)
		if err != nil {
			return nil, err
		}
		where = append(where, "COALESCE(t.booking_date, t.value_date) BETWEEN "+arg(p.From)+" AND "+arg(p.To))
	}
	entite, err := a.enum("entite", "tous", "perso", "sasu", "tous")
	if err != nil {
		return nil, err
	}
	if entite != "tous" {
		where = append(where, "e.slug = "+arg(entite))
	}
	compte, err := a.str("compte")
	if err != nil {
		return nil, err
	}
	if compte != "" {
		if id, perr := uuid.Parse(compte); perr == nil {
			where = append(where, "a.id = "+arg(id))
		} else {
			where = append(where, "a.name ILIKE "+arg("%"+escapeLike(compte)+"%"))
		}
	}
	categorie, err := a.str("categorie")
	if err != nil {
		return nil, err
	}
	switch categorie {
	case "":
	case "non-categorisees", "non-categorisee", "aucune":
		where = append(where, "t.category_id IS NULL")
	default:
		where = append(where, "cat.slug = "+arg(strings.ToLower(categorie)))
	}
	recherche, err := a.str("recherche")
	if err != nil {
		return nil, err
	}
	if recherche != "" {
		p := arg("%" + escapeLike(recherche) + "%")
		where = append(where, "(t.counterparty ILIKE "+p+" OR t.description ILIKE "+p+")")
	}
	minAmt, err := a.num("montant_min")
	if err != nil {
		return nil, err
	}
	if minAmt != nil {
		where = append(where, "ABS(t.amount) >= "+arg(math.Abs(*minAmt)))
	}
	maxAmt, err := a.num("montant_max")
	if err != nil {
		return nil, err
	}
	if maxAmt != nil {
		where = append(where, "ABS(t.amount) <= "+arg(math.Abs(*maxAmt)))
	}
	sens, err := a.enum("sens", "", "debit", "credit")
	if err != nil {
		return nil, err
	}
	switch sens {
	case "debit":
		where = append(where, "t.amount < 0")
	case "credit":
		where = append(where, "t.amount > 0")
	}
	if v, ok := a["a_revoir"]; ok && v != nil {
		b, err := a.boolean("a_revoir", false)
		if err != nil {
			return nil, err
		}
		where = append(where, "t.needs_review = "+arg(b))
	}
	inactifs, err := a.boolean("inclure_inactifs", false)
	if err != nil {
		return nil, err
	}
	if !inactifs {
		where = append(where, "a.is_active")
	}
	limite, err := a.integer("limite", defaultTxLimit, 1, maxTxLimit)
	if err != nil {
		return nil, err
	}
	page, err := a.integer("page", 1, 1, 10000)
	if err != nil {
		return nil, err
	}

	from := `
		  FROM transactions t
		  JOIN accounts a ON a.id = t.account_id
		  JOIN entities e ON e.id = a.entity_id
		  LEFT JOIN eb_connections c ON c.id = a.connection_id
		  LEFT JOIN categories cat ON cat.id = t.category_id`
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	var total int64
	var sumEUR string
	var nonEUR int64
	if err := env.pool.QueryRow(ctx, `SELECT COUNT(*),
		       COALESCE(SUM(t.amount) FILTER (WHERE t.currency = 'EUR'), 0)::text,
		       COUNT(*) FILTER (WHERE t.currency <> 'EUR')`+from+whereSQL, params...).Scan(&total, &sumEUR, &nonEUR); err != nil {
		return nil, err
	}

	limitArg, offsetArg := arg(limite), arg((page-1)*limite)
	rows, err := env.pool.Query(ctx, `
		SELECT t.id, COALESCE(t.booking_date, t.value_date), t.status, t.amount::text, t.currency,
		       COALESCE(t.counterparty, ''), COALESCE(t.description, ''),
		       COALESCE(cat.slug, ''), COALESCE(cat.name, ''),
		       a.name, COALESCE(c.aspsp_name, 'Manuel'), e.slug, t.needs_review, (t.transfer_peer_id IS NOT NULL)`+
		from+whereSQL+`
		 ORDER BY COALESCE(t.booking_date, t.value_date) DESC NULLS LAST, t.created_at DESC
		 LIMIT `+limitArg+` OFFSET `+offsetArg, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type tx struct {
		ID           uuid.UUID `json:"id"`
		Date         string    `json:"date,omitempty"`
		Statut       string    `json:"statut"`
		Montant      float64   `json:"montant"`
		Devise       string    `json:"devise"`
		Contrepartie string    `json:"contrepartie,omitempty"`
		Libelle      string    `json:"libelle,omitempty"`
		Categorie    string    `json:"categorie,omitempty"`
		CategorieNom string    `json:"categorie_nom,omitempty"`
		Compte       string    `json:"compte"`
		Banque       string    `json:"banque"`
		Entite       string    `json:"entite"`
		ARevoir      bool      `json:"a_revoir,omitempty"`
		VirementInt  bool      `json:"virement_interne,omitempty"`
	}
	list := []tx{}
	for rows.Next() {
		var t tx
		var d *time.Time
		var amount string
		if err := rows.Scan(&t.ID, &d, &t.Statut, &amount, &t.Devise, &t.Contrepartie, &t.Libelle,
			&t.Categorie, &t.CategorieNom, &t.Compte, &t.Banque, &t.Entite, &t.ARevoir, &t.VirementInt); err != nil {
			return nil, err
		}
		if d != nil {
			t.Date = d.Format("2006-01-02")
		}
		t.Montant = money(amount)
		if t.Libelle == t.Contrepartie {
			t.Libelle = ""
		}
		list = append(list, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	pages := int((total + int64(limite) - 1) / int64(limite))
	return map[string]any{
		"total":                total,
		"somme_eur":            money(sumEUR),
		"hors_eur_non_sommees": nonEUR,
		"page":                 page,
		"pages":                pages,
		"limite":               limite,
		"transactions":         list,
	}, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func toolDepensesParCategorie(ctx context.Context, env *toolEnv, a args) (any, error) {
	p, err := a.period(env.now)
	if err != nil {
		return nil, err
	}
	entite, err := a.enum("entite", "perso", "perso", "sasu", "tous")
	if err != nil {
		return nil, err
	}
	only, err := a.str("categorie")
	if err != nil {
		return nil, err
	}
	only = strings.ToLower(only)
	scope := entite
	if scope == "tous" {
		scope = ""
	}
	stats, err := env.store.TransactionStats(ctx, &p.From, &p.To, scope)
	if err != nil {
		return nil, err
	}
	cats, err := env.store.ListCategories(ctx)
	if err != nil {
		return nil, err
	}
	kindBySlug := make(map[string]string, len(cats))
	for _, c := range cats {
		kindBySlug[c.Slug] = c.Kind
	}
	if only != "" {
		if _, ok := kindBySlug[only]; !ok {
			return nil, badArg("categorie inconnue : %q (voir l'outil categories)", only)
		}
	}

	type line struct {
		Categorie string  `json:"categorie"`
		Nom       string  `json:"nom"`
		Type      string  `json:"type"`
		Montant   float64 `json:"montant"`
		Nombre    int64   `json:"nombre"`
	}
	lines := []line{}
	var depenses, remboursements, revenus, impots, internes float64
	for _, cs := range stats.ByCategory {
		kind := kindBySlug[cs.CategorySlug]
		amt := money(cs.AmountSum)
		switch kind {
		case "expense":
			depenses += amt
		case "reimbursement":
			remboursements += amt
		case "income":
			revenus += amt
		case "tax":
			impots += amt
		default:
			internes += amt
		}
		if only != "" && cs.CategorySlug != only {
			continue
		}
		lines = append(lines, line{Categorie: cs.CategorySlug, Nom: cs.CategoryName, Type: kind, Montant: amt, Nombre: cs.Count})
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].Montant < lines[j].Montant })
	if only != "" && len(lines) == 0 {
		lines = append(lines, line{Categorie: only, Type: kindBySlug[only]})
	}
	return map[string]any{
		"periode":    map[string]string{"du": p.From.Format("2006-01-02"), "au": p.To.Format("2006-01-02"), "libelle": p.Label},
		"entite":     entite,
		"categories": lines,
		"totaux": map[string]float64{
			"depenses":            round2(depenses),
			"remboursements":      round2(remboursements),
			"depenses_nettes":     round2(depenses + remboursements),
			"revenus":             round2(revenus),
			"impots":              round2(impots),
			"mouvements_internes": round2(internes),
			"solde_hors_internes": round2(revenus + depenses + remboursements + impots),
		},
		"transactions_total":         stats.Total,
		"non_categorisees":           stats.Total - stats.Categorized,
		"a_revoir":                   stats.NeedsReview,
		"hors_eur_exclues":           stats.ExcludedCount,
		"neutralisees_inter_entites": stats.InterEntityExcludedCount,
		"note":                       "Montants signés : une dépense est négative. Filtre sur la date de comptabilisation : une opération en attente sans cette date n'est pas comptée. Les transactions non catégorisées ne figurent dans aucune ligne.",
	}, nil
}

type breakdownOut struct {
	Actifs       float64 `json:"actifs"`
	Passifs      float64 `json:"passifs"`
	Net          float64 `json:"net"`
	Liquidites   float64 `json:"liquidites"`
	NonConvertis int     `json:"comptes_non_convertis,omitempty"`
	Comptes      any     `json:"comptes,omitempty"`
	Biens        any     `json:"biens,omitempty"`
	Credits      any     `json:"credits,omitempty"`
}

func shapeBreakdown(b networth.EntityBreakdown, detail bool) breakdownOut {
	o := breakdownOut{
		Actifs: money(b.AssetsTotal), Passifs: money(b.LiabilitiesTotal), Net: money(b.Net),
		Liquidites: round2(networth.LiquidTotal(b)), NonConvertis: b.UnconvertedCount,
	}
	if !detail {
		return o
	}
	type acc struct {
		Nom      string   `json:"nom"`
		Type     string   `json:"type"`
		Devise   string   `json:"devise"`
		Solde    float64  `json:"solde"`
		SoldeEUR *float64 `json:"solde_eur"`
		Date     string   `json:"date_solde"`
	}
	accs := []acc{}
	for _, x := range b.Accounts {
		item := acc{Nom: x.Name, Type: x.Kind, Devise: x.Currency, Solde: money(x.Balance), Date: x.LastBalanceDate}
		if x.BalanceEUR != "" {
			v := money(x.BalanceEUR)
			item.SoldeEUR = &v
		}
		accs = append(accs, item)
	}
	type asset struct {
		Nom      string   `json:"nom"`
		Type     string   `json:"type"`
		Liquide  bool     `json:"liquide"`
		ValeurEU *float64 `json:"valeur_eur"`
	}
	assets := []asset{}
	for _, x := range b.Assets {
		item := asset{Nom: x.Name, Type: x.Kind, Liquide: x.IsLiquid}
		if x.ValueEUR != "" {
			v := money(x.ValueEUR)
			item.ValeurEU = &v
		}
		assets = append(assets, item)
	}
	type credit struct {
		Nom       string  `json:"nom"`
		RestantDu float64 `json:"capital_restant_du"`
	}
	credits := []credit{}
	for _, x := range b.Liabilities {
		credits = append(credits, credit{Nom: x.Name, RestantDu: money(x.Remaining)})
	}
	o.Comptes, o.Biens, o.Credits = accs, assets, credits
	return o
}

func toolPatrimoine(ctx context.Context, env *toolEnv, a args) (any, error) {
	entite, err := a.enum("entite", "tous", "perso", "sasu", "consolide", "tous")
	if err != nil {
		return nil, err
	}
	detail, err := a.boolean("detail", false)
	if err != nil {
		return nil, err
	}
	svc := &networth.Service{Repo: env.store}
	res, err := svc.Compute(ctx, env.now)
	if err != nil {
		return nil, err
	}
	ents, err := env.store.ListEntities(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"date": env.now.Format("2006-01-02")}
	for _, e := range ents {
		if entite == "tous" || entite == e.Slug {
			out[e.Slug] = shapeBreakdown(res.ByEntity[e.ID], detail)
		}
	}
	if entite == "tous" || entite == "consolide" {
		out["consolide"] = shapeBreakdown(res.Consolidated, detail)
	}
	out["note"] = "Actifs = derniers soldes des comptes actifs + dernière valorisation des biens ; passifs = capital restant dû calculé par échéancier. Devises sans taux BCE exclues (comptes_non_convertis)."
	return out, nil
}

func entityID(ctx context.Context, store *repository.Store, slug string) (*uuid.UUID, error) {
	if slug == "consolide" {
		return nil, nil
	}
	id, err := store.GetEntityBySlug(ctx, slug)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func toolHistoriquePatrimoine(ctx context.Context, env *toolEnv, a args) (any, error) {
	entite, err := a.enum("entite", "consolide", "consolide", "perso", "sasu")
	if err != nil {
		return nil, err
	}
	months, err := a.integer("mois", defaultHistoryMonths, 1, maxHistoryMonths)
	if err != nil {
		return nil, err
	}
	id, err := entityID(ctx, env.store, entite)
	if err != nil {
		return nil, err
	}
	from := startOfMonth(env.now.AddDate(0, -months+1, 0))
	snaps, err := env.store.ListNetWorthSnapshots(ctx, id, &from, nil)
	if err != nil {
		return nil, err
	}
	type point struct {
		Date    string  `json:"date"`
		Actifs  float64 `json:"actifs"`
		Passifs float64 `json:"passifs"`
		Net     float64 `json:"net"`
	}
	// Dernier instantané de chaque mois (la série est triée par date croissante).
	var points []point
	lastMonth := ""
	for _, s := range snaps {
		p := point{Date: s.SnapshotDate.Format("2006-01-02"), Actifs: money(s.AssetsTotal), Passifs: money(s.LiabilitiesTotal), Net: money(s.Net)}
		m := p.Date[:7]
		if m == lastMonth {
			points[len(points)-1] = p
		} else {
			points = append(points, p)
			lastMonth = m
		}
	}
	out := map[string]any{"entite": entite, "points": points, "instantanes_bruts": len(snaps)}
	if len(points) == 0 {
		out["points"] = []point{}
		out["note"] = "aucun instantané sur la période (le job quotidien écrit net_worth_snapshots)"
		return out, nil
	}
	out["variation_net"] = round2(points[len(points)-1].Net - points[0].Net)
	out["du"], out["au"] = points[0].Date, points[len(points)-1].Date
	return out, nil
}

func toolTauxEpargne(ctx context.Context, env *toolEnv, a args) (any, error) {
	months, err := a.integer("mois", defaultSavingsMonths, 1, maxSavingsMonths)
	if err != nil {
		return nil, err
	}
	persoID, err := env.store.GetEntityBySlug(ctx, personalEntitySlug)
	if err != nil {
		return nil, err
	}
	from := startOfMonth(env.now.AddDate(0, -months+1, 0))
	// La moyenne glissante 12 mois a besoin de 11 mois d'historique en amont.
	txns, excluded, err := env.store.ListSavingsTransactions(ctx, persoID, from.AddDate(0, -11, 0))
	if err != nil {
		return nil, err
	}
	rates := fire.SavingsRate(txns)
	flows := fire.MonthlyNetFlow(txns)
	netByMonth := make(map[string]float64, len(flows))
	for _, f := range flows {
		netByMonth[f.Month] = f.Net
	}
	type point struct {
		Mois         string   `json:"mois"`
		Taux         *float64 `json:"taux_pct"`
		Moyenne12    *float64 `json:"moyenne_12m_pct"`
		EpargneNette float64  `json:"epargne_nette"`
		EnCours      bool     `json:"mois_en_cours,omitempty"`
	}
	firstMonth := from.Format("2006-01")
	current := env.now.Format("2006-01")
	points := []point{}
	var sumRate, sumNet float64
	var nRate, nNet int
	for _, r := range rates {
		if r.Month < firstMonth {
			continue
		}
		p := point{Mois: r.Month, Taux: pct(r.Rate), Moyenne12: pct(r.Avg12), EpargneNette: round2(netByMonth[r.Month]), EnCours: r.Month == current}
		points = append(points, p)
		if r.Month == current {
			continue // mois partiel : exclu des moyennes de synthèse
		}
		if r.Rate != nil {
			sumRate += *r.Rate
			nRate++
		}
		sumNet += netByMonth[r.Month]
		nNet++
	}
	synth := map[string]any{"mois_complets": nNet}
	if nRate > 0 {
		synth["taux_moyen_pct"] = round1(sumRate / float64(nRate) * 100)
	}
	if nNet > 0 {
		synth["epargne_mensuelle_moyenne"] = round2(sumNet / float64(nNet))
		synth["epargne_nette_totale"] = round2(sumNet)
	}
	if len(points) > 0 && points[len(points)-1].Moyenne12 != nil {
		synth["derniere_moyenne_12m_pct"] = *points[len(points)-1].Moyenne12
	}
	return map[string]any{
		"entite":           personalEntitySlug,
		"mois":             points,
		"synthese":         synth,
		"hors_eur_exclues": excluded,
		"note":             "Taux = (revenus − dépenses nettes de remboursements − impôts) / revenus ; virements internes exclus ; taux absent si aucun revenu catégorisé ce mois-là. Synthèse hors mois en cours.",
	}, nil
}

func toolProjectionFire(ctx context.Context, env *toolEnv, a args) (any, error) {
	name, err := a.str("scenario")
	if err != nil {
		return nil, err
	}
	scenarios, err := env.store.ListFireScenarios(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(scenarios))
	var sc *models.FireScenario
	for i := range scenarios {
		names = append(names, scenarios[i].Name)
		if name != "" && strings.EqualFold(scenarios[i].Name, name) {
			sc = &scenarios[i]
		}
		if name == "" && scenarios[i].IsDefault && sc == nil {
			sc = &scenarios[i]
		}
	}
	if sc == nil {
		if name != "" {
			return nil, badArg("scénario %q introuvable ; disponibles : %s", name, strings.Join(names, ", "))
		}
		if len(scenarios) == 0 {
			return nil, badArg("aucun scénario FIRE saisi dans l'app (écran /fire)")
		}
		sc = &scenarios[0]
	}

	persoID, err := env.store.GetEntityBySlug(ctx, personalEntitySlug)
	if err != nil {
		return nil, err
	}
	nw, err := (&networth.Service{Repo: env.store}).Compute(ctx, env.now)
	if err != nil {
		return nil, err
	}
	capital := networth.LiquidTotal(nw.ByEntity[persoID])

	source := "override du scénario"
	var monthly float64
	excluded := 0
	if sc.MonthlySavingsOverride != nil {
		monthly, err = strconv.ParseFloat(*sc.MonthlySavingsOverride, 64)
		if err != nil {
			return nil, fmt.Errorf("override illisible: %w", err)
		}
	} else {
		source = "moyenne observée sur 12 mois"
		txns, exc, err := env.store.ListSavingsTransactions(ctx, persoID, startOfMonth(env.now.AddDate(0, -12, 0)))
		if err != nil {
			return nil, err
		}
		excluded = exc
		monthly = fire.AverageLast12(fire.MonthlyNetFlow(txns))
	}

	parse := func(s string) (float64, error) { return strconv.ParseFloat(s, 64) }
	annual, e1 := parse(sc.AnnualExpenses)
	wr, e2 := parse(sc.WithdrawalRate)
	ret, e3 := parse(sc.ExpectedReturn)
	infl, e4 := parse(sc.Inflation)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return nil, errors.New("paramètres de scénario illisibles")
	}
	res, err := fire.Project(capital, monthly, ret, infl, wr, annual, env.now)
	if err != nil {
		return nil, badArg("scénario invalide : %v", err)
	}
	fireNumber, _ := strconv.ParseFloat(res.FireNumber, 64)
	progression, _ := fire.Progression(capital, fireNumber)

	jalons := []map[string]any{}
	for _, y := range res.Years {
		if y.Year%projectionMilestoneYr == 0 {
			jalons = append(jalons, map[string]any{"annee": y.Year, "date": y.Date, "capital": money(y.Capital)})
		}
	}
	out := map[string]any{
		"scenario": map[string]any{
			"nom": sc.Name, "par_defaut": sc.IsDefault, "depenses_annuelles": money(sc.AnnualExpenses),
			"taux_retrait_pct": round2(wr * 100), "rendement_attendu_pct": round2(ret * 100), "inflation_pct": round2(infl * 100),
		},
		"nombre_fire":            money(res.FireNumber),
		"capital_liquide_actuel": round2(capital),
		"progression_pct":        round1(progression * 100),
		"epargne_mensuelle":      map[string]any{"montant": round2(monthly), "source": source, "hors_eur_exclues": excluded},
		"jalons":                 jalons,
		"scenarios_disponibles":  names,
		"note":                   "Simulation mensuelle sur 30 ans au rendement réel ((1+rendement)/(1+inflation)−1). Capital de départ = liquidités perso (comptes + biens liquides), hors immobilier.",
	}
	if res.ReachedDate != nil {
		out["date_atteinte"] = *res.ReachedDate
		if d, err := time.ParseInLocation("2006-01-02", *res.ReachedDate, parisLoc); err == nil {
			out["annees_restantes"] = round1(d.Sub(dateOnly(env.now)).Hours() / 24 / 365.25)
		}
	} else {
		out["date_atteinte"] = nil
		out["note_atteinte"] = "non atteint en 30 ans avec ces hypothèses"
	}
	return out, nil
}
