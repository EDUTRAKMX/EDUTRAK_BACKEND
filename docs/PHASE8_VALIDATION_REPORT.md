# Informe de validación — Fase 8 (backend)

> Rama `feat/backend-integration-contracts` sobre `origin/master` `eb576de`. Todos los resultados son de ejecuciones reales en este equipo; lo que no pudo ejecutarse se indica. **No hay operaciones de escritura en Git** y **el frontend permaneció intacto** (`master` `365ffb2`, árbol limpio antes y después).

## 1. Entorno
- Windows 11, Go 1.27.1 `windows/amd64`, CGO activo (`gcc` MSYS2 ucrt64), Docker Desktop 29.4.0.
- PostgreSQL de pruebas: contenedor **desechable** `postgres:16-alpine` (sin volumen, `tmpfs`, `127.0.0.1:5544`, credenciales ficticias locales), el mismo motor que usa CI. **No** se usó ninguna base real o de producción ni el volumen `edutrak_pg` de `docker-compose.yml`. Variable: `TEST_DATABASE_URL` (cada prueba crea y elimina su propio esquema). El contenedor se detuvo al terminar.

## 2. Comandos, códigos de salida y resultados

| Comando | Antes (línea base) | Después |
|---|---|---|
| `go version` | go1.27.1 | — |
| `gofmt -l .` | 92 archivos, **solo por CRLF** del checkout de Windows (con `\r` eliminado: 0) | Los 21 archivos Go nuevos o modificados en esta fase: 0 diferencias reales (se aplicó `gofmt -w` solo a 2 archivos propios de pruebas) |
| `go vet ./...` | exit 0 | exit 0 |
| `go build ./...` | exit 0 | exit 0 |
| `go mod tidy` + `git diff go.mod go.sum` | — | sin cambios (no se añadió ninguna dependencia) |
| `go test ./... -count=1 -coverprofile` (con PostgreSQL) | exit 0 · **712** pruebas (con subpruebas) · 0 fallidas · 0 omitidas · 4 min 08 s · cobertura **43.7 %** | exit 0 · **782** pruebas · 0 fallidas · 0 omitidas · cobertura **44.3 %** |
| `go test ./... -race -count=1` | exit 1 (limitación del entorno, ver §5) | exit 1 (la misma limitación); **739** pruebas pasan bajo `-race` + las **43** del paquete afectado, que pasan al ejecutar su binario `-race` a mano = **782** |
| Migraciones dos veces + `cmd/seed demo` dos veces (paso de CI, sobre base **nueva** `edutrak_migrate_check` del mismo contenedor) | — | `migrate` exit 0 ×2 (la segunda sin aplicar nada); `seed demo` exit 0 ×2 (la segunda: «demo data already present; nothing to do»); 12 migraciones |
| `docker build` (paso de CI) | — | exit 0 (imagen 61.8 MB; se eliminó después la etiqueta temporal creada) |
| `git diff --check` | — | exit 0 (solo el aviso LF→CRLF propio de `core.autocrlf`) |

Las suites de pruebas se ejecutaron en secuencia (nunca dos a la vez contra la misma base). Los pasos de `migrate`/`seed demo` se ejecutaron sobre una base distinta (`edutrak_migrate_check`) mientras corría la suite con `-race`; no compartían esquema.

## 3. Resultados por módulo (pruebas con subpruebas, `go test ./...` sin `-race`)

| Módulo | Antes | Después | Nuevas | Fallidas |
|---|---:|---:|---:|---:|
| Identity (domain, application, adapters http/postgres/ratelimit/security) | 94 | 133 | +39 | 0 |
| Academic | 98 | 110 | +12 | 0 |
| Attendance | 80 | 80 | 0 | 0 |
| Grades | 63 | 63 | 0 | 0 |
| Justifications | 76 | 76 | 0 | 0 |
| Tutoring | 35 | 35 | 0 | 0 |
| Analytics | 26 | 26 | 0 | 0 |
| Plataforma (config, database, httpx, netx) | 104 | 104 | 0 | 0 |
| Integración HTTP ↔ PostgreSQL (`internal/app`) | 136 | 155 | +19 | 0 |
| **Total** | **712** | **782** | **+70** | **0** |

