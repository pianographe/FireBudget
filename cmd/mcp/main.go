// Commande fire-mcp : serveur MCP (stdio) en LECTURE SEULE sur la base de fire.
//
// Configuration (jamais d'argument en ligne de commande pour le DSN, qui contient un
// mot de passe et serait visible dans `ps`) :
//   - FIRE_MCP_DSN       DSN Postgres du rôle fire_mcp_ro ;
//   - FIRE_MCP_DSN_FILE  alternative : chemin d'un fichier contenant le DSN.
//
// stdout est réservé au protocole ; les journaux partent sur stderr.
// Lancé par le wrapper ~/.local/bin/mcp/fire (conteneur sur le réseau interne de fire).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/pianographe/firebudget/internal/mcpserver"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	dsn := strings.TrimSpace(os.Getenv("FIRE_MCP_DSN"))
	if dsn == "" {
		if path := strings.TrimSpace(os.Getenv("FIRE_MCP_DSN_FILE")); path != "" {
			b, err := os.ReadFile(path)
			if err != nil {
				logger.Error("lecture FIRE_MCP_DSN_FILE impossible", "err", err)
			} else {
				dsn = strings.TrimSpace(string(b))
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var backend mcpserver.Backend
	var db *mcpserver.LazyDB
	if dsn != "" {
		db = mcpserver.NewLazyDB(dsn)
		backend = db
	} else {
		logger.Warn("aucun DSN : initialize/tools/list répondent, les outils renverront une erreur")
	}

	srv := mcpserver.New(backend, logger)
	err := srv.Serve(ctx, os.Stdin, os.Stdout)
	if db != nil {
		db.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
