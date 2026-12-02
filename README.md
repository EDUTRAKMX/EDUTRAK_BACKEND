# EDUTRAK — Backend

API REST en Go (monolito modular, arquitectura hexagonal) para seguimiento académico y tutorial.

> Parte del proyecto EDUTRAK ([organización](https://github.com/EDUTRAKMX) · [frontend Angular](https://github.com/EDUTRAKMX/EDUTRAK_FRONTEND)). Rama principal: `master`. Documentación académica, plan de pruebas, manual de usuario y matriz de cumplimiento en el repositorio [`.github`](https://github.com/EDUTRAKMX/.github) de la organización. Historial de cambios: [CHANGELOG.md](CHANGELOG.md).

## Estado real

| Área | Estado |
|---|---|
| Bootstrap (config, logging, HTTP, graceful shutdown, pgx, migraciones) | Implementado |
| Esquema PostgreSQL (29 tablas: 23 del diccionario + 6 de seguridad de la migración 0014) | Implementado (`migrations/`, 14 migraciones) |
| Identity (login, refresh, logout, me, cambio y reset de contraseña, alta de usuarios, RBAC) | Implementado |
| MFA TOTP (alta con QR, desafío en el login, códigos de respaldo, política por rol, reinicio por ADMIN) | Implementado y verificado con pruebas automatizadas (unitarias + PostgreSQL real) |
| Administración de sesiones (listar, cerrar una, cerrar las demás, identidad estable por dispositivo) | Implementado y verificado con pruebas automatizadas, incluida la carrera refresh/revocación |
| Recuperación de contraseña: correo (SMTP), SMS y llamada (Twilio), con teléfono verificado y pregunta secreta como complemento | Implementado; probado con servidores falsos. **Entrega real no verificada** (sin credenciales de proveedor) |
| Audit (escritura en `audit_logs`) | Solo registro; sin endpoints de consulta |
| Academic (catálogos, periodos, grupos, inscripciones, asignaciones docentes, horarios, inscripciones a materia, consultas por rol) | Implementado (`/api/academic/*`) |
| Grades (captura y corrección de calificaciones, consulta por alumno y por asignación docente) | Implementado (`/api/grades`, `/api/students/{id}/grades`, `/api/teaching-assignments/{id}/grades`) |
| Attendance (sesiones, QR dinámico con red institucional, captura manual, retardos, cierre, consultas) | Implementado (`/api/attendance/*`); NFC solo previsto como método |
| Justifications (solicitud con evidencias privadas, revisión Tutor → Profesor, JUSTIFIED atómico en Attendance, consultas) | Implementado (`/api/justifications/*`) |
| Tutoring (alumnos del tutor, resumen académico, seguimientos append-only, historial) | Implementado (`/api/tutoring/*`); sin pendientes/estados (el esquema no los tiene) |
| Plataforma (CORS por orígenes, cabeceras de seguridad, 404/405 en JSON, health/ready, Dockerfile, compose, CI) | Implementado. El estado de las ejecuciones previas del CI en GitHub no se pudo comprobar desde este entorno; los cambios de MFA/sesiones/recuperación **aún no** han pasado por CI en GitHub |
| OpenAPI (`api/openapi.yaml`, 95 operaciones) y guía de integración con el frontend | Implementado y validado por pruebas de contrato |
| Datos de demostración (`go run ./cmd/seed demo`) | Implementado (solo ficticios; se niega en producción) |
| Analytics (indicadores por alumno/grupo, resumen del director, alertas explicables con recálculo idempotente) | Implementado (`/api/analytics/*`); sin predicción ni puntaje de riesgo |

## Requisitos
Go 1.27.1 (versión declarada en `go.mod`), PostgreSQL 16 (o Docker).

## Arquitectura general
Monolito modular, un solo despliegue (`cmd/api`), PostgreSQL como única dependencia. Cada módulo (`identity`, `academic`, `grades`, `attendance`, `justifications`, `tutoring`, `analytics`, más `audit` solo de escritura) sigue `domain → application → ports ← adapters` (HTTP y PostgreSQL); `internal/app` es el único lugar que conoce las implementaciones concretas y `internal/platform/*` es infraestructura transversal (config, base de datos, HTTP común, red, logging, errores). La autorización (**rol + relación con el recurso**) vive en la capa `application` de cada módulo, nunca en el router, y se relee en cada llamada.

Cadena HTTP (de fuera hacia dentro): `Base` (request id, log de acceso, recuperación de pánicos) → `SecurityHeaders` → `CORS` → `JSONFallback` (404/405 en JSON) → rutas (cada una envuelta en `Authenticate`).

## Inicio rápido
```bash
cp .env.example .env                      # JWT_SECRET propio (>= 32 bytes); el resto sirve para desarrollo
docker compose up -d db                   # PostgreSQL de desarrollo en 127.0.0.1:5432
go run ./cmd/migrate                      # aplica migraciones (hacia adelante; repetirlo no hace nada)
go run ./cmd/seed                         # primer ADMIN (SEED_ADMIN_NUMBER / SEED_ADMIN_PASSWORD)
go run ./cmd/seed demo                    # (opcional) datos ficticios de demostración, ver más abajo
go run ./cmd/api                          # http://localhost:8080  (GET /healthz, GET /readyz)
```
Todo en contenedores (base + migraciones + API): `docker compose --profile app up --build` (API en `127.0.0.1:8080`; la clave JWT de desarrollo del compose es **solo para desarrollo**; con `APP_ENV=production` el arranque rechaza claves de ejemplo).

## Variables de entorno
Obligatorias: `DATABASE_URL`, `JWT_SECRET` (≥ 32 bytes). Todo lo demás tiene valor por defecto o es opcional; la referencia completa y comentada está en `.env.example`.

| Grupo | Variables |
|---|---|
| Servidor | `APP_ENV` (exactamente `development` o `production`; otro valor impide arrancar, vacío = `development`), `HTTP_PORT` (8080), `LOG_LEVEL` |
| CORS | `CORS_ALLOWED_ORIGINS`: orígenes exactos separados por coma (`https://app.universidad.edu`); vacío = sin cabeceras CORS; `*` se rechaza; en producción solo `https` (salvo `localhost`) |
| Autenticación web | `AUTH_ALLOWED_ORIGINS` (lista CSRF de login/refresh/logout; **obligatoria en producción y solo `https`**; en desarrollo por defecto `http://localhost:4200`), `SESSION_ABSOLUTE_TTL` (720h = 30 días: valor por defecto **y máximo**; admite valores menores, nunca por debajo de `REFRESH_TOKEN_TTL`), `AUTH_COOKIE_INSECURE_DEV` (solo `APP_ENV=development`: cookie sin `Secure` para http local; se rechaza en cualquier otro entorno) |
| Sesiones | `ACCESS_TOKEN_TTL` (15m), `REFRESH_TOKEN_TTL` (168h, ventana de inactividad), `LOGIN_MAX_FAILURES_PER_ACCOUNT` (5), `LOGIN_MAX_FAILURES_PER_IP` (150), `LOGIN_RATE_WINDOW` (15m) |
| Asistencia | `QR_TOKEN_TTL` (30s, 5s–5m), `ALLOWED_NETWORKS`, `TRUSTED_PROXIES`, `ATTENDANCE_ALLOW_ANY_NETWORK` (solo dev), `ATTENDANCE_LATE_AFTER_MINUTES` (15), `ATTENDANCE_LATES_PER_ABSENCE` (3), `INSTITUTION_TIMEZONE` (`America/Mexico_City`) |
| Justificantes | `STORAGE_DIR`, `MAX_EVIDENCE_MB` (≤ 10), `JUSTIFICATION_EVIDENCE_REQUIRED` |
| Analytics | `ANALYTICS_ABSENCES_THRESHOLD` (3), `ANALYTICS_TREND_WINDOW` (5), `ANALYTICS_TREND_DROP_POINTS` (20): **propuestas técnicas del MVP**, no reglas institucionales |
| Seeds | `SEED_ADMIN_NUMBER`, `SEED_ADMIN_PASSWORD`, `DEMO_PASSWORD` (opcional) |
| MFA y recuperación | `DATA_ENCRYPTION_KEY` (Base64 de 32 bytes; **obligatoria en producción**; vacía en desarrollo = MFA y recuperación apagados), `MFA_REQUIRED_ROLES` (p. ej. `DIRECTOR,ADMIN`), `MFA_CHALLENGE_TTL` (5m, máx. 15m), `SMTP_HOST/PORT/USERNAME/PASSWORD/FROM/TLS`, `TWILIO_ACCOUNT_SID/AUTH_USER/AUTH_TOKEN/FROM/MESSAGING_SERVICE_SID`, `RECOVERY_MAX_REQUESTS_PER_ACCOUNT` (5), `RECOVERY_MAX_REQUESTS_PER_IP` (100), `RECOVERY_RATE_WINDOW` (1h), `RECOVERY_DEV_CONSOLE` (solo desarrollo: imprime los códigos en el log; se rechaza en producción) |
| Pruebas | `TEST_DATABASE_URL` |

**`ALLOWED_NETWORKS` (red institucional del QR).** Es una lista de CIDR/IP que *el backend ve* como origen de la petición. Cómo fijarla: (1) pide a Redes la(s) IP(s) **públicas de salida (NAT)** del campus si la API está en Internet, o el rango interno si la API está dentro de la red; (2) si hay un proxy inverso delante, ponlo en `TRUSTED_PROXIES` para que se lea `X-Forwarded-For` solo de él; (3) verifica con un celular en el Wi-Fi del campus y otro con datos móviles. Vacío = **nadie** puede hacer check-in (nunca "cualquier red"); `APP_ENV=production` no arranca sin rangos, con `/0` o con `ATTENDANCE_ALLOW_ANY_NETWORK`. `192.0.2.0/24` del ejemplo es un rango de documentación, no institucional.

## Entornos
| | Desarrollo | Pruebas | Producción |
|---|---|---|---|
| Base | `docker compose up -d db` (`127.0.0.1:5432`, volumen `edutrak_pg`) | `docker compose up -d db-test` (`127.0.0.1:5433`, **tmpfs**: se pierde al apagar) | PostgreSQL administrado/propio; **no** se despliega con este compose |
| Credenciales | ficticias del compose | ficticias | reales, fuera del repositorio; el arranque rechaza `edutrak_dev_password`/`edutrak_ci_password` y claves JWT de ejemplo |
| `ATTENDANCE_ALLOW_ANY_NETWORK` | permitido | permitido | prohibido (no arranca) |
| Datos demo | `seed demo` | no aplica (cada prueba crea su esquema aislado) | `seed demo` **se niega** si `APP_ENV=production` |
| `STORAGE_DIR` | `./data/evidence` | directorio temporal | ruta absoluta explícita, fuera de cualquier carpeta pública, con respaldo |

Los puertos de las bases se publican solo en `127.0.0.1`. En producción: PostgreSQL en red privada (no expuesto a Internet), TLS hacia la base (`sslmode=require` o superior) y la API detrás de un proxy TLS. La imagen (`Dockerfile`) corre como usuario no root, trae `api`, `migrate` y `seed`, y define `HEALTHCHECK` sobre `/healthz`.

**Laboratorio en AWS (Práctica 3):** `infra/` crea con Terraform + Ansible, desde el workflow `infra-aws-practica3`, un bastión SSH, un balanceador NGINX, dos nodos con esta API y PostgreSQL, con hardening de SSH y PAM (llave RSA 4096 + contraseña + TOTP). Ver [infra/README.md](infra/README.md).

## Migraciones
`migrations/0001…0014`, solo hacia adelante, aplicadas por `go run ./cmd/migrate` (o `docker compose --profile app up`, que lo ejecuta antes de la API). Cada archivo se aplica en una transacción y se registra; ejecutar el comando de nuevo no hace nada. **Nunca se editan migraciones ya aplicadas**: un cambio de esquema es una migración nueva. Las pruebas `internal/platform/database/schema_integration_test.go` cubren BD vacía y *upgrade* con datos previos (0007–0014). La `0014` añade `auth_sessions.family_id`, las tablas `user_mfa`, `mfa_backup_codes`, `mfa_challenges`, `user_phones`, `user_secret_questions`, `password_recovery_requests` y amplía los motivos de revocación; está probada en BD vacía y como *upgrade* con sesiones previas (`migration0014_integration_test.go`).

## Datos de demostración
`go run ./cmd/seed demo` crea, **a través de la API real** (con todas sus reglas y auditoría) y solo con datos ficticios: 1 Director, 2 Tutores, 2 Profesores, 6 Alumnos, 2 materias con 4 unidades, un periodo activo con los grupos 2A (5 alumnos) y 2B (1), calificaciones (incluidas NA), 10 sesiones de asistencia cerradas con ausencias, retardos y una caída de asistencia, un justificante aprobado de punta a punta y otro pendiente, 2 seguimientos tutoriales y las alertas de Analytics ya recalculadas. Cuentas: `90000001` Director · `91000001`/`91000002` Tutores · `92000001`/`92000002` Profesores · `93000001`–`93000006` Alumnos; contraseña `demo-passphrase-2026` o la de `DEMO_PASSWORD` (ficticia; cámbiala si la demo es visible desde fuera). Es **idempotente y no destructiva**: si ya existe responde "nothing to do" y solo agrega, nunca borra. Para reiniciar la demo local el único camino es descartar la base de desarrollo **explícitamente** (`docker compose down -v` borra el volumen `edutrak_pg`; no lo ejecutes si ahí hay datos que quieras conservar) y repetir migrate + seed. El QR de asistencia no está en la demo porque exige la red institucional: con `ATTENDANCE_ALLOW_ANY_NETWORK=true` (solo dev) puede probarse a mano.

## Pruebas
```bash
gofmt -l . ; go vet ./... ; go build ./...
docker compose up -d db-test
export TEST_DATABASE_URL="postgres://edutrak:edutrak_dev_password@localhost:5433/edutrak_test?sslmode=disable"
go test ./... -race -count=1 -timeout 25m            # ~6 min con PostgreSQL; sin TEST_DATABASE_URL las de integración se omiten (NO cuenta como PASS)
go test ./... -coverprofile=coverage.out && go tool cover -func=coverage.out | tail -1
```
Cada prueba de integración usa un esquema aislado. Recorridos entre módulos: `internal/app/e2e_journeys_integration_test.go` (Academic→Grades→Analytics, QR→cierre→Analytics, justificante→JUSTIFIED→alertas, cambio de tutor en todos los módulos). **Contrato:** `internal/app/openapi_contract_integration_test.go` valida `api/openapi.yaml` (documento válido, cada ruta del código documentada y viceversa, toda ruta no pública responde 401 sin token válido y respuestas reales de los siete módulos conformes a los esquemas).

## Autenticación multifactor (MFA)
TOTP (RFC 6238: HMAC-SHA1, 6 dígitos, paso de 30 s) compatible con Google/Microsoft Authenticator, implementado con la biblioteca estándar (sin dependencia nueva; verificado con los vectores del RFC).
- **Alta:** sesión + contraseña (`POST /api/auth/mfa/enroll`) → secreto Base32 y URI `otpauth://` (el frontend dibuja el QR). El MFA **no** se activa hasta confirmar un código válido (`/mfa/confirm`), que entrega 10 **códigos de respaldo** (80 bits, un solo uso, solo su hash en BD) y **cierra las demás sesiones** (se abrieron sin segundo factor). Un autenticador activo no se reemplaza en silencio: hay que desactivarlo antes (contraseña + código).
- **Login:** tras la contraseña, si hay MFA se devuelve `{mfa_required, challenge_token}` **sin token ni cookie**. El desafío vive 5 min, es de un solo uso, admite 5 códigos erróneos y los fallos cuentan también en un limitador por cuenta (429), de modo que repetir el paso de contraseña no da más intentos. Un código TOTP se acepta una sola vez (`user_mfa.last_used_step`, actualización atómica) y la tolerancia es el paso actual ±1 (±30 s).
- **Almacenamiento:** el secreto TOTP se guarda cifrado con AES-256-GCM (clave `DATA_ENCRYPTION_KEY`, fuera del repositorio y de la base); no se puede *hashear* porque el servidor debe recalcular el código. Perder la clave inutiliza todos los autenticadores.
- **Política:** `MFA_REQUIRED_ROLES` (vacía por defecto; recomendado en producción `DIRECTOR,ADMIN`). Un usuario de un rol obligado sin MFA recibe 403 `mfa_setup_required` en todo salvo `me`, `password`, `security` y el alta. Esos roles no pueden desactivar el MFA.
- **Rutas alternativas:** `refresh` solo rota sesiones que ya pasaron el segundo factor; el cambio y la recuperación de contraseña **no** desactivan el MFA (el siguiente login lo vuelve a pedir); desactivar o reiniciar el MFA cierra sesiones.
- **Autenticador perdido:** código de respaldo; si no hay, un ADMIN verifica a la persona **fuera de banda** y llama a `DELETE /api/admin/users/{id}/mfa`.
- **Límite conocido:** quien robe la contraseña de una cuenta que **aún no** enroló MFA podría enrolar su propio autenticador. Mitigaciones: el alta exige contraseña y queda auditada, la política por rol fuerza el alta en la primera sesión de las cuentas sensibles, y las cuentas nuevas o reiniciadas por ADMIN entran con contraseña temporal y cambio obligatorio.

## Administración de sesiones
Cada rotación de refresh crea una fila nueva en `auth_sessions`; `family_id` (migración 0014) es el id de la primera fila de la cadena y se copia a cada sucesora: es la **identidad estable** de un dispositivo. `GET /api/auth/sessions` devuelve una entrada por dispositivo (id estable, `current`, inicio, última rotación, caducidad absoluta, navegador/SO/tipo tomados del `User-Agent` y la red `/24` o `/48` de la IP; nunca tokens, hashes, IP completa ni geolocalización). Cerrar un dispositivo (`DELETE /api/auth/sessions/{id}`) o todos los demás bloquea primero la fila del usuario (`FOR UPDATE`), el mismo orden que usa el refresh (`FOR SHARE`), así que un refresh concurrente o termina antes (y su sucesora también se revoca) o falla. Un id ajeno o inexistente da 404; la sesión actual da 422 (se usa logout). La prueba `TestSecurityRevokeRacingRefreshAlwaysCloses` repite 15 rondas de carrera contra PostgreSQL.

## Recuperación de contraseña
Puertos y adaptadores: `ports.CodeSender` con tres adaptadores en `internal/identity/adapters/delivery` (SMTP con TLS obligatorio, Twilio SMS, Twilio voz con TwiML en línea) más un adaptador de consola **solo para desarrollo**.

| Método | Implementado | Verificado con pruebas automatizadas | Verificado con proveedor real |
|---|---|---|---|
| Correo institucional (SMTP) | Sí | Sí (servidor SMTP falso + flujo completo en PostgreSQL con adaptador de consola) | **No** (falta relay y credenciales) |
| SMS (Twilio) | Sí | Sí (servidor Twilio falso: ruta, Basic auth, formulario) | **No** (falta cuenta de Twilio) |
| Llamada (Twilio) | Sí | Sí (ídem; TwiML en línea) | **No** |
| Pregunta secreta | Sí, **solo como complemento** | Sí | No aplica |

Flujo: `request` (matrícula o correo institucional + método) → `verify` (código de 8 dígitos, 10 min, 5 intentos, un uso) → `reset` (token de un uso, 10 min; revoca **todas** las sesiones, consume las demás solicitudes y conserva el MFA). Las respuestas no dependen de que la cuenta exista (el envío ocurre en segundo plano), los límites por IP y por cuenta se aplican exista o no la cuenta, los códigos se guardan con HMAC con clave y una solicitud nueva invalida la anterior. SMS y llamada solo usan un teléfono **verificado antes** desde una sesión autenticada (`PUT /api/auth/phone` + código por SMS); nunca un número recibido en la petición anónima. Los métodos no configurados no se ofrecen (`GET /api/auth/recovery/methods`). **Decisión de seguridad:** la pregunta secreta nunca recupera una cuenta por sí sola; si la cuenta tiene una, su respuesta (hash Argon2id, catálogo fijo de preguntas no públicas) se exige *además* del código entregado. Si la evaluación académica exige cuatro métodos independientes, esa diferencia está documentada y pendiente de aceptación académica. Contrato de Twilio usado: `POST /2010-04-01/Accounts/{sid}/Messages.json` y `/Calls.json` (formulario, Basic auth); el código de éxito y el cuerpo de error no se confirmaron con la documentación oficial, por eso el adaptador acepta cualquier 2xx y solo reporta el código numérico del proveedor.

## Requisitos de producción (resumen para despliegue)
Con `APP_ENV=production` el arranque **falla** sin: `DATA_ENCRYPTION_KEY`, `AUTH_ALLOWED_ORIGINS` (https), `ALLOWED_NETWORKS`, `STORAGE_DIR` absoluto y secretos reales. Para activar los canales: `SMTP_*` y/o `TWILIO_*` (el canal sin credenciales simplemente no se ofrece). `RECOVERY_DEV_CONSOLE` y `SMTP_TLS=none` se rechazan. Detalle y lista de verificación en el repositorio de la organización (`docs/PRODUCTION_DEPLOYMENT_REQUIREMENTS.md`). Con más de una instancia, los limitadores en memoria no se comparten (limitación documentada).

## Cobertura medida
Medida en esta etapa con `go test ./... -coverprofile` contra PostgreSQL real (sin `-race`): **48.3 %** de sentencias en total (cobertura histórica anterior: 45.27 %). Por paquete de identity: aplicación 76.3 %, dominio 81.6 %, seguridad 88.2 %, entrega 82.2 %, HTTP 65.3 %. Las pruebas de integración viven en `internal/app` y no suman a la cobertura del adaptador PostgreSQL de identity (30.5 %). Cantidad de pruebas no equivale a cobertura; no hay un umbral oficial.

## Seguridad HTTP
- Cabeceras en toda respuesta: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`, `Cache-Control: no-store` (las respuestas llevan tokens o datos académicos) y `X-Request-Id`. HSTS lo pone el proxy TLS.
- CORS por orígenes exactos (`CORS_ALLOWED_ORIGINS`); las credenciales (cookies) solo se conceden a los orígenes de `AUTH_ALLOWED_ORIGINS`; preflight respondido por el middleware. La API se autoriza con `Authorization: Bearer`; la **única** cookie es el refresh token (`__Secure-edutrak_refresh`, `HttpOnly; Secure; SameSite=Strict; Path=/api/auth`, sin `Domain`), que solo leen `refresh` y `logout`, protegidos contra CSRF (Origin exacto + cabecera `X-EduTrak-Client: web`). Detalle en [`docs/HTTP_AUTH_IMPLEMENTATION.md`](docs/HTTP_AUTH_IMPLEMENTATION.md).
- Cuerpos JSON: `Content-Type: application/json` (otro → 415; ausente = JSON), máx. 1 MiB (413), campos desconocidos → 400. Evidencias: multipart en streaming con tope de lectura, 2 min de plazo de lectura **solo** en esa ruta (el resto: 15 s) para conexiones móviles lentas.
- Servidor: `ReadHeaderTimeout` 5 s, `ReadTimeout` 15 s, `WriteTimeout` 30 s, `IdleTimeout` 60 s, cabeceras ≤ 64 KiB, cierre ordenado al recibir SIGTERM (15 s).
- Rutas inexistentes (404) y métodos incorrectos (405) responden el mismo JSON de error; los errores 500 no incluyen detalle (solo el log, con `request_id`).
- JWT HS256 con algoritmo fijado y expiración obligatoria; el rol se lee de BD en cada petición; SQL siempre parametrizado; los ids de ruta no UUID dan 404; ADMIN no obtiene expedientes académicos.

## OpenAPI
`api/openapi.yaml` (OpenAPI 3.0.3) documenta las 95 operaciones públicas (rutas, rol requerido, parámetros, cuerpos, `multipart/form-data` de evidencias, errores, ejemplos) y el esquema Bearer. Se valida sola en cada `go test` (ver Pruebas); para verlo en un visor: `npx @redocly/cli preview-docs api/openapi.yaml` (opcional, no es dependencia del proyecto). No hay endpoint que lo sirva. La guía de consumo desde el frontend está en [`docs/FRONTEND_INTEGRATION.md`](docs/FRONTEND_INTEGRATION.md).

## Operación
- **Iniciar:** `go run ./cmd/api` o `docker compose --profile app up -d`. **Detener:** `Ctrl+C`/SIGTERM (cierre ordenado) o `docker compose --profile app down` (sin `-v`, conserva datos).
- **Liveness** `GET /healthz` → `{"status":"ok"}` (el proceso responde). **Readiness** `GET /readyz` → 200 `{"status":"ready"}` o 503 `{"status":"unavailable"}` si PostgreSQL no contesta en 2 s; ninguno expone detalles internos.
- **Diagnóstico:** el log (JSON en producción) trae una línea por petición (método, ruta sin query, estado, duración, `request_id`); el cliente recibe `X-Request-Id` y el mismo id en el cuerpo de error, así que un 500 se localiza buscando ese id. Nunca se registran contraseñas, tokens, QR, evidencias ni notas de tutoría. Arranque que falla: el mensaje enumera todas las variables inválidas.
- **Respaldo:** base de datos **y** `STORAGE_DIR` juntos (los metadatos de evidencias están en la base y los archivos en el disco).

## Pendientes institucionales (no inventados)
Rangos reales de `ALLOWED_NETWORKS`/NAT; umbrales oficiales de alertas; plazo para solicitar justificantes y si el retardo se justifica; evidencia obligatoria; quién puede corregir calificaciones además del profesor; ventana para corregir asistencia cerrada; promedio/calificación final; campos estructurados de seguimiento (acuerdos, próxima revisión); alcance del DIRECTOR por carrera; zona horaria institucional definitiva.

## Endpoints
Salud: `GET /healthz`, `GET /readyz`.

| Método | Ruta | Acceso |
|---|---|---|
| POST | `/api/auth/login` | público + CSRF (Origin y `X-EduTrak-Client`); responde el access token en JSON y fija la cookie de refresh |
| POST | `/api/auth/refresh` | cookie de refresh (rota) + CSRF |
| POST | `/api/auth/logout` | cookie de refresh + CSRF (idempotente, 204; funciona con el access token vencido) |
| GET | `/api/auth/me` | autenticado |
| PATCH | `/api/auth/password` | autenticado (requiere contraseña actual) |
| GET | `/api/users[?role=&status=&q=&limit=&offset=]` | DIRECTOR (directorio académico paginado: docentes, tutores y alumnos; sin correo ni datos de seguridad) |
| POST | `/api/admin/users` | ADMIN |
| PUT | `/api/admin/users/{id}/password` | ADMIN (contraseña temporal; revoca sesiones y fuerza cambio) |
| DELETE | `/api/admin/users/{id}/mfa` | ADMIN (autenticador perdido sin códigos de respaldo: quita el MFA y revoca todas las sesiones) |
| POST | `/api/auth/mfa/verify` | público + CSRF: segundo paso del login (desafío + código) |
| GET | `/api/auth/security` | autenticado (resumen de MFA, teléfono, pregunta y métodos; sin secretos) |
| POST | `/api/auth/mfa/enroll` · `/confirm` · `/disable` · `/backup-codes` | autenticado; requieren contraseña (y código para desactivar/regenerar) |
| GET · DELETE | `/api/auth/sessions` | autenticado (listar sesiones activas · cerrar todas las demás) |
| DELETE | `/api/auth/sessions/{id}` | autenticado (cierra un dispositivo; un id ajeno da 404) |
| PUT · POST | `/api/auth/phone` · `/phone/verify` · `/phone/remove` | autenticado (teléfono de recuperación verificado por SMS) |
| PUT · POST | `/api/auth/secret-question` · `/secret-question/remove` | autenticado (complemento de la recuperación) |
| GET | `/api/auth/recovery/methods` | público (solo configuración del despliegue) |
| POST | `/api/auth/recovery/request` · `/verify` · `/reset` | públicos + CSRF; respuestas genéricas, con límite de intentos |

### Academic (`/api/academic`)
Todas las rutas exigen `Authorization: Bearer <access_token>` (401 si falta o es inválido). La **autorización real** (rol + relación con el recurso) la deciden los casos de uso a partir de la identidad autenticada; ningún id de profesor, tutor o alumno enviado por el cliente sustituye al del token. Un `ADMIN` administra cuentas pero **no** accede a grupos, horarios ni inscripciones (403). Un recurso inexistente (o un id que no es UUID) responde 404; uno existente pero ajeno, 403. Las listas responden `{"data":[...]}`. Las rutas de abajo son relativas a `/api/academic`.

| Método | Ruta | Acceso |
|---|---|---|
| GET | `/careers`, `/careers/{id}`, `/careers/{id}/curriculum[?level=n]` | cualquier usuario autenticado (catálogo institucional) |
| POST | `/careers`, `/careers/{id}/curriculum` | DIRECTOR |
| GET | `/subjects`, `/subjects/{id}`, `/subjects/{id}/units` | cualquier usuario autenticado |
| POST | `/subjects`, `/subjects/{id}/units` | DIRECTOR |
| GET | `/terms`, `/terms/{id}` | DIRECTOR |
| GET | `/terms/relevant[?status=]` | DIRECTOR: todos · TEACHER/TUTOR/STUDENT: solo los periodos de sus propios grupos (solo lectura; sin relaciones = lista vacía; varios periodos activos posibles) |
| POST | `/terms`, `/terms/{id}/activate`, `/terms/{id}/close` | DIRECTOR |
| GET | `/groups[?academic_term_id=]` | DIRECTOR: todos · TEACHER: donde tiene asignación · TUTOR: donde es tutor · STUDENT: donde está inscrito (activo) |
| POST | `/groups` | DIRECTOR |
| GET | `/groups/{id}` | DIRECTOR, tutor del grupo, profesor con asignación en él, alumno inscrito |
| PUT | `/groups/{id}/tutor` (`{"tutor_id": "uuid"}` o `null` para quitarlo) | DIRECTOR |
| GET | `/groups/{id}/enrollments` | DIRECTOR y tutor de ese grupo |
| POST | `/groups/{id}/enrollments` | DIRECTOR |
| GET | `/groups/{id}/teaching-assignments` | quien puede ver el grupo (cada rol ve solo sus asignaciones) |
| POST | `/groups/{id}/teaching-assignments` | DIRECTOR |
| GET | `/teaching-assignments[?group_id=]` | acotado por relación (DIRECTOR todas; profesor las suyas; tutor las de sus grupos; alumno aquellas donde tiene inscripción a materia); filtrar por un grupo ajeno da 403 |
| GET | `/teaching-assignments/{id}` | DIRECTOR, su profesor, tutor del grupo, alumno inscrito a la materia |
| PUT | `/teaching-assignments/{id}/teacher` | DIRECTOR |
| GET | `/teaching-assignments/{id}/students` | DIRECTOR y el profesor de esa asignación |
| GET / POST | `/teaching-assignments/{id}/schedules` | GET: como la asignación · POST: DIRECTOR |
| POST | `/teaching-assignments/{id}/subject-enrollments` (sin cuerpo) | DIRECTOR; inscribe a todo el grupo, idempotente, responde `{"created": n}` |
| GET | `/schedules[?group_id=]` | horario propio según rol (DIRECTOR todos) |
| GET | `/subject-enrollments[?teaching_assignment_id=&student_id=]` | DIRECTOR: todas (con filtros) · TEACHER: las de sus asignaciones · STUDENT: solo las propias (un `student_id` ajeno se ignora) |
| POST | `/subject-enrollments` | DIRECTOR |

Ejemplos (valores ficticios):
```http
POST /api/academic/terms
{"name":"2026-1","start_date":"2026-01-05","end_date":"2026-04-30"}
-> 201 {"id":"…","name":"2026-1","start_date":"2026-01-05","end_date":"2026-04-30","status":"draft"}

POST /api/academic/groups
{"academic_term_id":"…","career_id":"…","code":"2A","level":2,"tutor_id":"…"}
-> 201 {"id":"…","academic_term_id":"…","academic_term_name":"2026-1","career_id":"…","career_code":"TIC",
        "career_name":"…","tutor_id":"…","code":"2A","level":2}

POST /api/academic/groups/{id}/teaching-assignments
{"subject_id":"…","teacher_id":"…"}
-> 201 {"id":"…","group_id":"…","group_code":"2A","subject_id":"…","subject_code":"MAT1","subject_name":"…",
        "teacher_id":"…","teacher_name":"Nombre Apellido"}

POST /api/academic/teaching-assignments/{id}/schedules
{"day_of_week":1,"start_time":"08:00","end_time":"10:00","classroom":"Aula 3"}
-> 201 {"id":"…","teaching_assignment_id":"…","day_of_week":1,"start_time":"08:00","end_time":"10:00","classroom":"Aula 3"}

POST /api/academic/subject-enrollments
{"student_id":"…","teaching_assignment_id":"…","attempt_number":1}      # attempt_number es opcional
-> 201 {"id":"…","student_id":"…","teaching_assignment_id":"…","attempt_number":1,"status":"ACTIVE","student":{…}}
```
Errores propios: 409 `term_closed`, `invalid_term_transition`, `group_code_taken`, `already_enrolled`, `teaching_assignment_exists`, `schedule_overlap`, `subject_enrollment_exists`, `career_inactive`…; 422 `invalid_dates`, `invalid_level`, `invalid_tutor` / `invalid_teacher` / `invalid_student`, `subject_not_in_curriculum`, `student_not_in_group`, `invalid_attempt_number`, `invalid_day_of_week`, `invalid_time_range`… Una referencia inexistente dentro del cuerpo (p. ej. `career_id`) es **422** (`career_not_found`…), no 404.

**Reglas de Academic**
- Periodo: `draft → active → closed` (sin otras transiciones; `closed` es final). No se exige un único periodo `active`. Nombre único; `start_date < end_date`.
- En un periodo `closed` no se crean ni modifican grupos, tutor, inscripciones, asignaciones, horarios ni inscripciones a materia (409 `term_closed`); la lectura sigue disponible. El periodo se bloquea (`FOR SHARE`) durante cada escritura dependiente, así un cierre concurrente no puede colarse.
- Grupo: `level > 0`, carrera activa, periodo no cerrado, código único por periodo (se guarda en mayúsculas), tutor opcional con rol `TUTOR` activo.
- Asignación docente: materia activa **presente en el plan de la carrera del grupo en el nivel del grupo** (`curriculum_subjects`); profesor con rol `TEACHER` activo; una materia por grupo.
- Horario: `day_of_week` 1–7, formato `HH:MM`, `start_time < end_time`; no se solapan dos franjas de la misma asignación el mismo día.
- Inscripción al grupo: alumno con rol `STUDENT` activo; única por (alumno, grupo).
- Inscripción a materia: el alumno debe tener inscripción activa en el grupo de la asignación; una por (alumno, asignación). `attempt_number` es opcional y, si se envía, debe ser el siguiente intento del alumno en esa materia (1 la primera vez; 2 si ya la cursó en otra asignación, etc.). Es el registro del que colgarán Grades y Attendance.
- Auditoría (`audit_logs`, solo ids, misma transacción que el cambio): `academic.term_created/activated/closed`, `group_created`, `group_tutor_changed`, `student_enrolled`, `teaching_assignment_created`, `teacher_changed`, `subject_enrollment_created`, `subject_enrollments_bulk_created`.

**Decisiones abiertas / propuestas de Academic (no oficiales; confirmar)**
- Alta de catálogos (carreras, materias, unidades, plan) por el DIRECTOR: propuesta para poder poblar el sistema. No hay edición ni baja de catálogos todavía.
- No se impide que un alumno esté en dos grupos del mismo periodo, ni solapes de horario entre asignaciones distintas (mismo profesor o mismo grupo): no están confirmados.
- El intento consecutivo por alumno+materia y los estados `ACTIVE/WITHDRAWN` de `enrollments` y `subject_enrollments` son una propuesta (el diccionario no lista los valores). No existe aún endpoint para dar de baja una inscripción.
- `subject_enrollments` ya no guarda `enrollment_id` (el diccionario enlaza alumno ↔ asignación; migración `0007`); la pertenencia al grupo se valida al crear. `subject_enrollments.created_at` se conserva como extensión documentada del diccionario (auditoría de cuándo se inscribió). Repetir `POST /subject-enrollments` (con o sin `attempt_number`) responde 409 `subject_enrollment_exists` y nunca crea otro intento; un segundo intento legítimo solo puede ser en otra asignación de la misma materia (otro periodo). La inscripción masiva es idempotente.
- Sin paginación: los listados devuelven todo lo visible para el rol.

### Grades
Todas las rutas exigen `Authorization: Bearer <access_token>`. La identidad del profesor sale **solo** del token; un `teacher_id` / `recorded_by` en el cuerpo se rechaza (400, campo desconocido). Las listas y detalles respetan **rol + relación con el recurso**; un `ADMIN` no obtiene expedientes por serlo (403).

| Método | Ruta | Acceso |
|---|---|---|
| POST | `/api/grades` | TEACHER **responsable** de la asignación de esa inscripción (nadie más: ni DIRECTOR, TUTOR, STUDENT ni ADMIN) |
| PATCH | `/api/grades/{id}` | el mismo profesor responsable (corrección) |
| GET | `/api/grades/{id}` | el alumno dueño, el profesor de la asignación, el tutor del grupo, DIRECTOR |
| GET | `/api/students/{id}/grades` | STUDENT: solo `id` propio · TEACHER: solo intentos de sus asignaciones · TUTOR: solo intentos de grupos que tutela · DIRECTOR: cualquier alumno · ADMIN: 403 |
| GET | `/api/teaching-assignments/{id}/grades` | profesor de la asignación, tutor del grupo, DIRECTOR |

```http
POST /api/grades
{"subject_enrollment_id":"…","subject_unit_id":"…","score":89.99}
-> 201 {"id":"…","subject_enrollment_id":"…","subject_unit_id":"…","score":89.99,"category":"SA",
        "recorded_by":"<profesor autenticado>","recorded_at":"…","updated_at":"…"}

PATCH /api/grades/{id}        {"score":90}   -> 200 (mismo objeto; "score":90.00,"category":"DE")

GET /api/students/{id}/grades
-> 200 {"student_id":"…","data":[{"subject_enrollment_id":"…","teaching_assignment_id":"…","attempt_number":1,
        "status":"ACTIVE","academic_term":{"id":"…","name":"2026-1"},"group_code":"2A",
        "subject":{"id":"…","code":"MAT1","name":"…"},
        "units":[{"subject_unit_id":"…","unit_number":1,"unit_name":"…",
                  "grade":{"id":"…","score":0.00,"category":"NA","updated_at":"…"}},
                 {"subject_unit_id":"…","unit_number":2,"unit_name":"…","grade":null}]}]}

GET /api/teaching-assignments/{id}/grades
-> 200 {"teaching_assignment_id":"…","group_id":"…","group_code":"2A","subject":{…},
        "units":[{"id":"…","unit_number":1,"name":"…"},…],
        "students":[{"subject_enrollment_id":"…","student":{"id":"…","institutional_number":"…","first_name":"…","last_name":"…"},
                     "attempt_number":1,"status":"ACTIVE","units":[ /* una celda por unidad, mismo formato que arriba */ ]}]}
```
Una unidad **sin calificación** devuelve `"grade": null`; **nunca** se trata como 0.00 (un 0.00 capturado sí aparece como calificación). No se calculan promedios (ver decisiones abiertas).

Errores: 400 cuerpo mal formado o campo desconocido (`invalid_body`) · 401 · 403 `forbidden` · 404 `grade_not_found`, `student_not_found`, `teaching_assignment_not_found` · 409 `grade_exists`, `term_closed`, `subject_enrollment_inactive` · 422 `invalid_score`, `invalid_score_precision`, `score_out_of_range`, `subject_enrollment_not_found`, `subject_unit_not_found`, `unit_not_in_subject`.

**Reglas de Grades**
- Escala 0–100 con a lo sumo dos decimales; se guarda exactamente como `NUMERIC(5,2)` (sin `float`: el dominio usa **centésimos enteros** y la API serializa el número con dos decimales exactos). Más de dos decimales significativos (`89.999`) se **rechaza**, nunca se redondea; ceros sobrantes (`90.000`) son el mismo valor. Se rechazan signo, exponente (`1e2`), `+`, comas y cualquier valor fuera de 0–100.
- Categoría derivada del score exacto (no se almacena): `<80.00` NA · `80.00–89.99` SA · `90.00–99.99` DE · `100.00` AU. Fronteras probadas: 0.00 NA, 79.99 NA, 80.00 SA, 89.99 SA, 90.00 DE, 99.99 DE, 100.00 AU; −0.01 y 100.01 → 422.
- Una calificación = un intento (`subject_enrollment`) + una unidad. `UNIQUE (subject_enrollment_id, subject_unit_id)` en PostgreSQL: un POST repetido o simultáneo → 409 y **no** sobrescribe; corregir se hace con PATCH. Los intentos de distintos periodos son inscripciones a materia distintas, así que no se mezclan.
- Para capturar/corregir: la unidad pertenece a la materia de la asignación, la inscripción está `ACTIVE`, el periodo no está `closed` (409 `term_closed`; el periodo se bloquea `FOR SHARE` durante la escritura) y el profesor autenticado es el de la asignación **en ese momento** (si Academic cambia al profesor, el anterior pierde el acceso).
- PATCH con el mismo valor es un no-op (sin escritura ni auditoría). `recorded_by` conserva a quien capturó; quién corrigió queda en la auditoría. Las correcciones concurrentes se serializan con bloqueo de fila (sin pérdida de actualizaciones).
- Auditoría (misma transacción que el cambio, solo ids y valores): `grades.created` (`subject_enrollment_id`, `subject_unit_id`, `score`, `category`) y `grades.updated` (además `from`, `to`, `from_category`, `to_category`); el actor es el profesor autenticado.
- Consultas sin N+1: la hoja de un alumno es 1 consulta; la tabla de una asignación son 3 consultas sin importar el tamaño del grupo.

**Relación Grades ↔ Academic.** Grades no duplica reglas de Academic: lee `subject_enrollments`, `teaching_assignments`, `groups`, `academic_terms` y `subject_units` mediante el puerto `ports.Academic` (adaptador de solo lectura) y confía en que Academic ya validó que el alumno pertenece al grupo y la unidad a la materia del catálogo.

**Migración `0008`**: renombra `grades.captured_by → recorded_by` y `created_at → recorded_at` (diccionario). `score NUMERIC(5,2)`, `CHECK 0–100` y `UNIQUE` ya existían desde `0003`; se probó BD vacía y upgrade con datos.

**Decisiones abiertas de Grades**
- **Promedios / calificación final por materia:** no se calculan ni se exponen (no hay política de ponderación confirmada; las unidades pendientes no cuentan como cero).
- Quién puede capturar: solo el profesor responsable. Si el DIRECTOR (u otro rol) debe poder corregir, hay que confirmarlo.
- Un profesor puede corregir sin límite de tiempo mientras el periodo no esté cerrado (no hay política de bloqueo por fechas documentada).
- No existe borrado de calificaciones; una captura equivocada se corrige con PATCH.
- El tutor puede ver la tabla completa de la asignación de su grupo, no solo sus tutorados; con grupos de un solo tutor es equivalente, confirmar si debe acotarse.

### Attendance (`/api/attendance`)
Todas las rutas exigen `Authorization: Bearer <access_token>`. La autorización es **rol + relación con el recurso** y se decide en los casos de uso; el alumno que registra es siempre el del token (cualquier `student_id`, `ip`, hora o `status` en el cuerpo del check-in → 400). ADMIN no obtiene asistencia por serlo (403). Rutas relativas a `/api/attendance`.

| Método | Ruta | Acceso |
|---|---|---|
| POST | `/sessions` `{"teaching_assignment_id","schedule_id"?,"late_after_minutes"?,"lates_per_absence"?}` | TEACHER **responsable** de la asignación |
| GET | `/sessions/{id}` | profesor de la asignación, tutor del grupo, DIRECTOR |
| POST | `/sessions/{id}/qr/rotate` | profesor responsable (sesión OPEN) |
| POST | `/sessions/{id}/check-in` `{"token"}` | STUDENT inscrito en la asignación, desde la red institucional |
| POST | `/sessions/{id}/manual` `{"subject_enrollment_id","status"}` | profesor responsable (sesión OPEN) |
| PATCH | `/records/{id}` `{"status"}` | profesor responsable |
| POST | `/sessions/{id}/close` | profesor responsable |
| GET | `/teaching-assignments/{id}` | profesor de la asignación, tutor del grupo, DIRECTOR |
| GET | `/students/{id}` | STUDENT: solo el propio · TEACHER: solo intentos de sus asignaciones · TUTOR: solo grupos que tutela · DIRECTOR: cualquiera |

```http
POST /api/attendance/sessions        {"teaching_assignment_id":"…"}
-> 201 {"id":"…","teaching_assignment_id":"…","schedule_id":null,"session_date":"2026-02-02","status":"OPEN",
        "opened_by":"…","opened_at":"…","closed_at":null,"late_after_minutes":15,"lates_per_absence":3}

POST /api/attendance/sessions/{id}/qr/rotate
-> 200 {"attendance_session_id":"…","token":"<43 caracteres base64url>","expires_at":"…"}     (Cache-Control: no-store)

POST /api/attendance/sessions/{id}/check-in   {"token":"<token escaneado>"}
-> 201 {"id":"…","attendance_session_id":"…","subject_enrollment_id":"…","status":"PRESENT|LATE","method":"QR",
        "recorded_at":"…","recorded_by":"<alumno autenticado>"}

POST /api/attendance/sessions/{id}/manual   {"subject_enrollment_id":"…","status":"PRESENT|LATE|ABSENT"}   -> 201 (method MANUAL)
PATCH /api/attendance/records/{id}          {"status":"PRESENT|LATE|ABSENT"}                              -> 200
POST /api/attendance/sessions/{id}/close    -> 200 {"session":{…,"status":"CLOSED"},"absences_created":3}

GET /api/attendance/sessions/{id}
-> 200 {"session":{…},"counts":{"present":1,"late":0,"absent":0,"justified":0},"pending":1,
        "students":[{"subject_enrollment_id":"…","student":{…},"record":{…} | null}]}

GET /api/attendance/teaching-assignments/{id}
-> 200 {"teaching_assignment_id":"…","total_sessions":3,"sessions":[{…,"counts":{…}}],
        "students":[{"subject_enrollment_id":"…","student":{…},"status":"ACTIVE",
                     "attendance":{"present":1,"late":3,"absent":0,"justified":0,
                                   "lates_per_absence":3,"absences_from_lates":1,"effective_absences":1}}]}

GET /api/attendance/students/{id}
-> 200 {"student_id":"…","data":[{"subject_enrollment_id":"…","teaching_assignment_id":"…","attempt_number":1,
        "academic_term":{…},"group_code":"2A","subject":{…},"attendance":{…como arriba…},
        "records":[{"id":"…","attendance_session_id":"…","session_date":"2026-02-02","status":"LATE","method":"QR","recorded_at":"…"}]}]}
```
Errores: 400 `invalid_body` · 401 · 403 `forbidden`, `network_not_allowed`, `not_enrolled`, `invalid_qr_token`, `qr_expired` · 404 `attendance_session_not_found`, `attendance_record_not_found`, `teaching_assignment_not_found`, `student_not_found` · 409 `session_already_open`, `session_closed`, `attendance_already_registered`, `term_closed`, `subject_enrollment_inactive`, `record_justified` · 422 `qr_token_required`, `status_not_allowed`, `invalid_late_after_minutes`, `invalid_lates_per_absence`, `subject_enrollment_not_found`, `schedule_not_in_assignment`, `teaching_assignment_not_found`.

**Flujo QR.** (1) El profesor abre la sesión (`POST /sessions`). (2) La pantalla del profesor llama a `qr/rotate` cada ≈`QR_TOKEN_TTL` (30 s por defecto) y dibuja un QR con `{session_id, token}` (el backend no genera imágenes). (3) El alumno escanea y envía `{token}`. Cada rotación **invalida el token anterior**; el token es de 256 bits (`crypto/rand`), se devuelve una sola vez y en la base solo se guarda su SHA-256 (`qr_token_hash`) con `qr_expires_at`; un token vencido o rotado no registra nada, así que una captura de pantalla vieja deja de servir. El token vale para todos los alumnos mientras esté vigente (es el QR proyectado en clase). Cerrar la sesión borra el QR. Las rotaciones no se auditan una por una (sería ruido cada 30 s); el token nunca se guarda en auditoría ni en logs.

**Validación de red (solo para el check-in por QR).** La dirección sale de `netx.ClientIP`: la conexión TCP real, o la cadena `X-Forwarded-For` **únicamente** si el peer está en `TRUSTED_PROXIES` (se recorre de derecha a izquierda, así que entradas antepuestas por el cliente no cuentan). Nunca se lee del cuerpo, de parámetros ni de otros encabezados. Debe pertenecer a `ALLOWED_NETWORKS` (CIDR/IP, sin valores por defecto). Reglas de seguridad:
- Sin `ALLOWED_NETWORKS` **no se acepta ningún check-in** (jamás significa "cualquier red"); ni siquiera `10.x`/`192.168.x` cuentan por sí solos como prueba de presencia.
- `APP_ENV=production` **no arranca** sin `ALLOWED_NETWORKS`, con `0.0.0.0/0` o `::/0`, ni con `ATTENDANCE_ALLOW_ANY_NETWORK=true`.
- `ATTENDANCE_ALLOW_ANY_NETWORK=true` existe solo para desarrollo/pruebas; en producción se ignora aunque llegara a la configuración.
- Si el backend está en Internet, los alumnos de la universidad suelen compartir una **IP pública de salida (NAT)**: configura esa dirección real (consúltala con redes). Si hay proxy inverso, ponlo en `TRUSTED_PROXIES`; si no, todos los clientes parecerán venir del proxy.
- La red es una señal adicional, **no prueba absoluta de presencia física** (cualquiera dentro de la red con el QR puede registrarse). No se implementa ningún "ping" del navegador. La captura manual del profesor no depende de la red ni del QR.
- Variables: `ALLOWED_NETWORKS`, `TRUSTED_PROXIES`, `QR_TOKEN_TTL` (5 s–5 m), `ATTENDANCE_ALLOW_ANY_NETWORK`, `ATTENDANCE_LATE_AFTER_MINUTES` (15), `ATTENDANCE_LATES_PER_ABSENCE` (3), `INSTITUTION_TIMEZONE` (`America/Mexico_City`). El ejemplo de `.env.example` usa `192.0.2.0/24`, un rango de documentación **ficticio**.

**Reglas de asistencia**
- Una sesión pertenece a una asignación docente y está `OPEN` o `CLOSED`. Solo puede haber **una sesión OPEN por asignación** (índice único parcial en PostgreSQL, migración `0009`); tras cerrarla se puede abrir otra. `session_date` es la fecha local en `INSTITUTION_TIMEZONE`.
- **Puntualidad (criterio elegido: la apertura de la sesión, no el horario programado, que es opcional).** Check-in antes de `opened_at + late_after_minutes` → `PRESENT`; desde ese instante exacto → `LATE`. Se calcula con la hora del **servidor**; el cliente no envía hora. Ambos parámetros (15 y 3 por defecto) se copian a la sesión y el profesor puede cambiarlos al abrirla (1–1440 min; 1–100 retardos).
- **3 retardos = 1 falta es un indicador, no una reescritura:** los registros `LATE` nunca se convierten en `ABSENT`. La API devuelve `absences_from_lates = late / lates_per_absence` (división entera) y `effective_absences = absent + absences_from_lates`; `JUSTIFIED` no cuenta. Se usa el `lates_per_absence` de la sesión más reciente.
- Un registro por alumno y sesión (`UNIQUE` en PostgreSQL): el segundo intento, simultáneo o no, da 409 sin tocar el primero. El alumno debe tener inscripción a materia `ACTIVE` en la asignación.
- **Captura manual:** el profesor responsable fija `PRESENT`, `LATE` o `ABSENT` (método `MANUAL`) con la sesión OPEN; **`JUSTIFIED` nunca** se acepta (corresponde al flujo de Justifications). NFC está previsto en el esquema como método, pero **no está implementado**.
- **Corrección (política conservadora, no definida formalmente):** solo el profesor responsable, con el periodo abierto, sobre sesiones abiertas **o cerradas**, entre `PRESENT/LATE/ABSENT`; un registro `JUSTIFIED` no se puede tocar (409). El registro conserva `method` y `recorded_by` originales; el cambio queda en `audit_logs` (`from`, `to`, estado de la sesión). Un valor igual es un no-op.
- **Cierre:** en una transacción, con la sesión bloqueada en exclusiva (ningún check-in se intercala), se crean registros `ABSENT` (método `MANUAL`, `recorded_by` = quien cierra) para cada inscripción a materia `ACTIVE` sin registro, se borra el QR y la sesión queda `CLOSED`. Es idempotente (nunca toca registros existentes) y un segundo cierre responde 409. Se generan las ausencias porque Justifications necesita un registro `ABSENT` al que referirse.
- Con el periodo `closed` ninguna escritura de asistencia es posible (409 `term_closed`); la consulta sigue disponible.
- Auditoría (misma transacción, solo ids): `attendance.session_started`, `attendance.recorded` (QR y manual), `attendance.corrected`, `attendance.session_closed`.
- Concurrencia: check-in y captura toman la sesión `FOR SHARE`; rotación y cierre `FOR UPDATE`; el periodo se bloquea `FOR SHARE`. Un check-in y un cierre simultáneos terminan con un solo registro coherente por alumno.
- Consultas sin N+1: detalle de sesión 2 consultas, resumen de asignación 2, historial de alumno 1.

**Migración `0009`**: índice único parcial (una sesión `OPEN` por asignación) y dos `CHECK` de coherencia del QR (hash y vencimiento van juntos; una sesión cerrada no guarda QR). Probada en BD vacía y como upgrade con sesiones y registros previos. Si una base ya tuviera dos sesiones `OPEN` de la misma asignación, la migración falla (no corrige datos en silencio); hoy no existen porque Attendance es nuevo.

**Decisiones abiertas de Attendance**
- Referencia de puntualidad: apertura de la sesión (elegida) vs hora de inicio del horario.
- Ventana de tiempo para corregir sesiones cerradas (hoy sin límite mientras el periodo esté abierto).
- Una sola sesión OPEN por asignación: propuesta; confirmar si hay clases de varios bloques que requieran más.
- Zona horaria de la institución (`America/Mexico_City` por defecto: supuesto) y rangos reales de red/NAT de la universidad.
- ABSENT generado al cerrar usa `method = MANUAL` (el esquema exige un método); alternativa: columna de origen en una migración futura.
- El token QR es válido para todos los alumnos durante su vigencia; si se quisiera de un solo uso por alumno habría que cambiar el diseño.
- No hay endpoint de listado de sesiones por fecha/profesor ni de reinscripción de un registro `JUSTIFIED`; llegarán con Justifications.

### Justifications (`/api/justifications`)
Todas las rutas exigen `Authorization: Bearer <access_token>`. La autorización es **rol + relación vigente con el recurso**, releída en cada llamada (si cambian el tutor del grupo o el profesor de la asignación, el acceso cambia de inmediato). ADMIN no obtiene solicitudes ni evidencias por serlo (403). Rutas relativas a `/api/justifications`.

| Método | Ruta | Acceso |
|---|---|---|
| POST | `` (JSON o `multipart/form-data`) | STUDENT, solo para una ausencia propia |
| GET | `?status=` | lista filtrada en el backend: STUDENT las suyas · TUTOR las de alumnos de sus grupos · TEACHER las de sus asignaciones · DIRECTOR todas |
| GET | `/{id}` | el alumno dueño, el tutor del grupo, el profesor de la asignación, DIRECTOR |
| POST | `/{id}/tutor-decision` `{"decision":"APPROVED\|REJECTED","comment"}` | TUTOR **actual** del grupo del alumno |
| POST | `/{id}/teacher-decision` `{"decision","comment"}` | TEACHER de la asignación de la ausencia |
| GET | `/{id}/evidence/{evidenceId}` | los mismos que el detalle |

**Solicitud.** `Content-Type: application/json` (sin evidencia) → `{"attendance_record_id":"…","reason":"…"}`. Con evidencia: `multipart/form-data` con los campos de texto `attendance_record_id` y `reason` **antes** de los archivos y uno o más archivos en el campo `evidence` (máx. 5). Se lee en streaming; nada de base64.
```http
POST /api/justifications        Content-Type: multipart/form-data; boundary=…
  attendance_record_id=<uuid>   reason=Consulta médica   evidence=@constancia.pdf   evidence=@receta.jpg
-> 201 {"id":"…","attendance_record_id":"…","teaching_assignment_id":"…","status":"PENDING_TUTOR","awaiting_stage":"TUTOR",
        "reason":"Consulta médica","student":{…},"absence":{"session_date":"2026-02-02","attendance_status":"ABSENT",
        "group_code":"2A","subject":{"code":"MAT1","name":"…"},"academic_term":"2026-1"},
        "evidence_count":2,"created_at":"…","updated_at":"…",
        "evidence":[{"id":"…","original_filename":"constancia.pdf","mime_type":"application/pdf","size_bytes":1234,"created_at":"…"}],
        "reviews":[]}

POST /api/justifications/{id}/tutor-decision    {"decision":"REJECTED","comment":"Sin comprobante"}   -> 200 (mismo detalle, reviews con la decisión)
GET  /api/justifications/{id}/evidence/{evId}   -> 200 <bytes>  Content-Type: application/pdf | image/jpeg | image/png
        Content-Disposition: attachment; filename=…   X-Content-Type-Options: nosniff   Cache-Control: private, no-store
```
Una revisión devuelve `{"id","stage":"TUTOR|TEACHER","decision":"APPROVED|REJECTED","comment","reviewer":{"id","name"},"reviewed_at"}`. **Nunca** se devuelven `storage_key` ni rutas.

Errores: 400 `invalid_body` (JSON/multipart mal formado, campos desconocidos, `student_id` en el cuerpo) · 401 · 403 `forbidden` · 404 `justification_not_found`, `evidence_not_found` · 409 `justification_exists`, `absence_not_eligible`, `wrong_review_stage`, `justification_finalized`, `term_closed`, `subject_enrollment_inactive` · **413** `evidence_too_large` · **415** `unsupported_evidence_type`, `evidence_type_mismatch`, `unsupported_content_type` · 422 `reason_required`, `reason_too_long`, `invalid_decision`, `comment_required`, `evidence_required`, `too_many_files`, `empty_evidence`, `invalid_filename`, `fields_after_files`, `invalid_attendance_record_id`, `attendance_record_not_found`, `invalid_status`.

**Máquina de estados** (lógica explícita en `domain`, tabla de transiciones):
```
PENDING_TUTOR   --Tutor APPROVED--> PENDING_TEACHER --Profesor APPROVED--> JUSTIFIED         (final)
PENDING_TUTOR   --Tutor REJECTED--> TUTOR_REJECTED                                           (final)
                                    PENDING_TEACHER --Profesor REJECTED--> TEACHER_REJECTED  (final)
```
El profesor no puede decidir antes que el tutor, el tutor no puede dar la decisión final, una etapa no se decide dos veces y una solicitud finalizada es inmutable (reapertura formal fuera del MVP). Cada decisión se agrega a `justification_reviews` (historial **append-only**: no se sobrescribe la decisión del tutor con la del profesor; un rechazo no borra nada). Rechazar exige comentario; aprobar lo admite opcional. Tras un rechazo el alumno puede crear una **nueva** solicitud para la misma ausencia (el índice único parcial solo cuenta solicitudes abiertas o aprobadas).

**Elegibilidad.** Solo una asistencia `ABSENT` propia, de una inscripción a materia `ACTIVE` y de un periodo no cerrado. `PRESENT`, `LATE` y `JUSTIFIED` no son justificables (no hay regla institucional para los retardos). El modelo tiene **un solo campo de texto** (`reason`, 1–2000 caracteres); no hay "motivo" y "descripción" separados. **No se define ningún plazo** (24/48/72 h): pendiente de la institución. La evidencia es **opcional** salvo `JUSTIFICATION_EVIDENCE_REQUIRED=true` (la institución no lo ha confirmado).

**Integración atómica con Attendance.** Attendance sigue sin aceptar `JUSTIFIED` en sus endpoints públicos (manual y PATCH). La única vía es la operación **interna** `JustifyAbsence` de su capa de aplicación (sin endpoint), invocada desde Justifications a través de un puerto (`adapters/attendance`); Justifications nunca escribe tablas de Attendance. La decisión final favorable ejecuta, en **una** transacción PostgreSQL: estado de la solicitud → `JUSTIFIED`, revisión del profesor, `attendance_records.status` `ABSENT → JUSTIFIED` (con `UPDATE … WHERE status = 'ABSENT'`) y los eventos de auditoría. Si algo falla, todo se revierte; nunca queda una solicitud `JUSTIFIED` con la asistencia en `ABSENT` ni al revés. Si la ausencia dejó de ser `ABSENT` (p. ej. el profesor la corrigió a `PRESENT`), la **aprobación falla con 409 `absence_not_eligible`** y no se fuerza nada (el rechazo sigue siendo posible para cerrar la solicitud). Orden de bloqueos en todo el flujo: (1) fila de `attendance_records` `FOR UPDATE`, (2) fila de `justification_requests` `FOR UPDATE`; Attendance bloquea sesión y luego registro, y Justifications nunca toma la sesión, así que no hay ciclos. El bloqueo ordena las operaciones; la garantía de consistencia no depende solo de él, porque el `UPDATE` condicional es una segunda barrera.

**Evidencias privadas (seguridad).**
- Tipos: PDF, JPG/JPEG y PNG; máximo `MAX_EVIDENCE_MB` (≤ 10 MiB) por archivo, hasta 5 por solicitud. Se valida por **contenido** (firmas `%PDF-`, `FFD8FF`, `89504E47…`), por extensión y que ambas coincidan; el `Content-Type` del cliente se ignora. Ejecutables, HTML, ZIP, GIF, etc. → 415. El tamaño se corta durante la lectura (se leen a lo sumo `max+1` bytes del cliente; el cuerpo total de la petición también está acotado).
- El nombre del cliente solo se usa para mostrar (se le quitan rutas y caracteres de control). La **clave de almacenamiento** es aleatoria (`<2 hex>/<32 hex>.<pdf|jpg|png>`) y su extensión sale del contenido, nunca del nombre; el adaptador rechaza cualquier clave con otra forma (sin `..`, separadores ni rutas absolutas), crea con `O_EXCL` (nunca sobrescribe), permisos `0700/0600`.
- Almacenamiento: puerto `EvidenceStorage`; adaptador de filesystem en `STORAGE_DIR` (por defecto `./data/evidence`, ignorado por git). **Nunca** debe estar bajo una carpeta pública ni servida por NGINX; los archivos solo salen por `GET …/evidence/{id}`, que re-autoriza cada vez y responde con el tipo inspeccionado, `attachment`, `nosniff`, `no-store` y una CSP restrictiva. En producción `STORAGE_DIR` debe ser una ruta absoluta explícita (si no, el arranque falla). Cambiar a object storage = otra implementación del puerto.
- **Limitaciones:** no hay antivirus ni análisis de malware (solo se comprueba el tipo); una firma válida no garantiza un documento inofensivo. No se cifra en reposo ni se hace respaldo desde la aplicación: respalda `STORAGE_DIR` junto con la base. Los archivos no son recuperables por URL.

**Consistencia BD ↔ filesystem (no es atómica y no se afirma que lo sea).** Orden: (1) validar todo lo posible sin efectos laterales, (2) escribir los archivos en el almacenamiento privado con claves aleatorias que nada referencia aún, (3) **una** transacción de BD que revalida bajo bloqueo e inserta solicitud, metadatos de evidencia y auditoría, (4) si algo falla (validación, BD, auditoría, archivo posterior, cancelación), se borran los archivos escritos. Fallos de limpieza se registran (solo la clave, nunca contenido) y no tapan el error original. Si el proceso se interrumpe entre (2) y (3) quedan archivos **huérfanos** sin referencia (inofensivos, invisibles por la API); nunca hay una fila que apunte a un archivo inexistente. Pendiente: tarea de barrido que compare `storage_key` con el directorio. Una solicitud con metadatos sin archivo (borrado manual) responde 500 sin detalles y queda en el log.

**Auditoría** (misma transacción que el cambio; solo ids, estados y decisión, sin archivos ni rutas): `justifications.requested` (`attendance_record_id`, `evidence_count`), `justifications.tutor_approved|tutor_rejected|teacher_approved|teacher_rejected` (`stage`, `decision`, `from`, `to`) y `attendance.justified` (entidad: el registro de asistencia).

**Migración `0010`**: `UNIQUE (justification_request_id, stage)` en revisiones, trigger que impide `UPDATE`/`DELETE` del historial, `CHECK` de comentario obligatorio al rechazar y de motivo no vacío (cualquier espacio en blanco cuenta como vacío) e índice por `attendance_record_id`. Las columnas de las tres tablas ya coincidían con el modelo. `reviewed_at` se escribe con `clock_timestamp()` para que el orden del historial refleje el orden real de las decisiones. Probada en BD vacía y como upgrade con solicitud, evidencia y revisión previas.

**Decisiones abiertas de Justifications**
- Plazo máximo para solicitar (sin definir; no se aplica ninguno) y si el `LATE` puede justificarse.
- Si la evidencia es obligatoria (hoy opcional, configurable) y el límite de 5 archivos (propuesta).
- Qué hacer con una solicitud abierta cuando la asistencia se corrige a `PRESENT`: hoy no se cancela sola; el tutor/profesor puede rechazarla.
- Reapertura formal, apelaciones, notificaciones y barrido de huérfanos: fuera del MVP.
- El DIRECTOR solo consulta (no decide); confirmar si debe poder intervenir.

### Tutoring (`/api/tutoring`)
Seguimiento tutorial: el tutor consulta a los alumnos de sus grupos, ve su situación académica (leída de Academic, Grades, Attendance y Justifications; **nada se copia** a Tutoring) y registra seguimientos. Todas las rutas exigen `Authorization: Bearer <access_token>`. La autorización es **rol + relación vigente**: el TUTOR solo opera sobre grupos donde `groups.tutor_id` es él **ahora** (se relee en cada llamada; si el grupo cambia de tutor, el anterior pierde el acceso al instante y el nuevo hereda el historial). El rol TUTOR por sí solo no basta. ADMIN, TEACHER y STUDENT reciben 403 en todo; DIRECTOR solo consulta y supervisa (no escribe seguimientos: no hay una regla que lo autorice).

| Método | Ruta | Acceso |
|---|---|---|
| GET | `/students?academic_term_id=&group_id=&status=` | TUTOR: alumnos de sus grupos · DIRECTOR: todos. `status` = `ACTIVE` (por defecto) o `WITHDRAWN` |
| GET | `/students/{id}?group_id=` | resumen académico de UN alumno en UN grupo (sin `group_id`: la inscripción más reciente a la que el llamante tiene acceso) |
| GET | `/students/{id}/follow-ups?group_id=&limit=&offset=` | historial del alumno, más reciente primero |
| POST | `/follow-ups` | solo el TUTOR actual del grupo |
| GET | `/follow-ups?student_id=&group_id=&academic_term_id=&from=&to=&limit=&offset=` | seguimientos dentro del alcance del llamante |
| GET | `/follow-ups/{id}` | tutor actual del grupo · DIRECTOR |

```http
POST /api/tutoring/follow-ups
{"student_id":"<uuid>","group_id":"<uuid>","followup_date":"2026-02-10","note":"Acordamos revisar Matemáticas"}
-> 201 {"id","student":{"id","institutional_number","first_name","last_name"},"group":{"id","code"},
        "academic_term":{"id","name"},"author":{"id","name"},"followup_date":"2026-02-10","note":"…","created_at":"…"}

GET /api/tutoring/students/{id}/follow-ups?limit=50&offset=0
-> 200 {"data":[<seguimiento>…],"total":3,"limit":50,"offset":0}

GET /api/tutoring/students -> 200 {"data":[{"student":{…},"group":{"id","code","level","tutor_id"},"career":{"code","name"},
        "academic_term":{"id","name","status","start_date","end_date"},"enrollment_status","followups_count","last_followup_date"}]}

GET /api/tutoring/students/{id}?group_id=…
-> 200 {"enrollment":{…como arriba…},"subjects":[{"subject_enrollment_id","teaching_assignment_id","subject":{"code","name"},"teacher":{"name"},
        "attempt_number","status",
        "grades":{"units_total":7,"units_graded":2,"units":[{"subject_unit_id","unit_number","unit_name","grade":{"score":90.00,"category":"DE"}|null}]},
        "attendance":{"present","late","absent","justified","total","lates_per_absence","absences_from_lates","effective_absences"},
        "justifications":{"pending","approved","rejected"}}]}
```
- `followup_date` es opcional (por defecto, hoy en la zona horaria institucional). Debe estar entre el inicio del periodo del grupo y hoy; no puede ser futura.
- `author` sale del token, **nunca** del cuerpo (cualquier campo desconocido, como un `tutor_id`, da 400) y se conserva aunque el grupo cambie de tutor.
- Resumen académico: `grade: null` = unidad sin capturar (**no** es 0.00; un 0.00 capturado sí aparece con categoría `NA`). Categorías NA/SA/DE/AU con las reglas de Grades. `absences_from_lates` y `effective_absences` siguen la regla de Attendance (N retardos = 1 falta, solo indicador; N sale de la sesión abierta más recientemente; sin sesiones, `lates_per_absence` es `null` y no se deriva nada). **No hay promedios, calificación final, puntaje de riesgo, predicciones ni alertas**: eso es Analytics y la institución no ha definido criterios.
- Dos consultas SQL constantes para el resumen (materias+asistencia+justificaciones, y unidades+calificaciones) y una para la lista de alumnos con contadores, sin N+1.

Errores: 400 `invalid_body` (JSON mal formado o campos desconocidos) · 401 · 403 `forbidden` · 404 `student_not_found`, `followup_not_found`, `enrollment_not_found` (el alumno no está inscrito en el `group_id` de la URL) · 409 `term_closed`, `enrollment_inactive` · 422 `note_required`, `note_too_long` (máx. 4000 caracteres), `invalid_followup_date`, `followup_date_in_future`, `followup_date_before_term`, `invalid_student_id`, `invalid_group_id`, `student_not_found` / `group_not_found` / `student_not_enrolled` (referencias del cuerpo), `invalid_filter`, `invalid_paging` (`limit` 1–200, `offset` ≥ 0).

**Reglas.**
- Un seguimiento pertenece a una inscripción concreta (alumno + grupo, y por tanto periodo). Un alumno con inscripciones en varios grupos/periodos tiene historiales **separados**; el `group_id` los distingue y nunca se mezclan. El TUTOR ve los seguimientos de los grupos que tutela hoy, sin importar quién los escribió.
- Escribir exige: rol TUTOR + ser el tutor actual del grupo + inscripción `ACTIVE` + periodo no cerrado (el grupo y su periodo se bloquean `FOR SHARE` durante la transacción: un cambio de tutor o el cierre del periodo concurrente no puede colarse entre la comprobación y la escritura).
- El historial es **append-only**: cada intervención es una fila nueva; no hay edición ni borrado (un trigger lo impide también en SQL). No se crean restricciones de unicidad: varios seguimientos del mismo alumno el mismo día son legítimos.
- **Privacidad.** El texto (`note`) solo se devuelve a quien tiene relación vigente. Nunca va a logs ni a la auditoría, ni aparece en errores. No lo uses para diagnósticos médicos/psicológicos: debe limitarse al acompañamiento académico (es una regla de uso, el sistema no puede verificarla).
- **Auditoría** (misma transacción; si falla, no se guarda el seguimiento): `tutoring.followup_created` con `student_id`, `group_id` y `followup_date` (sin texto). Las lecturas no se auditan.

**Migración `0011`** (`tutoring_followups` ya existía con `id, student_id, tutor_id, followup_date, note, created_at`): añade `group_id` (nullable solo por las filas previas; la aplicación siempre lo fija) con FK compuesta `(student_id, group_id) → enrollments`, `CHECK` de nota no vacía (cualquier espacio en blanco cuenta como vacío) y ≤ 4000 caracteres, trigger append-only e índice `(group_id, followup_date DESC, created_at DESC)`. Probada en BD vacía y como upgrade con una fila previa.

**Diferencias con el prompt/diccionario.** La tabla solo tiene **una** nota de texto: no hay campos separados de observación, acción o acuerdo, ni estado, ni fecha de próxima revisión. No se inventaron columnas para ellos. Por eso **no existen** los "seguimientos pendientes" (acuerdos abiertos, próximas revisiones) ni la actualización de estado: quedan como decisión abierta. La nota puede contener acciones/acuerdos como texto libre.

**Decisiones abiertas de Tutoring**
- Si el seguimiento necesita campos estructurados (acción, acuerdo, próxima revisión, estado) para soportar "pendientes"; sin ellos no se implementa esa consulta.
- Si un tutor nuevo debe ver los seguimientos de **otros grupos/periodos** previos del alumno (hoy solo los de los grupos que tutela ahora).
- Si el DIRECTOR (o el alumno, con acuerdos visibles) debe poder escribir o leer algo más; si se permiten correcciones (hoy no: se registra otro seguimiento).
- Si un periodo cerrado debe bloquear también los seguimientos (hoy sí, por coherencia con el resto).
- Si el seguimiento aplica a alumnos con inscripción `WITHDRAWN` (hoy no se pueden añadir; el historial se conserva).

### Analytics (`/api/analytics`)
Indicadores académicos verificables y alertas explicables para el Tutor y el Director. **Todo se deriva de las tablas de los otros módulos en cada lectura** (nada se duplica ni se guarda como snapshot); lo único que Analytics escribe es la tabla `alerts`. No hay predicción, puntaje de riesgo, clasificación de alumnos ni análisis del texto de los seguimientos.

Autorización (rol + relación vigente, releída en cada llamada): **TUTOR** solo grupos con `groups.tutor_id` = él ahora (si el grupo cambia de tutor, el anterior pierde el acceso al instante y el nuevo hereda alertas e historial); **DIRECTOR** todos los grupos (el modelo no relaciona director con carrera, no se inventó esa relación). ADMIN, TEACHER y STUDENT reciben 403 en todo: las alertas están reservadas a Tutor y Director y no hay vista del alumno ni del profesor en el MVP.

| Método | Ruta | Descripción |
|---|---|---|
| GET | `/students/{id}?group_id=` | indicadores de UN alumno en UN grupo/periodo (sin `group_id`: la inscripción más reciente a la que el llamante tiene acceso) |
| GET | `/groups/{id}` | indicadores agregados de los alumnos ACTIVOS del grupo |
| GET | `/overview?academic_term_id=&career_id=` | una línea agregada por grupo (SQL), TUTOR: sus grupos · DIRECTOR: todos |
| GET | `/alerts?student_id=&group_id=&academic_term_id=&type=&status=&limit=&offset=` | alertas **persistidas** dentro del alcance; **solo se actualizan bajo demanda** con `POST /alerts/recalculate` (un GET nunca recalcula y puede estar desactualizado: ver `evaluated_at`). `status`: vacío = sin resolver (OPEN+ACKNOWLEDGED), `OPEN`, `ACKNOWLEDGED`, `RESOLVED`, `ALL` |
| GET | `/alerts/{id}` | una alerta persistida (tan fresca como el último recálculo bajo demanda; ver `evaluated_at`) |
| POST | `/alerts/recalculate` `{"group_id":"…","student_id":"…"?}` | evalúa **bajo demanda** las reglas de UN grupo (o de un alumno suyo) y actualiza las alertas persistidas; tutor del grupo o DIRECTOR |

```http
GET /api/analytics/students/{id}?group_id=…
-> 200 {"group":{"id","code","level"},"career":{…},"academic_term":{"id","name","status","start_date","end_date"},
        "student":{"id","institutional_number","first_name","last_name"},"enrollment_status":"ACTIVE",
        "subjects":[{"subject_enrollment_id","teaching_assignment_id","subject":{"code","name"},"attempt_number","status",
          "grades":{"units_total":7,"units_graded":2,"units_pending":5,"na":1,"sa":0,"de":1,"au":0,
                    "na_units":[{"subject_unit_id","unit_number","unit_name","score":76.00,"category":"NA"}]},
          "attendance":{"closed_session_records":11,"present":9,"late":1,"absent":1,"justified":0,"unjustified_absences":1,
                        "attendance_pct":90.91,"lates_per_absence":3,"absences_from_lates":0,"effective_absences":1},
          "attendance_trend":{"window_sessions":5,"recent":{…,"attendance_pct":80.00},"previous":{…,"attendance_pct":100.00},"drop_points":20.00}|null,
          "justifications":{"requests_total","pending_tutor","pending_teacher","tutor_rejected","teacher_rejected","approved",
                            "absences_with_request","oldest_pending_request_date"}}],
        "totals":{"grades":{…},"attendance":{…},"justifications":{…}},
        "tutoring":{"followups_count":2,"last_followup_date":"2026-03-01"},
        "signals":[{"rule","rule_description","message","evidence":{…}}],     // calculadas EN VIVO
        "alerts":[<alerta persistida>…]}                                       // tal como quedaron en el último recálculo

GET /api/analytics/alerts -> 200 {"data":[{"id","rule","rule_description","status","message","evidence":{…},
        "student":{…},"group":{"id","code"},"academic_term":{"id","name"},"subject":{"subject_enrollment_id","code","name"}|null,
        "created_at","updated_at","evaluated_at","resolved_at"}],"total","limit","offset"}

POST /api/analytics/alerts/recalculate -> 200 {"group_id","student_id","evaluated_at","created","updated","resolved","unchanged","open_alerts":{"GRADE_NA_UNIT":1,…}}
```
`/groups/{id}` devuelve además `active_students`, `grades`, `attendance`, `justifications`, `tutoring{students_with_followup, students_without_followup, followups_count}`, `signals_now` (señales vivas por regla), `open_alerts` (persistidas por regla), `by_assignment[]` (una entrada por asignación docente; nunca se mezclan entre sí) y `students[]` (fila compacta por alumno).

**Métricas — fórmulas exactas**
- *Registros considerados* (`closed_session_records`) = registros de asistencia de sesiones **CERRADAS** (`attendance_sessions.status = 'CLOSED'`) de las inscripciones a materia. Las sesiones abiertas se excluyen: antes del cierre, la falta de un registro no significa ausencia.
- `present`, `late`, `absent`, `justified` = conteo por estado. `unjustified_absences` = `absent` (las faltas `JUSTIFIED` son otro estado; una solicitud pendiente **no** justifica nada).
- `attendance_pct` (**asistencia ajustada por justificaciones**) = **(present + late) / (present + late + absent)**. Numerador: asistencias puntuales y retardos. Denominador: todos los registros cerrados **excepto los `JUSTIFIED`**, que se excluyen (una falta justificada no cuenta como asistencia ni penaliza). Por eso NO es "asistencias / sesiones totales": con registros `JUSTIFIED` el porcentaje es mayor que esa razón simple, y se puede recuperar el cálculo sin ajuste con los conteos (`present`, `late`, `absent`, `justified`). Redondeo a centésimas con enteros. Sin denominador → `null` (nunca 0 %). Los porcentajes de grupo se calculan sumando numeradores y denominadores, no promediando porcentajes.
- `absences_from_lates` = ⌊late / `lates_per_absence`⌋ y `effective_absences` = `absent` + `absences_from_lates`: es **exactamente** la regla de Attendance (reutilizada, no reimplementada); indicador, los retardos nunca se reescriben como faltas, `JUSTIFIED` no suma. `lates_per_absence` sale de la sesión abierta más recientemente de la asignación (`null` sin sesiones: no se deriva nada). En totales, la equivalencia se aplica por materia y luego se suma (no se mezclan retardos entre materias).
- *Tendencia*: con `N` = `ANALYTICS_TREND_WINDOW`, compara el `attendance_pct` de los últimos `N` registros cerrados contra los `N` anteriores. Solo existe con al menos `2N` registros y con denominador en ambas ventanas; si no, `attendance_trend` es `null`. `drop_points` = anterior − reciente.
- *Calificaciones*: `units_total` = unidades de la materia; `units_graded` = unidades con calificación capturada; `units_pending` = el resto (**no son NA ni 0.00**). NA < 80.00 · SA 80.00–89.99 · DE 90.00–99.99 · AU = 100.00, con centésimos enteros (reglas de Grades). No hay promedios ni calificación final (sin política institucional). Cada intento (`attempt_number`) y cada periodo se calcula por separado.
- *Justificantes*: se cuentan **solicitudes** y **ausencias** por separado (`absences_with_request` = registros de asistencia distintos con al menos una solicitud: varias solicitudes rechazadas de la misma falta son varias solicitudes, una falta). `PENDING_*` no es una justificación definitiva; la fuente de verdad de una falta justificada es el estado `JUSTIFIED` en Attendance.
- *Tutoring*: solo `followups_count` y `last_followup_date`; nunca el texto. "Sin seguimiento" es un dato, no una valoración del tutor.

**Alertas** (tabla `alerts`, `type` = código de regla; los umbrales son **configuraciones propuestas para el MVP (valores por defecto elegidos por el equipo técnico), NO reglas oficiales de la universidad**, ajustables por entorno sin tocar otros módulos):

| Regla | Condición | Clave de condición | Umbral |
|---|---|---|---|
| `GRADE_NA_UNIT` | una unidad capturada con score < 80.00 | `unit:<inscripción>:<unidad>` | — |
| `UNJUSTIFIED_ABSENCES` | `absent` ≥ umbral en una materia (sesiones cerradas) | `absences:<inscripción>` | `ANALYTICS_ABSENCES_THRESHOLD` = 3 |
| `ATTENDANCE_DROP` | `attendance_pct` previo − reciente ≥ puntos, con ≥ 2N registros | `drop:<inscripción>` | `ANALYTICS_TREND_WINDOW` = 5, `ANALYTICS_TREND_DROP_POINTS` = 20 |
| `PENDING_JUSTIFICATIONS` | solicitudes `PENDING_TUTOR`/`PENDING_TEACHER` del alumno en el grupo | `pending:<grupo>` | — |

Cada alerta guarda `message` (en español, con los datos reales), `evidence` (JSON: grupo, periodo, materia, intento, cifras y umbral aplicado), la regla, el contexto (`group_id`, y `subject_enrollment_id` cuando aplica) y cuándo se evaluó. No afirman que el alumno reprobará ni diagnostican; la ausencia de seguimientos no genera ninguna alerta.

**Recálculo y vigencia.** Leer **nunca** recalcula (los GET no escriben). `POST /alerts/recalculate` evalúa UN grupo (opcionalmente un alumno) en una transacción: crea las condiciones nuevas (`OPEN`), conserva las vigentes (una `ACKNOWLEDGED` sigue así; si el mensaje o la evidencia cambiaron se actualizan en la misma fila) y pasa a `RESOLVED` (con `resolved_at`) las que dejaron de cumplirse, p. ej. al corregir una nota NA a SA, justificar una falta o resolver una solicitud. Si la condición vuelve, se abre una alerta **nueva** y la resuelta queda como historial. Es idempotente: la identidad de una alerta es `(alumno, regla, clave de condición)`, con un índice único parcial sobre las no resueltas y un candado consultivo por grupo que serializa evaluaciones concurrentes. Solo aplica a inscripciones ACTIVAS; un periodo cerrado se congela (409 `term_closed`). Se escribe **un** evento de auditoría por ejecución que cambió algo (`analytics.alerts_recalculated` con ids y conteos, nunca contenido); una ejecución sin cambios no audita ni crea filas (solo avanza `evaluated_at`). **Ventana de consistencia:** las alertas guardadas reflejan el último recálculo; no hay recálculo automático ni programador (nada dispara el recálculo al capturar una nota, cerrar una sesión o resolver una solicitud). Las `signals` de `/students/{id}` y `signals_now` de `/groups/{id}` se calculan en vivo con los mismos datos y reglas, útiles para detectar alertas desactualizadas. Un cambio de alumno de grupo o de tutor se refleja al recalcular el grupo afectado.

Errores: 400 `invalid_body` · 401 · 403 `forbidden` · 404 `student_not_found`, `group_not_found`, `enrollment_not_found`, `alert_not_found` · 409 `term_closed` · 422 `invalid_filter`, `invalid_paging` (`limit` 1–200), `group_id_required`, `invalid_group_id`, `invalid_student_id`.

**Migración `0012`** (la tabla `alerts` de 0004 no tenía contexto académico, forma de identificar una condición ni fechas): añade `group_id`, `condition_key`, `updated_at`, `evaluated_at`, `resolved_at`, `CHECK` de coherencia `RESOLVED ⇔ resolved_at` y de tipos de regla conocidos, el índice único parcial `alerts_one_open_per_condition_idx` y un índice `(group_id, status)`. Probada en BD vacía y como upgrade con una alerta previa.

**Limitaciones y decisiones abiertas de Analytics**
- Los umbrales (3 faltas, ventanas de 5, 20 puntos) son propuestas; falta que la institución defina umbrales oficiales, plazos de justificación y criterios de seguimiento mínimo.
- No hay `acknowledge` de alertas (el estado `ACKNOWLEDGED` existe en el esquema y se respeta, pero ningún endpoint lo asigna), ni recálculo automático, ni notificaciones.
- El DIRECTOR no está acotado por carrera (el modelo no lo relaciona). TEACHER y STUDENT no tienen vista de Analytics.
- Pendientes de Tutoring (acuerdos, próxima revisión, estado) no existen como datos, así que no hay métricas de ellos.
- Los GET de grupo cargan los hechos del grupo (6 consultas constantes, acotadas por grupo); `/overview` usa agregados SQL por grupo. Si un grupo creciera mucho habría que medir antes de añadir vistas materializadas.

Errores: `{"error":{"code","message","request_id"}}` — 400 cuerpo inválido, 422 validación, 401, 403, 404, 409, 429 (con `Retry-After`), 500.

## Estructura
```
cmd/{api,migrate,seed}   internal/{app,platform,identity,academic,grades,attendance,justifications,tutoring,analytics,audit}   migrations/
```
Cada módulo: `domain / application / ports / adapters`.

## Decisiones de seguridad y modelo

**Extensiones al diccionario de datos original** (decididas y conservadas):
- `users.must_change_password` — extensión de seguridad necesaria para implementar de forma segura el reset administrativo. El ADMIN fija una contraseña temporal, la cuenta queda con `must_change_password = true` y solo puede usar `me`, `logout` y cambio de contraseña (el resto responde 403 `password_change_required`) hasta que la cambia; entonces vuelve a `false`. Ni la contraseña ni su hash se devuelven nunca.
- `users.is_active`, `auth_sessions.revoked_reason` y las columnas `late_after_minutes` / `lates_per_absence` de `attendance_sessions` (defaults 15 y 3, ambas enteros > 0; formalizan una regla que el documento marcaba como configurable pero no modelaba).

**Modelo**: `curriculum_subjects` tiene PK compuesta `(career_id, subject_id, level)` y `groups.level` es SMALLINT NOT NULL (migración `0006`). `academic_terms.status` (`draft` por defecto / `active` / `closed`) es la única fuente del estado del periodo; no se impone "un solo periodo `active`" (el modelo oficial solo define draft/active/closed). `groups.tutor_id`: el tutor se asigna al grupo, no por alumno.

**Sesiones**
- Cambiar contraseña exige la contraseña actual, conserva la sesión desde la que se hizo y revoca todas las demás. El reset de ADMIN revoca todas.
- Cada sesión revocada guarda su motivo: `ROTATED`, `LOGOUT`, `PASSWORD_CHANGED`, `PASSWORD_RESET`, `REUSE_DETECTED`, `REMOTE_LOGOUT`, `MFA_CHANGED`, `MFA_RESET`, `PASSWORD_RECOVERED`.
- **Vigencia**: el access token dura 15 min; la ventana de inactividad del refresh token es `REFRESH_TOKEN_TTL` (7 días, se renueva en cada refresh) y el inicio de sesión tiene un **tope absoluto** `SESSION_ABSOLUTE_TTL` (30 días) que ningún refresh mueve (`auth_sessions.absolute_expires_at`, migración 0013). La sesión termina en lo primero que ocurra.
- Un refresh token revocado siempre da 401. **Solo** un token `ROTATED` presentado después de 10 s (periodo de gracia para reintentos/doble pestaña) se considera reutilización: se revocan las sesiones activas del usuario y se audita `identity.refresh_reuse_detected`. Un token cerrado por logout o cambio de contraseña nunca afecta a otras sesiones.

**Rate limiting de login** (en memoria, por proceso): se limitan los fallos por cuenta+IP (5) y por IP (150, holgado a propósito porque toda la red universitaria puede salir por una misma IP pública/NAT) en 15 min (`LOGIN_*` en `.env.example`), siempre *antes* de consultar al usuario, así que cuentas existentes e inexistentes se comportan igual (429 + `Retry-After`). La cuenta se combina con la IP para que un tercero no pueda bloquear a la víctima. No almacena contraseñas. Con más de una instancia habría que sustituirlo (puerto `ports.LoginLimiter`).

**Auditoría actual** (`audit_logs`, sin secretos): `identity.user_created`, `identity.password_changed`, `identity.password_reset`, `identity.logout`, `identity.refresh_reuse_detected`, `identity.mfa_enrollment_started|enabled|disabled|reset|backup_code_used|backup_codes_regenerated`, `identity.session_revoked`, `identity.other_sessions_revoked`, `identity.recovery_requested`, `identity.password_recovered`, `identity.phone_verification_sent|verified|removed`, `identity.secret_question_set|removed` (ninguno lleva códigos, secretos, tokens ni números telefónicos). No se audita el login exitoso (cada sesión ya queda en `auth_sessions` con IP y user-agent, y sería mucho volumen) ni el login fallido (lo cubren el rate limit y el log de acceso).

## Limitaciones conocidas
- El rate limiting es por proceso; no protege contra un ataque distribuido sobre una cuenta desde muchas IPs.
- Migraciones solo hacia adelante.
- Las nuevas pruebas de MFA/sesiones/recuperación aún no han corrido en GitHub Actions (se ejecutarán en el Pull Request); el historial previo del CI no se verificó desde este entorno.
- La entrega real por SMTP y Twilio **no** se ha verificado (ver *Recuperación de contraseña*).
- No hay endpoint de consulta de auditoría.
- Datos de prueba: solo ficticios (matrículas tipo `10000001`).
- No se ha validado un despliegue real: TLS, proxy, rangos de red, respaldos y monitoreo dependen de la infraestructura de la institución. Este repositorio **no** afirma estar "listo para producción".
- Integridad entre módulos en SQL: que la unidad pertenezca a la materia de la inscripción (Grades), que el registro de asistencia pertenezca a la asignación de su sesión, etc., se garantiza en la capa de aplicación con transacciones y bloqueos (probados), no con claves foráneas compuestas; una escritura manual en la base podría saltárselo.
- Las ausencias generadas al cerrar una sesión usan `method = MANUAL` (el esquema exige un método) y `recorded_by` = quien cerró; se distinguen de una captura humana por `absences_created` en la respuesta del cierre y por la auditoría `attendance.session_closed`. Una columna de origen exigiría una migración futura.
- No hay antivirus para las evidencias ni barrido de archivos huérfanos (ver Justifications).