**Regresiones: ninguna.** Se ejecutaron de nuevo, sin cambiar ninguna expectativa existente, las pruebas de los siete módulos: inicio de sesión, autorización, cambio de contraseña, periodos, grupos, inscripciones, asignaciones, sesiones de asistencia, check-in QR, calificaciones, aprobación de justificantes, seguimientos y recálculo de alertas (incluidos los recorridos completos de `internal/app/e2e_journeys_integration_test.go` y la prueba de contrato OpenAPI). Los únicos cambios en archivos de pruebas **existentes** fueron aditivos: pasar la nueva dependencia `Directory` al construir el servicio de Identity (`fakes_test.go`, `integration_test.go`), añadir `ListDirectory` al doble HTTP (`handler_test.go`) y `ListForScope` al almacén en memoria de Academic (`fakes_test.go`). No se eliminó ni debilitó ninguna prueba.

## 4. Pruebas nuevas

| Archivo | Capa | Qué comprueba |
|---|---|---|
| `internal/identity/domain/directory_test.go` | dominio | valores por defecto (activos, 50), recorte del texto, filtros inválidos (`ADMIN`/`DIRECTOR`/rol desconocido, estado, texto >100, caracteres de control), paginación inválida |
| `internal/identity/application/directory_test.go` | casos de uso | solo DIRECTOR (ADMIN, profesor, tutor, alumno y principal vacío → `forbidden`); un usuario DIRECTOR+ADMIN sí; la autorización precede a la validación; varios roles = una entrada y sin rol ADMIN; filtro de estado; paginación y total; vacío |
| `internal/identity/adapters/http/directory_test.go` | handler | 401 sin token/inválido; 403 para los cuatro roles restantes y para cambio de contraseña pendiente; **campos exactos** de la respuesta y ausencia de términos sensibles (`password`, `hash`, `token`, `email`, `session`, `must_change`); lectura de parámetros; 422 con código estable (`invalid_paging`/`invalid_filter`, incluido `limit=0`); métodos no GET → 405 |
| `internal/identity/adapters/postgres/directory_integration_test.go` | **PostgreSQL real** | solo roles académicos, activos por defecto, sin duplicados con varios roles, orden por apellido; ADMIN/DIRECTOR jamás expuestos; filtro por rol/estado; búsqueda sin distinguir mayúsculas por nombre+apellido, apellido+nombre y número; `%`, `_` y `\` literales; **intentos de inyección SQL**; paginación estable y completa (+ total constante, offset fuera de rango); orden determinista con nombres repetidos; base vacía; sin fuga de hash/correo |
| `internal/academic/application/relevant_terms_test.go` | casos de uso | alcance por relación para DIRECTOR/profesor/tutor/alumno; sin relación = lista vacía (nunca error ni periodo arbitrario); inscripción dada de baja sin vínculo; ADMIN solo → `forbidden`; ADMIN+profesor conserva solo el alcance de profesor; filtro de estado válido/ inválido; **varios periodos activos devueltos**; la lectura no abre `ListTerms/GetTerm/CreateTerm/ActivateTerm/CloseTerm` |
| `internal/app/phase8_contracts_integration_test.go` | **HTTP → PostgreSQL**, validado contra `api/openapi.yaml` | Directorio: 401; 403 para admin, profesores, tutores y alumnos incluso con filtros inofensivos; el director obtiene personas académicas sin duplicados ni roles ADMIN; campos exactos y sin secretos; filtros y paginación; 422; director con contraseña por cambiar → `password_change_required`; endpoints de Identity sin cambios. Periodos: 401; director = todos en orden; profesor/tutor/alumno = solo su periodo; sin relación = `{"data":[]}`; ADMIN → 403; filtro y validación; **dos periodos activos a la vez**; pérdida inmediata de contexto (tutor sustituido, alumno dado de baja); ninguna operación administrativa se abre; `/terms/{id}` sigue dando 404 para id inexistente |

**Comprobación de que las pruebas detectan fallos (mutaciones temporales, revertidas):** (1) abrir `ListDirectory` también a `TEACHER` hizo fallar las pruebas de aplicación e integración del directorio; (2) forzar `Scope.All` en `ListRelevantTerms` hizo fallar las de aplicación e integración de periodos. El código se restauró y se verificó con `git diff`.

### Pruebas de autorización (resumen)
Directorio: 401 (2 variantes de token), 403 × (admin, profesor ×2, tutor ×2, alumno ×2) × 3 filtros, director con cambio de contraseña pendiente. Periodos: 401, 403 de ADMIN, y 403 en **todas** las operaciones administrativas de periodos para profesor, tutor, alumno y ADMIN después de habilitar la lectura relevante.

### Pruebas PostgreSQL
Las dos consultas nuevas se verifican contra PostgreSQL 16 real (no con dobles): directorio (adaptador y HTTP) y periodos relevantes (HTTP). Cobertura medida con `-coverpkg` sobre el código nuevo: `ListRelevantTerms` 100 %, `ListDirectory` (caso de uso) 100 %, `Normalize` 100 %, `directoryFilter` 100 %, `listDirectory` 94 %, `ListDirectory` (SQL) 89 %, `ListForScope` (SQL) 87 %; lo no cubierto son ramas de error de la base de datos.

## 5. Cobertura antes y después
- Total de sentencias (`go tool cover -func`, igual que CI: cada paquete mide solo sus propias pruebas): **43.7 % → 44.3 %**.
- Los adaptadores HTTP/PostgreSQL de Academic, Grades, Justifications, Tutoring y Analytics aparecen con 0 % en el cálculo por paquete porque su comportamiento se ejercita desde `internal/app`; por eso la cifra global es modesta aunque los recorridos estén cubiertos (p. ej. `ListForScope`, 0 % por paquete y 87 % con `-coverpkg`).
- Artefactos locales: `coverage-phase8-before.out` y `coverage-phase8-after.out` (ignorados por Git mediante `*.out`).

## 6. Limitaciones del entorno y pruebas que no pudieron ejecutarse como están definidas
1. **`go test ./... -race` termina con exit 1 en este equipo, antes y después de los cambios**, únicamente por el paquete `internal/justifications/application`: Windows bloquea el `.exe` de pruebas recién generado con el detector de carreras («Acceso denegado» o «archivo en uso») de forma intermitente, sin relación con el código. Todos los demás paquetes pasan con `-race` (739 pruebas). Ese paquete **sí se ejecutó con `-race`**: se compiló con `go test -c -race -o <otra ruta>` y se ejecutó el binario (`PASS`, exit 0, 43 pruebas). En CI (Linux) el comando entero debe terminar en 0.
2. Los pasos de CI de `gofmt` y `go mod tidy` se reprodujeron localmente con la salvedad de los finales de línea (ver §2). `docker build` y `migrate`/`seed demo` sí se ejecutaron.
3. No se ejecutó el backend contra el frontend real (la integración HTTP del frontend no existe aún). Los contratos nuevos están validados contra OpenAPI con respuestas reales del handler completo.
4. No se midió rendimiento con grandes volúmenes: el filtro de texto del directorio es un `ILIKE '%…%'` sin índice (adecuado para el volumen institucional; ver `BACKEND_INTEGRATION_PREPARATION.md` §8.3 para el índice `pg_trgm` si hiciera falta).
5. Bajo `-race` se ejecutaron también las 155 pruebas de integración de `internal/app` (incluidas las nuevas) sin carreras de datos detectadas; el detector solo observa los caminos que las pruebas recorren.

## 7. Pendientes
- Aprobación de las decisiones del plan de autenticación (`HTTP_AUTH_INTEGRATION_PLAN.md` §4) antes de la Fase 9.
- Decisiones institucionales D-02, D-09, D-13, D-15, D-16, D-18, D-19 y D-26 (`BACKEND_INTEGRATION_PREPARATION.md`).
- Tipado de las respuestas libres de OpenAPI y `required` en los esquemas principales (recomendado antes de generar un cliente).
- Integración en el frontend de `GET /api/users` y `GET /api/academic/terms/relevant` (fases del frontend, no de esta fase).
