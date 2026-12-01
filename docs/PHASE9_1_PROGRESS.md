# Fase 9.1 — Registro de avance (autenticación HTTP segura)

> Rama `feat/backend-http-auth`. Sin operaciones de escritura en Git por parte de Claude. Frontend solo lectura.
> Este archivo permite retomar el trabajo sin repetir bloques. Actualizar al cerrar cada bloque.

## Punto de continuación
**Fase 9.1 terminada, con el cierre posterior (APP_ENV estricto, tope 720 h, carreras refresh/logout) ya aplicado y validado; ver `PHASE9_1_VALIDATION_REPORT.md` §7.** Todos los bloques 9.1.1–9.1.7 completos; validación en `PHASE9_1_VALIDATION_REPORT.md`. No iniciar la Fase 9.2 (Angular) sin autorización. Pendiente solo: las operaciones de Git del usuario.

## 9.1.1 Auditoría y línea base — ☑ completo

### Repositorios
- Backend: rama `feat/backend-http-auth`, `HEAD` = `origin/master` = `11f2034` (PR #18, Fase 8 integrada), árbol limpio, sin merge/rebase/cherry-pick en curso, 0 commits propios por delante.
- Frontend: `master` `365ffb2`, limpio.
- Cambios de master desde `eb576de`: Fase 8 (#18) y cuatro commits de infraestructura (`infra/` Ansible/Terraform, `.github/workflows/infra-aws.yml`, `.gitignore`). El código Go de `internal/` coincide con el que quedó al final de la Fase 8 (solo difieren los archivos de la Fase 8).

### Línea base (antes de cambiar código)
| Comprobación | Resultado |
|---|---|
| `go version` | go1.27.1 windows/amd64 |
| `go vet ./...` / `go build ./...` | exit 0 / exit 0 |
| `go test ./... -count=1 -coverprofile` (PostgreSQL 16 desechable) | exit 0 · **782** pruebas con subpruebas · 782 pass · 0 fail · 0 skip · cobertura **44.3 %** |
| `go test ./... -race` | ver `PHASE9_1_VALIDATION_REPORT.md` |

### Hallazgos de la auditoría (comportamiento actual)
- Login → `{token_type, access_token, access_expires_at, refresh_token, refresh_expires_at, user}`. El refresh token viaja en el **cuerpo** de login/refresh; no hay cookies.
- Refresh token: 256 bits aleatorios (`crypto/rand`), en BD solo SHA-256 (`auth_sessions.refresh_token_hash`, único). No hay texto plano.
- Access token: JWT HS256 (`sub`, `sid`, `iss=edutrak`, `iat`, `exp`), 15 min. **No lleva roles**: `Authenticate` busca sesión y usuario en BD en cada petición (roles, `is_active` y `must_change_password` siempre vigentes; sesión revocada = access token muerto al instante).
- Rotación: `Refresh` revoca la sesión (`ROTATED`) con `UPDATE … WHERE revoked_at IS NULL` y crea una sesión nueva en la misma transacción; el perdedor de una carrera recibe 401. Reuso de un token `ROTATED` pasada la gracia (10 s) revoca todas las sesiones (`REUSE_DETECTED`) y audita; el resto de motivos → 401 simple.
- Expiración actual: `ExpiresAt = now + RefreshTokenTTL (168 h)` **en cada rotación** → sesión deslizante **sin tope absoluto**; `created_at` se reinicia en cada rotación (no hay forma de saber cuándo empezó realmente la cadena).
- Logout: exige access token vigente; revoca solo la sesión del `sid` del token (idempotente). Con access token vencido no se puede cerrar sesión.
- Cuenta desactivada: `Authenticate` y `Refresh` → 401. Cambio de contraseña: revoca las demás sesiones (`PASSWORD_CHANGED`), conserva la actual. Reset ADMIN: revoca todas, `must_change_password=true`. Cambio de roles: efecto inmediato (se leen de BD).
- `must_change_password`: `Authenticate` lo bloquea salvo me/logout/password; `Refresh` no lo evalúa y no puede saltarlo (el flag se comprueba en cada petición protegida).
- Rate limit de login en memoria (5 fallos cuenta+IP, 150 por IP, 15 min). Refresh no tiene rate limit propio.
- CORS: orígenes exactos, sin credenciales, `Allow-Headers: Authorization, Content-Type`. Sin CSRF (no hay credencial ambiental).
- `netx.ClientIP` solo confía en `X-Forwarded-For` desde `TRUSTED_PROXIES` (se recorre de derecha a izquierda). El backend no deduce HTTPS de cabeceras.
- Cabeceras globales: `Cache-Control: no-store` en todas las respuestas.
- Consumidores del refresh en cuerpo: `internal/app/*_test.go` (13 + 1 usos), `identity` tests, `api/openapi.yaml`, README, `docs/FRONTEND_INTEGRATION.md`. `cmd/seed` crea datos por servicio, no consume el endpoint. No hay clientes externos conocidos ni el frontend lo consume todavía.

### Decisiones de diseño (9.1.2–9.1.4)
1. **Vigencia absoluta**: requiere conservar el inicio de la cadena de sesiones → migración **0013** aditiva (`auth_sessions.absolute_expires_at`, rellenada con `expires_at` en filas existentes, para no extender ninguna sesión actual). Cada rotación hereda el valor del padre; `expires_at = min(now + RefreshTokenTTL, absolute_expires_at)`.
2. **Transporte**: el refresh token deja de existir en JSON (entrada y salida). Se elimina el modo por cuerpo (sin consumidores legítimos); no hay modo compatible → imposible pedir el token por parámetro.
3. **Cookie**: `__Secure-edutrak_refresh`, `HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/api/auth`, sin `Domain`, `Max-Age/Expires` = expiración efectiva de la sesión. Excepción local explícita `AUTH_COOKIE_INSECURE_DEV=true` (solo `APP_ENV=development`): nombre `edutrak_refresh`, sin `Secure`.
4. **CSRF** (login, refresh, logout): `Origin` obligatorio y exacto contra `AUTH_ALLOWED_ORIGINS`; `X-EduTrak-Client: web` obligatorio; `Origin: null`/ausente/ajeno → 403 sin efectos.
5. **Logout** por cookie, idempotente (204 siempre, borra cookie); ya no usa el Bearer.
6. **Refresh fallido no borra la cookie** (el perdedor de una carrera podría borrar la cookie recién rotada por el ganador).

## 9.1.2 Sesiones y expiración — ☑ código y pruebas unitarias
- `migrations/0013_session_absolute_expiry.sql` (aditiva; relleno `absolute_expires_at = expires_at`; NOT NULL; CHECK `absolute >= expires`).
- `domain.Session.AbsoluteExpiresAt` + `IsActive` (cero = vencida, falla cerrado); `Service`: `SessionAbsoluteTTL` (default 30 d), rotación hereda el límite, `expires = min(now+RefreshTTL, absolute)`, `AuthResult.SessionExpiresAt`; `Logout(ctx, refreshToken)`.
- Pruebas: `application/session_lifetime_test.go`, `domain_test.go`, `platform/database/migration0013_integration_test.go`.
## 9.1.3 Transporte HTTP mediante cookies — ☑
- `identity/adapters/http/cookie.go` (`CookieConfig`, `__Secure-edutrak_refresh`, modo dev explícito), `handler.go` (login/refresh/logout por cookie, DTO sin refresh_token, `WebConfig`).
- Pruebas: `adapters/http/web_auth_test.go`.
## 9.1.4 Seguridad web (CSRF, CORS, configuración) — ☑
- `platform/httpx/csrf.go` (`RequireWebOrigin`, cabecera `X-EduTrak-Client: web`), `CORSWithCredentials`, `config` (`SESSION_ABSOLUTE_TTL`, `AUTH_ALLOWED_ORIGINS`, `AUTH_COOKIE_INSECURE_DEV`; producción exige https y rechaza la excepción), `app.go` cableado.
- Pruebas: `httpx/csrf_test.go`, `config/auth_config_test.go`.
- `api/openapi.yaml` ya actualizado (login/refresh/logout, cookie, cabeceras, esquema AuthResult).
- Tests existentes adaptados al contrato autorizado: `service_test.go` (Logout por token), `handler_test.go` (NewHandler con WebConfig, logout fuera del gating Bearer), `app_integration_test.go` (cookie en vez de cuerpo; cabeceras CSRF automáticas), `config_test.go` (`AUTH_ALLOWED_ORIGINS` en validEnv), `schema_integration_test.go` (INSERT con `absolute_expires_at`), `domain_test.go`.
## 9.1.5 Pruebas — ☑
- `internal/app/phase9_auth_integration_test.go` (HTTP→PostgreSQL real): cookie y hash en reposo, rotación, tope absoluto, 12 refresh simultáneos (1 ganador), logout, CSRF completo sin efectos, CORS con credenciales, cuenta desactivada, roles, cambio obligatorio de contraseña, autorización con tokens refrescados. `httpx/accesslog_test.go` (sin credenciales en logs). Mutaciones temporales (IsActive sin tope, logout sin CSRF, rotación que reinicia el tope) detectadas y revertidas.
## 9.1.6 Contratos y documentación — ☑ (salvo `PHASE9_1_VALIDATION_REPORT.md`, que se escribe con los resultados de 9.1.7)
- Creados: `HTTP_AUTH_IMPLEMENTATION.md`, `ANGULAR_AUTH_INTEGRATION_GUIDE.md`. Actualizados: `README.md`, `api/openapi.yaml`, `docs/FRONTEND_INTEGRATION.md`, `docs/HTTP_AUTH_INTEGRATION_PLAN.md`, `.env.example`, `docker-compose.yml` (default CORS 4200 + `AUTH_ALLOWED_ORIGINS`).
- Corregido en OpenAPI un error previo: cuenta desactivada con contraseña correcta = 403 `account_inactive` (decía 401).
## 9.1.7 Validación integral — ☑
- 970 pruebas, 0 fallos, cobertura 45.18 % (antes 44.25 %); `-race` con la limitación de Windows conocida (paquete aparte OK); migrate x2 y seed demo x2 OK; docker build OK. Hallazgo corregido: `cmd/seed demo` necesitaba `Origin` + cabecera CSRF.
