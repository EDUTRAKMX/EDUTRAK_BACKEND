# Compila, migra y ejecuta la API Go en http://127.0.0.1:8080 (primer plano; Ctrl+C la detiene). Ejecutar desde la raíz del backend.
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\env.ps1"
New-Item -ItemType Directory -Force tmp, $env:STORAGE_DIR | Out-Null
go build -o tmp/edutrak-api.exe ./cmd/api
go build -o tmp/edutrak-migrate.exe ./cmd/migrate
go build -o tmp/edutrak-seed.exe ./cmd/seed
& ./tmp/edutrak-migrate.exe
& ./tmp/edutrak-api.exe
