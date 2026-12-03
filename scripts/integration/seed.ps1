# Siembra el primer ADMIN y los datos académicos FICTICIOS de demostración (idempotente; se niega con APP_ENV=production).
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\env.ps1"
go build -o tmp/edutrak-seed.exe ./cmd/seed
& ./tmp/edutrak-seed.exe
& ./tmp/edutrak-seed.exe demo
