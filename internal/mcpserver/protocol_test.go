package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// rpc exécute un script de messages JSON-RPC (un par ligne) contre srv via Serve, comme
// le ferait un client stdio, et renvoie les réponses indexées par id.
func rpc(t *testing.T, srv *Server, msgs ...string) map[string]map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(strings.Join(msgs, "\n")+"\n"), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	resp := map[string]map[string]any{}
	dec := json.NewDecoder(&out)
	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatalf("réponse non JSON: %v", err)
		}
		id, _ := json.Marshal(m["id"])
		resp[string(id)] = m
	}
	return resp
}

const initMsg = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`
const initializedMsg = `{"jsonrpc":"2.0","method":"notifications/initialized"}`

func TestHandshakeAndToolList(t *testing.T) {
	srv := New(nil, nil)
	r := rpc(t, srv, initMsg, initializedMsg, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if len(r) != 3 {
		t.Fatalf("3 réponses attendues (la notification n'en produit pas), reçu %d : %v", len(r), r)
	}
	init := r["1"]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-06-18" {
		t.Errorf("version négociée = %v", init["protocolVersion"])
	}
	if init["serverInfo"].(map[string]any)["name"] != "FireBudget" {
		t.Errorf("serverInfo inattendu: %v", init["serverInfo"])
	}
	if _, ok := init["capabilities"].(map[string]any)["tools"]; !ok {
		t.Error("capacité tools absente")
	}

	tools := r["2"]["result"].(map[string]any)["tools"].([]any)
	want := []string{"categories", "comptes", "transactions", "depenses_par_categorie", "patrimoine", "historique_patrimoine", "taux_epargne", "projection_fire"}
	if len(tools) != len(want) {
		t.Fatalf("%d outils, %d attendus", len(tools), len(want))
	}
	for i, raw := range tools {
		tool := raw.(map[string]any)
		if tool["name"] != want[i] {
			t.Errorf("outil %d = %v, attendu %s", i, tool["name"], want[i])
		}
		ann := tool["annotations"].(map[string]any)
		if ann["readOnlyHint"] != true || ann["destructiveHint"] != false || ann["openWorldHint"] != false {
			t.Errorf("%s : annotations lecture seule incorrectes %v", want[i], ann)
		}
		schema := tool["inputSchema"].(map[string]any)
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Errorf("%s : schéma d'entrée non strict %v", want[i], schema)
		}
	}
}

func TestUnknownProtocolVersionFallsBackToLatest(t *testing.T) {
	r := rpc(t, New(nil, nil), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if v := r["1"]["result"].(map[string]any)["protocolVersion"]; v != supportedProtocolVersions[0] {
		t.Errorf("version de repli = %v", v)
	}
}

func TestProtocolErrors(t *testing.T) {
	r := rpc(t, New(nil, nil),
		`pas du json`,
		`{"jsonrpc":"2.0","id":10,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"virement","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{}}`,
	)
	if code := r["null"]["error"].(map[string]any)["code"]; code != float64(codeParseError) {
		t.Errorf("parse error: code %v", code)
	}
	if code := r["10"]["error"].(map[string]any)["code"]; code != float64(codeMethodNotFound) {
		t.Errorf("méthode inconnue: code %v", code)
	}
	if code := r["11"]["error"].(map[string]any)["code"]; code != float64(codeInvalidParams) {
		t.Errorf("outil inconnu: code %v", code)
	}
	if code := r["12"]["error"].(map[string]any)["code"]; code != float64(codeInvalidParams) {
		t.Errorf("tools/call sans nom: code %v", code)
	}
}

func toolResult(t *testing.T, m map[string]any) (string, bool) {
	t.Helper()
	res, ok := m["result"].(map[string]any)
	if !ok {
		t.Fatalf("pas de result: %v", m)
	}
	content := res["content"].([]any)
	return content[0].(map[string]any)["text"].(string), res["isError"] == true
}

func TestToolCallWithoutBackendIsToolError(t *testing.T) {
	r := rpc(t, New(nil, nil), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"comptes","arguments":{}}}`)
	text, isErr := toolResult(t, r["1"])
	if !isErr || !strings.Contains(text, "non configurée") {
		t.Errorf("attendu une erreur d'outil explicite, reçu %q (isError=%v)", text, isErr)
	}
}

type failingBackend struct{ err error }

func (f failingBackend) Pool(context.Context) (*pgxpool.Pool, error) { return nil, f.err }

func TestWritableRoleIsReportedVerbatim(t *testing.T) {
	r := rpc(t, New(failingBackend{ErrWritableRole}, nil), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"patrimoine"}}`)
	text, isErr := toolResult(t, r["1"])
	if !isErr || !strings.Contains(text, "NON lecture seule") {
		t.Errorf("reçu %q", text)
	}
}

