# Informe de validación — Fase 9.1 (autenticación HTTP segura, backend)

> Rama `feat/backend-http-auth` sobre `origin/master` `11f2034` (Fase 8 integrada, PR #18). Todos los resultados son de ejecuciones reales en este equipo; lo que no pudo ejecutarse o no se verificó se indica. **Claude no realizó operaciones de escritura en Git** y **el frontend permaneció intacto** (`master` `365ffb2`, árbol limpio). Contrato: [`HTTP_AUTH_IMPLEMENTATION.md`](HTTP_AUTH_IMPLEMENTATION.md); guía para Angular: [`ANGULAR_AUTH_INTEGRATION_GUIDE.md`](ANGULAR_AUTH_INTEGRATION_GUIDE.md).

## 1. Entorno
- Windows 11, Go 1.27.1 `windows/amd64`, Docker Desktop. PostgreSQL de pruebas: contenedor **desechable** `postgres:16-alpine` (sin volumen, `tmpfs`, `127.0.0.1:5544`, credenciales ficticias; el mismo motor y usuario que CI). Ninguna base real ni el volumen de `docker-compose.yml`. `TEST_DATABASE_URL` crea y borra un esquema por prueba. El contenedor se detuvo al terminar.
- Cambios de `master` desde el commit base de la Fase 8 (`eb576de`): la propia Fase 8 y cuatro commits de infraestructura (`infra/`, `.github/workflows/infra-aws.yml`, `.gitignore`); el código de `internal/` coincidía con el final de la Fase 8.

## 2. Línea base (antes de cambiar código) y resultado final

| Comprobación | Antes | Después |
|---|---|---|
| `go version` | go1.27.1 windows/amd64 | — |
| `go vet ./...` / `go build ./...` | exit 0 / exit 0 | exit 0 / exit 0 |
| `go test ./... -count=1 -coverprofile` (PostgreSQL real) | exit 0 · **782** pruebas (con subpruebas) · 782 pass · 0 fail · 0 skip | exit 0 · **999** pruebas · 999 pass · **0 fail · 0 skip** (tras el cierre de §7; 970 antes de él) |
| Cobertura de sentencias (calculada desde el perfil: cubiertas/total) | **44.25 %** (2548/5758) | **45.27 %** (2659/5874) |
| `go test ./... -race -count=1` | exit 1 (limitación de Windows, §6) · 26 paquetes `ok` | exit 1 (la misma limitación) · 26 paquetes `ok` · **0** `DATA RACE` |
| Paquete afectado, ejecutado aparte con `-race` | 43 pass, exit 0 | 43 pass, exit 0 |
| `gofmt` (archivos nuevos/modificados, sin los `\r` del checkout) | — | 25 archivos Go, 0 diferencias |
| `go mod tidy` | — | sin cambios en `go.mod`/`go.sum` (ninguna dependencia nueva) |
| `migrate` ×2 + `seed demo` ×2 sobre BD **nueva** (paso de CI) | — | `migrate` exit 0, la segunda sin aplicar nada (13 migraciones); `seed demo` exit 0, la segunda «demo data already present» |
| `docker build` (paso de CI) | — | exit 0 (la imagen temporal se eliminó) |
| `git diff --check` | — | exit 0 |
| OpenAPI | 76 operaciones | 76 operaciones; `TestOpenAPISpecIsValidAndMatchesTheRoutes` y las pruebas de contrato en verde |

Nota sobre la cobertura: `go tool cover -func` vuelve a asignar los bloques del perfil al código fuente **actual**, así que aplicado al perfil «antes» después de editar el código da una cifra distorsionada (43.4 %). Por eso las cifras de arriba se calculan directamente de los perfiles (`coverage-phase9-before.out` y `-after.out`, ignorados por Git). Las referencias históricas de la Fase 8 (782 pruebas, 44.3 %, 76 operaciones) coinciden con la línea base medida hoy.

Los comandos de GitHub Actions (`backend-ci.yml`) se reprodujeron todos salvo la ejecución en Linux: `gofmt`, `go mod tidy`, `vet`, `build`, pruebas con `-race` y cobertura, migraciones dos veces, `seed demo` dos veces y `docker build`. **No hay evidencia de que el CI de Linux haya pasado**; el comando entero con `-race` debería terminar en 0 allí.

## 3. Resultados por módulo (pruebas con subpruebas, sin `-race`)

| Módulo | Antes | Después | Nuevas | Fallidas |
|---|---:|---:|---:|---:|
| Identity | 133 | 226 | +93 | 0 |
| Academic | 110 | 110 | 0 | 0 |
| Attendance | 80 | 80 | 0 | 0 |
| Grades | 63 | 63 | 0 | 0 |
| Justifications | 76 | 76 | 0 | 0 |
| Tutoring | 35 | 35 | 0 | 0 |
| Analytics | 26 | 26 | 0 | 0 |
| Plataforma (config, database, httpx, netx) | 104 | 151 | +47 | 0 |
| Integración HTTP ↔ PostgreSQL (`internal/app`) | 155 | 203 | +48 | 0 |
| **Total** | **782** | **970** | **+188** | **0** |

**Regresión de los siete módulos:** ejecutadas íntegras, incluidos los recorridos de `e2e_journeys_integration_test.go`, el directorio y los periodos relevantes de la Fase 8 y los contratos OpenAPI, sin cambiar ninguna expectativa de Academic, Attendance, Grades, Justifications, Tutoring ni Analytics. Una prueba nueva comprueba que un access token **refrescado** concede exactamente los mismos permisos que uno de login (los cinco roles sobre `/api/users`, `/api/academic/terms/relevant` y `/api/admin/users`).

## 4. Pruebas nuevas

| Archivo | Capa | Qué comprueba |
|---|---|---|
| `identity/application/session_lifetime_test.go` | casos de uso | tope absoluto y ventana de inactividad separados; la rotación hereda el tope y no lo mueve; cadena de refrescos que termina en el tope; recorte de la ventana al tope; vencimiento por inactividad; tope vencido = 401 sin reuso ni cascada; sesión previa a la migración no se extiende; validación de duraciones; refresh revisa cuenta/roles/cambio obligatorio cada vez; cambio de contraseña y reset; **logout por token** (con access token vencido, sin cascada, idempotente, desconocido/vacío/revocado, solo la sesión propia, cuenta desactivada) |
| `identity/adapters/http/web_auth_test.go` | handler | atributos exactos de la cookie, JSON sin refresh token, modo local explícito, cookie solo-lectura en refresh (cuerpo/query/cabecera ignorados, nombre de cookie del otro modo ignorado), refresh fallido no toca la cookie, logout por cookie que siempre la borra con los mismos atributos y no usa Bearer, **matriz CSRF** (18 casos × 3 endpoints, sin efectos), lista de orígenes vacía, `me` no acepta la cookie |
| `identity/domain/domain_test.go` | dominio | `IsActive` con tope absoluto (falla cerrado si falta) |
| `platform/httpx/csrf_test.go`, `accesslog_test.go` | plataforma | reglas de `RequireWebOrigin`; CORS con credenciales solo para el origen autorizado, sin comodín, preflight con la cabecera; el log de acceso nunca registra cookies, `Authorization`, query ni cuerpo |
| `platform/config/auth_config_test.go` | configuración | valores por defecto (15 m / 168 h / 720 h), tope configurable y sus límites, `AUTH_ALLOWED_ORIGINS` (válidos, inválidos, por defecto solo en desarrollo), producción exige https y rechaza `AUTH_COOKIE_INSECURE_DEV`, la excepción solo existe con `APP_ENV=development` |
| `platform/database/migration0013_integration_test.go` | **PostgreSQL real** | actualiza una BD con sesiones (0012 → 0013): nada se pierde, ninguna sesión se extiende, columna obligatoria, `CHECK absolute >= expires`, idempotente |
| `app/phase9_auth_integration_test.go` | **HTTP → PostgreSQL** | cookie y hash en reposo; rotación, un solo sucesor y tope heredado; el token solo se lee de la cookie; tope absoluto (recorte, vencido, inactividad); **12 refresh simultáneos → exactamente 1 éxito y 11 × 401** sin sospecha de robo, reintento del perdedor con la cookie nueva, reintento con la cookie vieja dentro de la gracia; logout (access token inválido/ajeno, borrado de cookie, repetición, auditoría única, token rotado obsoleto sin cascada, usuario desactivado, cambio pendiente); CSRF completo sobre el stack sin cambiar sesiones; CORS con credenciales; cuenta desactivada; roles (varios roles) releídos en refresh; cambio obligatorio de contraseña no se salta con refresh; autorización de los 5 roles con tokens refrescados |

Pruebas existentes cuya expectativa cambió **por el contrato autorizado** (nada se eliminó ni se debilitó): `service_test.go` y `handler_test.go` (`Logout` por token; `NewHandler` recibe `WebConfig`; `logout` ya no está tras `Authenticate`), `app_integration_test.go` (refresh/logout por cookie, cabeceras CSRF añadidas por el ayudante y a las peticiones de login hechas a mano), `openapi_contract_integration_test.go` (`logout` deja de exigir Bearer: se añade a la lista de rutas no protegidas por Bearer con la explicación), `config_test.go` (`AUTH_ALLOWED_ORIGINS` en la configuración de producción válida), `schema_integration_test.go` (el `INSERT` directo incluye la columna nueva obligatoria), `domain_test.go` (una sesión sin tope absoluto se considera vencida) y `cmd/seed/demo.go` (el seed inicia sesión por la API real y ahora envía `Origin` y la cabecera; sin esto el paso `seed demo` de CI habría fallado con 403).

**Comprobación de que las pruebas detectan fallos** (mutaciones temporales, ya revertidas y verificadas byte a byte): (1) quitar el tope absoluto de `Session.IsActive` hizo fallar `TestSessionIsActive`; (2) sacar el logout de la protección CSRF hizo fallar `TestCSRFRejectionsHaveNoSideEffects` y `TestEmptyAllowListRefusesEverything`; (3) hacer que la rotación reinicie el tope hizo fallar `TestSessionLifetimes`.

## 5. Seguridad verificada
- **Refresh token:** nunca en JSON (entrada ni salida), solo en cookie `HttpOnly`/`Secure`/`SameSite=Strict`/`Path=/api/auth`/sin `Domain`; en BD solo el SHA-256 (probado que el valor crudo no se almacena); sin datos personales; cookie con el nombre `__Secure-` y borrada con los mismos atributos.
- **CSRF:** `Origin` ausente, `null`, repetido, ajeno, con sufijo/prefijo/subdominio/otro puerto/otro esquema/otra capitalización/barra final → 403; cabecera `X-EduTrak-Client` ausente, repetida o distinta de `web` → 403; rechazo sin leer cuerpo ni tocar sesiones (el número de sesiones no cambia tras cada ataque).
- **CORS:** sin `*`, origen reflejado solo si está configurado, credenciales solo para `AUTH_ALLOWED_ORIGINS`, preflight hostil 403, cabecera personalizada permitida solo en preflight válido.
- **Producción:** exige `AUTH_ALLOWED_ORIGINS` con `https`, rechaza `AUTH_COOKIE_INSECURE_DEV` (y en cualquier `APP_ENV` distinto de `development`), conserva las validaciones previas.
- **Datos sensibles:** el log de acceso no registra cookies, `Authorization`, query ni cuerpos (prueba); respuestas `Cache-Control: no-store`; el rate limit de login, la protección contra enumeración y el trato de `must_change_password` no cambiaron y siguen probados.
- **Autorización:** el access token sigue sin llevar roles; cada petición relee sesión, usuario y roles de la BD; los permisos de los siete módulos quedaron intactos.
- **Logout:** los access tokens de la sesión cerrada dejan de funcionar **al instante** (probado), no al expirar.

## 6. Limitaciones del entorno, pruebas no ejecutadas como se definen y pendientes
1. **`go test ./... -race` termina con exit 1 en este equipo, antes y después de los cambios**, únicamente por `internal/justifications/application`: Windows bloquea el `.exe` de pruebas recién generado (`open …\application.test.exe: Acceso denegado.`). Los 26 demás paquetes con pruebas pasan con `-race` y no se detectó ninguna carrera. Ese paquete se ejecutó con `-race` compilando el binario a otra ruta (`go test -c -race -o …`): PASS, 43 pruebas, exit 0. No se desactivó el detector. Sobre Linux CI no hay evidencia.
2. Las pruebas de concurrencia ejercitan el manejador completo en el mismo proceso contra PostgreSQL real (12 goroutines), no varios procesos del servidor; la atomicidad descansa en el `UPDATE … WHERE revoked_at IS NULL` dentro de la transacción.
3. No se probó con un navegador real ni contra el frontend (la Fase 9.2 no existe aún): el comportamiento de `__Secure-`, `SameSite=Strict` y las cookies `Secure` sobre `http://localhost` en cada navegador **no se verificó**; los atributos se comprueban en las cabeceras `Set-Cookie`.
4. No se midió rendimiento ni se probó con varias instancias (el límite de intentos de login sigue en memoria).
5. Respuesta perdida tras una rotación: el cliente debe iniciar sesión de nuevo (no se amplió la tolerancia de reuso). Detalle en `HTTP_AUTH_IMPLEMENTATION.md` §13.
6. Pendiente de despliegue: `TRUSTED_PROXIES` con NGINX, `AUTH_ALLOWED_ORIGINS` con el origen público `https`, `APP_ENV=production` exacto, `client_max_body_size` ≥ 52m (no se configuró NGINX ni AWS).

## 7. Cierre de la Fase 9.1 (verificación posterior al informe)

Cambios y verificaciones pedidas tras revisar el informe. Detalle técnico en `HTTP_AUTH_IMPLEMENTATION.md` §14.

| # | Hallazgo confirmado | Corrección | Verificación |
|---|---|---|---|
| 1 | `APP_ENV=Production`/`prod` no activaban los controles de producción | `APP_ENV` solo admite exactamente `development` o `production` (vacío = `development`); cualquier otro valor impide arrancar | 8 grupos de pruebas (`TestAppEnvIsStrict`): production, development, vacío/en blanco, `Production`, `PRODUCTION`, `prod`, `staging`, `test`…, un production mal escrito con ajustes inseguros no carga, `AUTH_COOKIE_INSECURE_DEV` solo con development. Comprobado con `go run`: `APP_ENV=Production` y `APP_ENV=prod` terminan con error de configuración |
| 2 | `SESSION_ABSOLUTE_TTL` admitía hasta 8760 h | Máximo **720 h** (`config.MaxSessionAbsoluteTTL`); valores menores permitidos si ≥ `REFRESH_TOKEN_TTL` | Pruebas: 720 h/336 h/168 h aceptados; 721 h y 8760 h rechazados. Las sesiones previas no se extienden (prueba de aplicación y migración 0013 con datos) |
| 3 | ¿Puede un JWT seguir autorizando tras el fin de la sesión? | **No hacía falta cambiar nada:** `Authenticate` consulta sesión y usuario en cada petición | Pruebas de límites exactos (1 s antes sí, en el instante no) para ventana de inactividad y tope absoluto; token emitido 2 min antes del fin; logout, rotación, cambio de contraseña, reset, detección de reuso, usuario desactivado y eliminado |
| 4 | **Logout concurrente con refresh dejaba una sesión viva** (el `UPDATE` del logout perdía la carrera y salía sin cerrar el sucesor) | El logout cierra el sucesor de una rotación hecha ≤ 10 s antes (la gracia existente; no hay ventana nueva), también cuando pierde la carrera. Además la rotación bloquea la fila del usuario (`FOR SHARE`) | 3 × 40 carreras con retardo escalonado (refresh primero en ~26 de 40): 0 sesiones vivas siempre; logout tras rotación con cookie vieja y nueva; logout repetido; refresh tras logout; cambio de contraseña vs refresh (40 carreras): 1 sesión viva (la que cambió la clave). La mutación «sin cierre del sucesor» es detectada. **El bloqueo `FOR SHARE` no se pudo demostrar necesario** (sin él las pruebas también pasan): es defensa por análisis |
| 5 | Respuestas sin caché, registros, cookies duplicadas | Sin cambios en caché/registros (ya correctos); cookies duplicadas: `refresh` = 401 sin elegir, `logout` procesa todas | `Cache-Control: no-store` en 10 variantes de respuesta (200/204/401/403/preflight); log de acceso sin credenciales; pruebas de cookies duplicadas |
| 6 | Infraestructura existente (solo lectura) | Sin modificar `infra/`; incompatibilidades documentadas (§14.5): falta `AUTH_ALLOWED_ORIGINS` (la API no arrancaría), no hay HTTPS ni mismo origen, orden de la migración 0013, límite de login por nodo, `client_max_body_size` | — |
| 7 | Limitación de tasa | Sin implementar (decisión): estrategia en §14.6 | — |

### Resultados finales del cierre
| Comprobación | Resultado |
|---|---|
| `gofmt` (archivos Go nuevos/modificados, sin ``) · `go vet ./...` · `go build ./...` | 0 diferencias · exit 0 · exit 0 |
| `go test ./... -count=1 -coverprofile` | exit 0 · **999** pruebas · 0 fallidas · 0 omitidas · cobertura **45.27 %** (2659/5874 sentencias; cálculo desde el perfil) |
| `go test ./... -race -count=1` | **exit 1** por la limitación conocida de Windows: `fork/exec …pplication.test.exe: Acceso denegado.` en `internal/justifications/application`; los otros **26** paquetes `ok`, **0** `DATA RACE` |
| Paquete anterior aparte con `-race` (binario compilado a otra ruta) | **43** pruebas pass, exit 0 |
| Pruebas PostgreSQL de autenticación, OpenAPI (rutas ↔ documento), configuración y migración 0013 | incluidas en la suite: en verde |
| `migrate` ×2 + `seed demo` ×2 en BD nueva | exit 0; la segunda de `migrate` no aplicó nada; la segunda de `seed demo`: «demo data already present» |
| `git diff --check` · `go mod tidy` | exit 0 · sin cambios en `go.mod`/`go.sum` |
No se repitió `docker build` (el `Dockerfile` y las dependencias no cambiaron desde la ejecución anterior que salió exit 0). **No hay evidencia de que el CI de Linux haya pasado.**

Módulos tras el cierre: Identity 226 → 240, Plataforma 151 → 159, HTTP↔PostgreSQL 203 → 210 (suma 999); Academic, Attendance, Grades, Justifications, Tutoring y Analytics sin cambios y en verde.
