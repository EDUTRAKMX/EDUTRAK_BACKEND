# Detiene la API (proceso que escucha en :8080) y el contenedor de PostgreSQL de integración. El volumen NO se borra.
$c = Get-NetTCPConnection -LocalPort 8080 -State Listen -ErrorAction SilentlyContinue
if ($c) { Stop-Process -Id ($c | Select-Object -First 1).OwningProcess -Force; Write-Host 'API detenida' }
docker stop edutrak-integration-pg | Out-Null
Write-Host 'PostgreSQL detenido (datos conservados en el volumen)'
