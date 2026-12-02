# Entorno de INTEGRACIÓN LOCAL (todo ficticio) para PowerShell. Uso (punto y espacio: carga las variables en la sesión actual):
#   . .\scripts\integration\env.ps1
# NO es configuración de producción. Equivalente a env.sh.
$env:APP_ENV = 'development'
$env:HTTP_PORT = '8080'
$env:LOG_LEVEL = 'info'
$env:DATABASE_URL = 'postgres://edutrak:edutrak_dev_password@127.0.0.1:5545/edutrak_integration?sslmode=disable'
# Clave de desarrollo ficticia (>= 32 bytes). Nunca la uses fuera de local.
$env:JWT_SECRET = 'integration-only-jwt-secret-0123456789abcdef'
$env:AUTH_ALLOWED_ORIGINS = 'https://localhost:4200,http://localhost:4200'
$env:CORS_ALLOWED_ORIGINS = ''
# Red institucional de PRUEBAS, aislada y explícita (la validación de red NO se desactiva).
$env:ALLOWED_NETWORKS = '127.0.0.1/32,::1/128'
$env:TRUSTED_PROXIES = '127.0.0.1/32,::1/128'
# MFA y recuperación (SOLO desarrollo): clave ficticia de 32 bytes; los códigos de recuperación se imprimen en el log.
$env:DATA_ENCRYPTION_KEY = 'aW50ZWdyYXRpb24tb25seS1kYXRhLWtleS0wMDAwMDE='
$env:RECOVERY_DEV_CONSOLE = 'true'
if (-not $env:STORAGE_DIR) { $env:STORAGE_DIR = './tmp/integration-evidence' }
$env:MAX_EVIDENCE_MB = '10'
$env:DEMO_PASSWORD = 'demo-passphrase-2026'
$env:SEED_ADMIN_NUMBER = '10000001'
$env:SEED_ADMIN_PASSWORD = 'admin-local-passphrase-2026'

# Protección: estos scripts solo trabajan contra una base LOCAL y con APP_ENV=development.
if ($env:APP_ENV -ne 'development' -or $env:DATABASE_URL -notmatch '@(127\.0\.0\.1|localhost|\[::1\]):\d+/') {
    throw 'Entorno de integración inseguro: APP_ENV debe ser development y DATABASE_URL debe apuntar a 127.0.0.1/localhost.'
}
