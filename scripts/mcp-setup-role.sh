#!/usr/bin/env bash
# mcp-setup-role.sh — crée (ou fait tourner le mot de passe de) `fire_mcp_ro`, le rôle
# Postgres SELECT-only du serveur MCP FireBudget, et range le DSN dans le coffre
# ~/.claude/mcp.env (MCP_FIRE_DSN + MCP_FIRE_NET). Idempotent.
#
# - Le mot de passe est généré ici, passé à psql par STDIN (jamais en argument, donc
#   invisible dans `ps`) et n'est JAMAIS affiché.
# - Une seule transaction : si un GRANT échoue, le mot de passe n'est pas changé non plus
#   (le DSN du coffre reste valide).
# - Seul le catalogue des rôles/privilèges est modifié : aucune donnée applicative.
# - Privilèges exacts : scripts/mcp_ro_role.sql.
#
# Usage : scripts/mcp-setup-role.sh   (depuis n'importe où ; conteneur fire-postgres up)
set -euo pipefail
set +x
# Tout fichier créé ici (coffre absent, fichier temporaire) naît en 600.
umask 077

here="$(cd "$(dirname "$0")" && pwd)"
container="${FIRE_PG_CONTAINER:-fire-postgres}"
network="${FIRE_PG_NETWORK:-fire_fire-internal}"
vault="${FIRE_MCP_VAULT:-${HOME}/.claude/mcp.env}"

pw="$(openssl rand -hex 24)"

{
  printf "DO \$do\$ BEGIN\n"
  printf "  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'fire_mcp_ro')\n"
  printf "    THEN ALTER ROLE fire_mcp_ro WITH LOGIN PASSWORD '%s';\n" "$pw"
  printf "    ELSE CREATE ROLE fire_mcp_ro WITH LOGIN PASSWORD '%s';\n" "$pw"
  printf "  END IF;\nEND \$do\$;\n"
  cat "${here}/mcp_ro_role.sql"
} | docker exec -i "$container" psql -X -q --single-transaction -v ON_ERROR_STOP=1 -U fire -d fire >/dev/null

tmp="$(mktemp)"
grep -vE '^export MCP_FIRE_(DSN|NET)=' "$vault" > "$tmp" 2>/dev/null || true
printf "export MCP_FIRE_DSN='postgres://fire_mcp_ro:%s@%s:5432/fire?sslmode=disable'\n" "$pw" "$container" >> "$tmp"
printf "export MCP_FIRE_NET='%s'\n" "$network" >> "$tmp"
# `cat >` réécrit le contenu en conservant le fichier (et donc ses droits 600).
cat "$tmp" > "$vault"
\rm -f "$tmp"
unset pw

echo "OK — rôle fire_mcp_ro (SELECT-only) à jour ; MCP_FIRE_DSN et MCP_FIRE_NET rangés dans ${vault}"
