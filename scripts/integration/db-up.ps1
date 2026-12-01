# PostgreSQL de integración (contenedor edutrak-integration-pg, volumen edutrak_integration_pgdata, 127.0.0.1:5545). Requiere Docker Desktop.
$ErrorActionPreference = 'Stop'
$name = 'edutrak-integration-pg'
$vol = 'edutrak_integration_pgdata'
if ((docker ps --format '{{.Names}}') -contains $name) { Write-Host "$name ya está en ejecución"; return }
if ((docker ps -a --format '{{.Names}}') -contains $name) { docker start $name | Out-Null }
else {
    docker run -d --name $name -e POSTGRES_USER=edutrak -e POSTGRES_PASSWORD=edutrak_dev_password -e POSTGRES_DB=edutrak_integration `
        -v "${vol}:/var/lib/postgresql/data" -p 127.0.0.1:5545:5432 postgres:16-alpine | Out-Null
}
for ($i = 0; $i -lt 40; $i++) {
    docker exec $name pg_isready -U edutrak -d edutrak_integration 2>$null | Out-Null
    if ($LASTEXITCODE -eq 0) { Write-Host 'PostgreSQL listo en 127.0.0.1:5545'; return }
    Start-Sleep -Seconds 2
}
throw 'PostgreSQL no respondió'
