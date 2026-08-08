#!/usr/bin/env bash
# Dispara várias requisições ao mesmo tempo e resume os status recebidos.
#
# Uso:
#   ./scripts/load-test.sh [quantidade] [token]
#
# Exemplos:
#   ./scripts/load-test.sh 15                # limite por IP
#   ./scripts/load-test.sh 15 abc123         # limite do token abc123
#   URL=http://localhost:8080/ ./scripts/load-test.sh 30
set -euo pipefail

URL="${URL:-http://localhost:8080/}"
TOTAL="${1:-15}"
TOKEN="${2:-}"

cabecalho=()
if [[ -n "$TOKEN" ]]; then
  cabecalho=(-H "API_KEY: $TOKEN")
  echo "Enviando $TOTAL requisições simultâneas para $URL com API_KEY: $TOKEN"
else
  echo "Enviando $TOTAL requisições simultâneas para $URL (sem token, limite por IP)"
fi

resultados=$(
  for _ in $(seq 1 "$TOTAL"); do
    curl -s -o /dev/null -w '%{http_code}\n' "${cabecalho[@]}" "$URL" &
  done
  wait
)

echo
echo "Respostas por status:"
echo "$resultados" | sort | uniq -c | awk '{printf "  %s → %s requisições\n", $2, $1}'
