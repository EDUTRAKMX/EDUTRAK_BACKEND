#!/usr/bin/env bash
# Entorno de INTEGRACIÓN LOCAL (todo ficticio). Úsalo con `source scripts/integration/env.sh`.
# NO es configuración de producción: APP_ENV=development, red de asistencia de PRUEBAS explícita y contraseñas de ejemplo.
export APP_ENV=development
export HTTP_PORT=8080
export LOG_LEVEL=info
export DATABASE_URL="postgres://edutrak:edutrak_dev_password@127.0.0.1:5545/edutrak_integration?sslmode=disable"
# Clave de desarrollo ficticia (>= 32 bytes). Nunca la uses fuera de local.
export JWT_SECRET="integration-only-jwt-secret-0123456789abcdef"
# Orígenes del navegador autorizados para login/refresh/logout (CSRF) y CORS. Angular sirve https://localhost:4200 con proxy /api.
export AUTH_ALLOWED_ORIGINS="https://localhost:4200,http://localhost:4200"
export CORS_ALLOWED_ORIGINS=""
# Red institucional de PRUEBAS, aislada y explícita: solo el bucle local. El proxy de `ng serve` (127.0.0.1) es proxy de confianza.
# La validación de red NO se desactiva: una petición con otra IP de cliente (X-Forwarded-For) es rechazada (403 network_not_allowed).
export ALLOWED_NETWORKS="127.0.0.1/32,::1/128"
export TRUSTED_PROXIES="127.0.0.1/32,::1/128"
# MFA y recuperación (SOLO desarrollo): clave ficticia de 32 bytes en Base64; los códigos de recuperación se imprimen en el log.
export DATA_ENCRYPTION_KEY="aW50ZWdyYXRpb24tb25seS1kYXRhLWtleS0wMDAwMDE="
export RECOVERY_DEV_CONSOLE=true
export STORAGE_DIR="${STORAGE_DIR:-./tmp/integration-evidence}"
export MAX_EVIDENCE_MB=10
export DEMO_PASSWORD="demo-passphrase-2026"
export SEED_ADMIN_NUMBER=10000001
export SEED_ADMIN_PASSWORD="admin-local-passphrase-2026"

# Protección: solo base LOCAL y APP_ENV=development.
case "$DATABASE_URL" in
  *@127.0.0.1:*|*@localhost:*|*@\[::1\]:*) ;;
  *) echo "Entorno de integración inseguro: DATABASE_URL debe apuntar a 127.0.0.1/localhost" >&2; return 1 2>/dev/null || exit 1 ;;
esac
[ "$APP_ENV" = "development" ] || { echo "Entorno de integración inseguro: APP_ENV debe ser development" >&2; return 1 2>/dev/null || exit 1; }