func TestUnknownArgumentRejectedBeforeDatabase(t *testing.T) {
	srv := New(failingBackend{errors.New("ne doit pas être appelé")}, nil)
	r := rpc(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"comptes","arguments":{"entitee":"perso"}}}`)
	text, isErr := toolResult(t, r["1"])
	if !isErr || !strings.Contains(text, "argument inconnu") {
		t.Errorf("reçu %q (isError=%v)", text, isErr)
	}
}

func TestArgumentHelpers(t *testing.T) {
	parse := func(raw string) args {
		a, err := parseArgs(json.RawMessage(raw), map[string]any{"x": nil})
		if err != nil {
			t.Fatalf("parseArgs(%s): %v", raw, err)
		}
		return a
	}
	if _, err := parse(`{"x":"autre"}`).enum("x", "a", "a", "b"); err == nil || !strings.Contains(err.Error(), "valeurs admises") {
		t.Errorf("enum hors liste accepté: %v", err)
	}
	if v, err := parse(`{"x":"B"}`).enum("x", "a", "a", "b"); err != nil || v != "b" {
		t.Errorf("enum insensible à la casse: %v %v", v, err)
	}
	if _, err := parse(`{"x":1000}`).integer("x", 25, 1, 100); err == nil {
		t.Error("entier hors bornes accepté")
	}
	if _, err := parse(`{"x":2.5}`).integer("x", 25, 1, 100); err == nil {
		t.Error("entier non entier accepté")
	}
	if v, err := parse(`{}`).integer("x", 25, 1, 100); err != nil || v != 25 {
		t.Errorf("défaut entier: %v %v", v, err)
	}
	if f, err := parse(`{"x":"12,5"}`).num("x"); err != nil || *f != 12.5 {
		t.Errorf("nombre à virgule: %v %v", f, err)
	}
	if _, err := parse(`{"x":"` + strings.Repeat("y", 101) + `"}`).str("x"); err == nil {
		t.Error("texte > 100 caractères accepté")
	}
	if _, err := parse(`{"x":"oui"}`).boolean("x", false); err == nil {
		t.Error("booléen texte accepté")
	}
	if _, err := (args{"mois": "2026-13"}).period(time.Now()); err == nil {
		t.Error("mois 13 accepté")
	}
	if _, err := (args{"date_debut": "hier"}).period(time.Now()); err == nil {
		t.Error("date libre acceptée")
	}
}

func TestPeriodResolution(t *testing.T) {
	now := time.Date(2026, 10, 15, 12, 0, 0, 0, parisLoc)
	p, err := args{}.period(now)
	if err != nil || p.From.Format("2006-01-02") != "2026-10-01" || p.To.Format("2006-01-02") != "2026-10-15" {
		t.Errorf("défaut = %v → %v (%v)", p.From, p.To, err)
	}
	p, err = args{"mois": "2026-02"}.period(now)
	if err != nil || p.From.Format("2006-01-02") != "2026-02-01" || p.To.Format("2006-01-02") != "2026-02-28" {
		t.Errorf("février = %v → %v (%v)", p.From, p.To, err)
	}
	if _, err := (args{"mois": "2026-02", "date_debut": "2026-01-01"}).period(now); err == nil {
		t.Error("mois + date_debut doivent être exclusifs")
	}
	if _, err := (args{"date_debut": "2026-05-01", "date_fin": "2026-04-01"}).period(now); err == nil {
		t.Error("période inversée acceptée")
	}
	if _, err := (args{"date_debut": "2000-01-01"}).period(now); err == nil {
		t.Error("période > 10 ans acceptée")
	}
}

func TestMaskIBANAndEscapeLike(t *testing.T) {
	if got := maskIBAN("FR76 3000 6000 0112 3456 7890 189"); got != "FR76…0189" {
		t.Errorf("maskIBAN = %q", got)
	}
	if got := maskIBAN("abc"); got != "" {
		t.Errorf("IBAN court doit être masqué entièrement, reçu %q", got)
	}
	if got := escapeLike(`50%_\`); got != `50\%\_\\` {
		t.Errorf("escapeLike = %q", got)
	}
}

func TestOversizedLineDoesNotKillServer(t *testing.T) {
	big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", maxLineBytes+10) + `"}}`
	r := rpc(t, New(nil, nil), big, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if r["null"]["error"] == nil {
		t.Error("ligne géante : erreur attendue")
	}
	if _, ok := r["2"]["result"]; !ok {
		t.Error("le serveur doit continuer après une ligne géante")
	}
}
