#!/usr/bin/env bash
# Borra ÚNICAMENTE el contenedor y el volumen de integración creados por db-up.sh.
set -euo pipefail
docker rm -f edutrak-integration-pg >/dev/null 2>&1 || true
docker volume rm edutrak_integration_pgdata >/dev/null 2>&1 || true
rm -rf ./tmp/integration-evidence
echo "Entorno de base de datos de integración eliminado."
