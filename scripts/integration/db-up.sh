#!/usr/bin/env bash
# PostgreSQL de integración: contenedor y volumen NOMBRADOS propios (no toca ningún otro contenedor ni volumen).
# Los datos persisten entre reinicios del API; para empezar de cero: scripts/integration/db-reset.sh (borra SOLO este volumen).
set -euo pipefail
NAME=edutrak-integration-pg
VOL=edutrak_integration_pgdata
if docker ps --format '{{.Names}}' | grep -qx "$NAME"; then echo "$NAME ya está en ejecución"; exit 0; fi
if docker ps -a --format '{{.Names}}' | grep -qx "$NAME"; then docker start "$NAME" >/dev/null; else
  MSYS_NO_PATHCONV=1 docker run -d --name "$NAME" -e POSTGRES_USER=edutrak -e POSTGRES_PASSWORD=edutrak_dev_password \
    -e POSTGRES_DB=edutrak_integration -v "$VOL":/var/lib/postgresql/data -p 127.0.0.1:5545:5432 postgres:16-alpine >/dev/null
fi
for _ in $(seq 1 40); do docker exec "$NAME" pg_isready -U edutrak -d edutrak_integration >/dev/null 2>&1 && { echo "PostgreSQL listo en 127.0.0.1:5545"; exit 0; }; sleep 2; done
echo "PostgreSQL no respondió" >&2; exit 1
