#!/usr/bin/env bash
# Compila y ejecuta la API Go con el entorno de integración (migraciones aplicadas antes de arrancar).
set -euo pipefail
cd "$(dirname "$0")/../.."
source scripts/integration/env.sh
mkdir -p tmp "$STORAGE_DIR"
go build -o tmp/edutrak-api ./cmd/api
go build -o tmp/edutrak-migrate ./cmd/migrate
go build -o tmp/edutrak-seed ./cmd/seed
./tmp/edutrak-migrate
exec ./tmp/edutrak-api
