# Borra ÚNICAMENTE el contenedor y el volumen de integración creados por db-up.ps1 (y la carpeta de evidencias local).
docker rm -f edutrak-integration-pg 2>$null | Out-Null
docker volume rm edutrak_integration_pgdata 2>$null | Out-Null
Remove-Item -Recurse -Force ./tmp/integration-evidence -ErrorAction SilentlyContinue
Write-Host 'Entorno de base de datos de integración eliminado.'
