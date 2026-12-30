#!/usr/bin/env bash
# Smoke test de fire.
# Usage : scripts/smoke.sh [base_url]
# Défaut : http://localhost:8080 (passer l’URL de l’instance en premier argument)
set -euo pipefail

BASE="${1:-http://localhost:8080}"
fail=0

check() {
  local path="$1" expect="$2"
  local code
  code=$(curl -sk -o /dev/null -w '%{http_code}' "${BASE}${path}" || echo 000)
  if [ "$code" = "$expect" ]; then
    echo "  OK   ${path} -> ${code}"
  else
    echo "  FAIL ${path} -> ${code} (attendu ${expect})"
    fail=1
  fi
}

# check_any accepte plusieurs codes valides (ex. "/" derrière Authelia répond
# 302 vers le portail SSO sans session, ou 200 si déjà authentifié).
check_any() {
  local path="$1"; shift
  local expects=("$@")
  local code
  code=$(curl -sk -o /dev/null -w '%{http_code}' "${BASE}${path}" || echo 000)
  for e in "${expects[@]}"; do
    if [ "$code" = "$e" ]; then
      echo "  OK   ${path} -> ${code}"
      return
    fi
  done
  echo "  FAIL ${path} -> ${code} (attendu l'un de : ${expects[*]})"
  fail=1
}

echo "Smoke test : ${BASE}"
check "/api/health" 200
check_any "/" 200 302
# Vérification négative : /metrics ne doit JAMAIS être servi sur le port public
# (la métrologie Prometheus vit exclusivement sur FIRE_METRICS_ADDR, réseau
# Docker interne — cf. internal/handlers/router.go, qui répond 404 lui-même).
# Deux codes sont acceptés côté public, tous deux prouvant la non-exposition :
#   - 404 : la requête a atteint fire, dont le routeur répond explicitement
#     "route inconnue" plutôt que de laisser le repli SPA servir 200 ;
#   - 302 : la requête n'a même pas atteint fire — Authelia (règle de
#     bypass posée uniquement sur ^/api/health$) l'a interceptée avant et
#     redirige vers le portail SSO, ce qui est tout aussi probant.
check_any "/metrics" 404 302

if [ "$fail" -ne 0 ]; then
  echo "Smoke test ÉCHOUÉ"
  exit 1
fi
echo "Smoke test RÉUSSI"
