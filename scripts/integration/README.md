# Entorno local de integración (Angular + Go + PostgreSQL)

Scripts **solo para desarrollo local** (todo ficticio). Guía completa, cuentas y pruebas: `docs/LOCAL_SETUP.md` del repositorio **EDUTRAK_FRONTEND**.

| Script | Qué hace |
|---|---|
| `env.sh` | Variables de integración (`source scripts/integration/env.sh`): `APP_ENV=development`, `AUTH_ALLOWED_ORIGINS` con el origen de Angular, red de asistencia de PRUEBAS explícita (`127.0.0.1/32`) y `TRUSTED_PROXIES` del proxy de `ng serve`. **No es configuración de producción.** |
| `db-up.sh` | PostgreSQL 16 en el contenedor `edutrak-integration-pg` con el volumen propio `edutrak_integration_pgdata` (puerto 127.0.0.1:5545). No toca otros contenedores ni volúmenes. |
| `db-reset.sh` | Borra **solo** ese contenedor, su volumen y `tmp/integration-evidence`. |
| `api.sh` | Compila `cmd/api`, `cmd/migrate` y `cmd/seed` en `tmp/`, aplica las migraciones (0001–0013) y ejecuta la API en `:8080`. |

Semilla: `./tmp/edutrak-seed` (ADMIN) y `./tmp/edutrak-seed demo` (datos académicos ficticios; se niega con `APP_ENV=production`).
