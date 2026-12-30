// Package mcpserver expose les données de fire à un assistant (Claude « Max ») via le
// Model Context Protocol, en LECTURE SEULE. Patron maison « app-as-MCP » (cf.
// discord-bots/loremaster/mcp_server.py), décliné en Go pour réutiliser la logique
// métier existante (repository, networth, fire) au lieu de la dupliquer.
//
// Transport : JSON-RPC 2.0 sur stdio, un message JSON par ligne (spec MCP « stdio »).
// Aucune dépendance MCP externe : le sous-ensemble utile (initialize, ping, tools/list,
// tools/call) tient en quelques dizaines de lignes et reste auditable.
//
// Garanties : aucun outil d'écriture, connexion Postgres ouverte avec un rôle SELECT-only
// en transaction lecture seule (cf. db.go), résultats bornés, aucun appel réseau sortant
// (le binaire ne contacte que Postgres ; le conteneur tourne sur le réseau interne de fire).
package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
)

// ServerName et ServerVersion sont annoncés au client dans initialize.
const (
	ServerName    = "FireBudget"
	ServerVersion = "1.0.0"
)

// supportedProtocolVersions : si le client demande l'une de ces versions, on la lui
// renvoie ; sinon on propose la plus récente (le client décide alors de continuer ou non,
// comme le prévoit la négociation de version MCP).
var supportedProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// maxLineBytes borne la taille d'un message entrant (un appel d'outil fait quelques
// centaines d'octets ; 1 Mo laisse une marge large sans permettre d'épuiser la mémoire).
const maxLineBytes = 1 << 20

// Codes d'erreur JSON-RPC 2.0.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Server porte le catalogue d'outils et la source de données.
type Server struct {
	backend Backend
	logger  *slog.Logger
	tools   []toolDef
	byName  map[string]toolDef
	outMu   sync.Mutex
}

// New construit un serveur. backend peut être nil (tests de protocole, ou base
// indisponible) : les appels d'outils renvoient alors une erreur d'outil explicite,
// mais initialize et tools/list répondent toujours, sans jamais toucher la base.
func New(backend Backend, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{backend: backend, logger: logger, byName: map[string]toolDef{}}
	s.tools = catalog()
	for _, t := range s.tools {
		s.byName[t.Name] = t
	}
	return s
}

// Serve lit les requêtes sur in et écrit les réponses sur out jusqu'à EOF.
// Les requêtes sont traitées séquentiellement : un seul utilisateur, des requêtes
// courtes, et ça garantit qu'une session ne consomme jamais plus d'une connexion.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 64*1024)
	enc := json.NewEncoder(out)
	for {
		line, tooLong, err := readLine(r)
		if err != nil && err != io.EOF {
			return fmt.Errorf("mcp: lecture stdin: %w", err)
		}
		var resp *rpcResponse
		if tooLong {
			// Message hors bornes : on répond une erreur et on continue, sans mourir.
			resp = errResp(nil, codeInvalidRequest, "message trop volumineux")
		} else if len(bytes.TrimSpace(line)) > 0 {
			resp = s.handleLine(ctx, line)
		}
		if resp != nil {
			s.outMu.Lock()
			werr := enc.Encode(resp)
			s.outMu.Unlock()
			if werr != nil {
				return fmt.Errorf("mcp: écriture réponse: %w", werr)
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}

// readLine lit une ligne entière ; au-delà de maxLineBytes, elle consomme le reste de
// la ligne sans le garder et signale tooLong.
func readLine(r *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		chunk, isPrefix, rerr := r.ReadLine()
		if rerr != nil {
			return line, tooLong, rerr
		}
		if !tooLong {
			if len(line)+len(chunk) > maxLineBytes {
				tooLong, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if !isPrefix {
			return line, tooLong, nil
		}
	}
}

func (s *Server) handleLine(ctx context.Context, line []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: codeParseError, Message: "JSON invalide"}}
	}
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	if req.JSONRPC != "2.0" || req.Method == "" {
		if isNotification {
			return nil
		}
		return errResp(req.ID, codeInvalidRequest, "requête JSON-RPC 2.0 invalide")
	}
	if isNotification {
		// notifications/initialized, notifications/cancelled… : rien à répondre.
		return nil
	}

	switch req.Method {
	case "initialize":
		return okResp(req.ID, s.initializeResult(req.Params))
	case "ping":
		return okResp(req.ID, map[string]any{})
	case "tools/list":
		return okResp(req.ID, map[string]any{"tools": s.toolList()})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			return errResp(req.ID, codeInvalidParams, "paramètres tools/call invalides (name requis)")
		}
		t, ok := s.byName[p.Name]
		if !ok {
			return errResp(req.ID, codeInvalidParams, "outil inconnu: "+p.Name)
		}
		return okResp(req.ID, s.callTool(ctx, t, p.Arguments))
	default:
		return errResp(req.ID, codeMethodNotFound, "méthode non prise en charge: "+req.Method)
	}
}

func (s *Server) initializeResult(params json.RawMessage) map[string]any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := supportedProtocolVersions[0]
	for _, v := range supportedProtocolVersions {
		if v == p.ProtocolVersion {
			version = v
			break
		}
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": ServerName, "version": ServerVersion},
		"instructions": "Finances personnelles de l’utilisateur (FireBudget), en LECTURE SEULE. " +
			"Montants en euros, signés (négatif = sortie d'argent). Entités : « perso » (l’utilisateur) et « sasu » (la société). " +
			"Commencer par `categories` pour connaître les slugs, puis `depenses_par_categorie` pour « combien en X ce mois-ci », " +
			"`patrimoine` pour le patrimoine net, `taux_epargne`, `projection_fire`. Les données restent sur le NAS : ne pas les recopier hors de la conversation.",
	}
}

func okResp(id json.RawMessage, result any) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func errResp(id json.RawMessage, code int, msg string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}
