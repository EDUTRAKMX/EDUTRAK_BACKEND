# Preparación del backend para la integración con Angular (Fase 8)

> Rama `feat/backend-integration-contracts` (parte de `origin/master` `eb576de`). Documento de **seguimiento y resultado** de la Fase 8: se actualiza al cerrar cada bloque. Frontend de referencia (solo lectura): `EDUTRAK_FRONTEND` `master` `365ffb2` (Fase 7). **No se ha realizado ninguna operación de escritura en Git.**

## Seguimiento por bloques

| Bloque | Estado | Resumen |
|---|---|---|
| 8.1 Auditoría inicial | ☑ | Git verificado en ambos repositorios; línea base contra un PostgreSQL desechable: 712 pruebas, 0 fallos, cobertura 43.7 %; `-race` con una limitación de entorno documentada. |
| 8.2 Análisis de contratos | ☑ | Las 26 discrepancias contrastadas con el código; 5 correcciones al informe del frontend; bloqueadores: D-05 y D-12 (resueltos aquí) y la autenticación HTTP del frontend. |
| 8.3 D-05 | ☑ | `GET /api/users` (solo DIRECTOR), paginado, sin datos sensibles, con pruebas en 4 capas y PostgreSQL real. |
| 8.4 D-12 | ☑ | `GET /api/academic/terms/relevant` (cualquier rol académico, por relación); varios periodos activos permitidos; permisos administrativos intactos. |
| 8.5 Autenticación y seguridad | ☑ | Auditoría de Identity y plan de la Fase 9 (`HTTP_AUTH_INTEGRATION_PLAN.md`); sin cambios de código. |
| 8.6 Contratos de los demás módulos | ☑ | Matriz de autorización y revisión de Attendance, Grades, Justifications, Tutoring y Analytics; el profesor no necesita ninguna operación nueva (§Item 9). |
| 8.7 OpenAPI y documentación | ☑ | OpenAPI (76 operaciones), `FRONTEND_INTEGRATION.md`, README y los tres documentos de la fase. |
| 8.8 Validación integral | ☑ | 782 pruebas, 0 fallos, cobertura 44.3 %, `go vet`/`build`/`tidy`, `migrate`×2, `seed`×2 y `docker build` correctos; `-race` con la limitación de Windows (ver `PHASE8_VALIDATION_REPORT.md`). |

**Punto de continuación:** Fase 8 completa a falta de revisión y de los commits del usuario. Siguiente: esperar autorización para la Fase 9 (autenticación HTTP) y aprobar las decisiones del §4 de `HTTP_AUTH_INTEGRATION_PLAN.md`.

## 8.1 Estado inicial (línea base, antes de cualquier cambio)

Entorno: Windows 11, Go 1.27.1 (`go1.27.1 windows/amd64`), CGO activo con `gcc` (MSYS2 ucrt64), Docker Desktop 29.4.0. PostgreSQL de pruebas: contenedor **desechable** `postgres:16-alpine` (sin volumen, `tmpfs`, puerto `127.0.0.1:5544`, credenciales ficticias locales); no se usó ninguna base real ni de producción y no se tocó el volumen `edutrak_pg` de `docker-compose.yml`.

| Comprobación | Resultado |
|---|---|
| `git status` / rama / `HEAD` | rama `feat/backend-integration-contracts`, `HEAD` = `origin/master` = `eb576de`, árbol limpio, sin merge/rebase en curso, 0 commits adelantados |
| `go vet ./...` | exit 0 |
| `go build ./...` | exit 0 |
| `gofmt -l .` | 92 archivos listados, **todos por finales de línea CRLF** del checkout en Windows (`core.autocrlf=true`); con los `\r` eliminados `gofmt -l` no marca ninguno. En CI (Linux) el resultado es limpio. No es una deuda de formato real |
| `go test ./... -count=1 -coverprofile` (con `TEST_DATABASE_URL`) | exit 0; **712 pruebas (incluye subpruebas), 0 fallidas, 0 omitidas** (las de PostgreSQL se ejecutaron); 4 min 08 s; **cobertura 43.7 %** de sentencias (`go tool cover -func`, cálculo por paquete propio, igual que CI: las rutas ejercidas solo por `internal/app` no suman a los paquetes de adaptadores) |
| `go test ./... -race -count=1` | **exit 1 por una limitación del entorno**, no del código: en `internal/justifications/application` el `.exe` de pruebas con detector de carreras no pudo ejecutarse («Acceso denegado» / «archivo en uso», bloqueo de Windows sobre el binario recién generado, intermitente y específico de ese paquete). Los otros 18 paquetes con pruebas pasan con `-race`. Ese paquete **pasa** compilando con `go test -c -race` a otra ruta y ejecutando el binario |
| Paquetes sin pruebas propias | `cmd/api`, `cmd/migrate`, `cmd/seed`, adaptadores HTTP/PostgreSQL de Academic, Analytics, Grades, Justifications y Tutoring (cubiertos por `internal/app`), `platform/apperr`, `platform/logging`, `dbtest`, puertos |
| Workflow de CI (`backend-ci.yml`) | gofmt, `go mod tidy` sin cambios, vet, build, `go test ./... -race -count=1 -timeout 25m -coverprofile=coverage.out` contra PostgreSQL 16, migraciones dos veces + `cmd/seed demo` dos veces, `docker build`. Reproducible localmente salvo `docker build` y el paso de seed (ver 8.8) |
| Archivos temporales | `coverage.out`, `coverage-phase8-*.out` (regla `*.out`), `tmp/` y `*.exe`/`*.test` están ignorados por Git (verificado con `git check-ignore`); no formarán parte de ningún commit |

## 8.2 Auditoría de las 26 discrepancias (D-01 … D-26)

Fuente: `BACKEND_CONTRACT_GAP_ANALYSIS.md` del frontend (Fase 7). **Cada fila se contrastó con el código Go**, no solo con el informe. Clases: **1** bloqueador de integración · **2** adaptación de contrato/DTO · **3** mejora funcional posterior · **4** solo demostrativa · **5** decisión institucional pendiente · **6** fuera del alcance actual. «Back/Front» = requiere cambio en ese repositorio. Estado de Fase 8: **R** resuelto aquí, **D** documentado para su fase.

| ID | Funcionalidad (módulo) | Estado verificado en el código | Prio | Clase | Bloquea | Back | Front | Decisión | Solución recomendada · fase |
|---|---|---|---|---|---|---|---|---|---|
| D-01 | Escala de calificaciones (Grades) | Backend 0–100, 2 decimales, NA <80, SA <90, DE <100, AU =100; coincide con el frontend (verificado en `Score.Category`). Solo Figma dice 0–10 | P3 | 6 | No | No | No | No | Actualizar Figma. Sin fase de código |
| D-02 | Varios periodos activos (Academic) | **Verificado: el backend permite varios `active` a la vez** (transición `draft→active` sin comprobar otros; el índice de «periodo vigente» se eliminó en la migración 0005; decisión registrada en `CLAUDE.md`). El análisis del frontend lo describía como «una activación por transición», impreciso. Ahora hay prueba que lo fija | P2 | 5 | No | No | Sí (no asumir uno) | Sí | Mantener la regla; el cliente decide qué mostrar (`FRONTEND_INTEGRATION.md`). D-12 no elige. Fase 9/10 (shell) |
| D-03 | Tutor al crear grupo (Academic) | Opcional en el backend (`tutor_id` puede omitirse; verificado en pruebas de integración) | P3 | 2 | No | No | Ya alineado | No | Alinear Figma. — |
| D-04 | Editar/eliminar periodo (Academic) | No existen rutas (solo crear, listar, leer, activar, cerrar) | P3 | 6 | No | No | No | Sí | Fuera del MVP |
| D-05 | Directorio de usuarios para el Director (Identity) | **No existía** ningún listado. (El informe decía que `GET /api/admin/users` existía solo para ADMIN: **no**, solo hay `POST`.) Resuelto con `GET /api/users` | **P1** | **1** | Sí → **resuelto en el backend** | **R** | Sí: `DirectoryRepository` HTTP | No | Implementado en Fase 8. Frontend: Fase 10 (Director) |
| D-06 | Alumnos de un grupo / asignación (Academic) | Existe: `GET /groups/{id}/enrollments` (DIRECTOR y tutor del grupo) y `GET /teaching-assignments/{id}/students` (DIRECTOR y profesor titular); el alumno ve lo suyo en `GET /subject-enrollments` | P3 | 2 | No | No | Sí (usar las rutas) | No | Sin cambios de backend (ver §Item 9). Fases 10–12 |
| D-07 | Baja de alumnos (Academic) | El estado `WITHDRAWN` existe en el esquema, **sin endpoint** para darlo | P3 | 3 | No | Sí | Sí | Sí | Endpoint de baja si la institución lo requiere. Posterior |
| D-08 | Editar/eliminar horarios (Academic) | Solo `POST` y `GET`; el traslape solo se valida **dentro de la misma asignación** | P2 | 3 | No | Sí | Sí | Sí | `PATCH/DELETE` de horarios; regla de traslape entre asignaciones del grupo/docente es decisión. Posterior |
| D-09 | Recesos y jornadas (Academic) | No hay entidad; un horario es día + hora + aula | P2 | 5 | No | Quizá | Sí | Sí | Definir si es política de UI o dato institucional |
| D-10 | NFC (Attendance) | `method` NFC previsto en el esquema, **sin implementación ni endpoint** | P3 | 6 | No | — | Demo | Sí | Fuera de alcance |
| D-11 | Registro masivo de asistencia (Attendance) | Solo captura individual (`POST /sessions/{id}/manual`) | P2 | 3 | No | Opcional | Sí | No | Aceptar N llamadas (el cierre ya crea las faltas) o endpoint masivo posterior |
| D-12 | Periodo para los 4 roles (Academic) | **Verificado: `ListTerms`/`GetTerm` exigen DIRECTOR → 403 para el resto.** Resuelto con `GET /api/academic/terms/relevant` | **P1** | **1** | Sí → **resuelto en el backend** | **R** | Sí: usarlo en el topbar | No | Implementado en Fase 8. Frontend: Fase 9/10 |
| D-13 | Promedios y estados (Grades/Analytics) | **No hay promedio final ni estado de materia** (política no confirmada; decisión registrada). Hay conteos (`na_units`, `pending_units`) | P2 | 5 | No | No | Sí (no inventar cifras) | Sí | Definir reglas académicas; hasta entonces rotular como simulado/ocultar |
| D-14 | Tutor: asistencia y alertas por alumno (Tutoring/Analytics) | `GET /tutoring/students` no trae asistencia ni alertas, **pero** `GET /analytics/groups/{id}` trae por alumno `attendance_pct`, `unjustified_absences`, `effective_absences`, `na_units`, `pending_units`, `pending_justification_requests`, `followups_count` y `signals`. Composición = **1 + G llamadas (G = grupos)**, no N+1 por alumno | P2 | 2 | No | No (opcional: resumen) | Sí (componer) | No | Componer en el frontend. Fase 13 (Tutor) |
| D-15 | Campos de seguimiento (Tutoring) | Una sola `note` (≤ 4000) + `followup_date`; append-only | P2 | 5 | No | Quizá | Sí | Sí | Conservar la convención de composición o definir campos |
| D-16 | «Próxima revisión» (Tutoring) | No existe campo ni «pendientes» | P2 | 5 | No | Sí | Sí | Sí | Campo en backend o retirarlo de la UI |
| D-17 | Tendencias y series (Analytics) | Existe `attendance_trend` por materia (ventana reciente vs previa, `drop_points`); **no hay series temporales** ni variaciones por grupo | P2 | 3 | No | Sí (si se quieren series) | Sí | Sí | Calcular en cliente solo lo derivable o ampliar Analytics. Posterior |
| D-18 | Severidad y resolución de alertas (Analytics) | Estados `OPEN/ACKNOWLEDGED/RESOLVED` existen en el esquema, pero **ninguna operación pública los cambia**: `RESOLVED` lo fija el recálculo cuando la condición deja de cumplirse. **No hay severidad** | P1 | 5 | No | Sí (si se aprueba) | Sí | **Sí** | No inventar severidad ni resolución manual. Definir antes de Fase 13 |
| D-19 | Evidencia obligatoria (Justifications) | **Opcional por configuración** (`JUSTIFICATION_EVIDENCE_REQUIRED`, por defecto `false`); si es obligatoria, 422 `evidence_required`. **El valor no se expone en la API**: el cliente no puede saberlo de antemano | P3 | 5 | No | Opcional (exponer) | Sí | Sí | Decidir si es obligatoria; el frontend debe tratar el 422. Fase 12 |
| D-20 | Tipos de archivo (Justifications) | PDF/JPG/PNG por contenido; WebP no | P3 | 6 | No | No | No | No | Alinear Figma |
| D-21 | Código legible `JUS-xxxx` (Justifications) | Solo UUID | P3 | 3 | No | Sí | Sí | Sí | Número de solicitud en backend. Posterior |
| D-22 | QR con cámara (Attendance) | El backend entrega `token` y `expires_at`; el contenido del QR lo define el cliente. El check-in es `POST` con el token | P2 | 3 | No | No | Sí | No | Escáner en el cliente tras la integración. Fase 12 |
| D-23 | Red institucional (Attendance) | Solo el backend valida (`ALLOWED_NETWORKS` + `TRUSTED_PROXIES`); 403 `network_not_allowed` | P2 | 2 | No | No | Sí (mensaje) | No | Mensaje al alumno; pruebas con proxy real. Fase 12 |
| D-24 | Ventana de Analytics (Analytics) | **Backend: todas las sesiones cerradas** para la asistencia y ventana de 5 (config) para la tendencia y las alertas. **El mock ya se alineó en la Fase 7** (`facts.all`) | P2 | 2 | No | No | Hecho en mock | No | Sin acción de backend |
| D-25 | Marcadores del Director (Analytics/Alertas/Asignaciones/Auditoría) | Analytics y alertas existen para DIRECTOR (lectura); **no hay endpoint público de auditoría** ni «asignaciones de tutores» como vista | P2 | 3 | No | Solo auditoría | Sí | Sí | Diseñar las vistas; auditoría pública fuera del alcance. Fase 11 |
| D-26 | Umbrales de alertas (Analytics) | 3 faltas, ventana 5, caída 20 pp: **configurables por entorno** (`ANALYTICS_*`) y documentados como propuestas del MVP | P2 | 5 | No | No (no se modifican) | Rotular | **Sí** | Validación institucional antes de producción |

### Bloqueadores
1. **D-05** — **resuelto en el backend** (Fase 8). Falta el repositorio HTTP en Angular.
2. **D-12** — **resuelto en el backend** (Fase 8). Falta usarlo en el shell de Angular.
3. **Autenticación HTTP real** en Angular (sin token ninguna llamada funciona): no es un defecto del backend; plan en `HTTP_AUTH_INTEGRATION_PLAN.md`.

**Ningún otro bloqueador imprescindible** se detectó. Hay **decisiones institucionales** que no bloquean el código pero sí la presentación de ciertas cifras: D-02, D-09, D-13, D-15, D-16, D-18, D-19, D-26.

### Correcciones al informe del frontend (para que no se propaguen)
- `GET /api/admin/users` **no existe** (solo `POST`).
- El cambio de contraseña es `PATCH /api/auth/password`, no `PUT/POST`.
- D-02: el backend **sí permite** varios periodos activos (no una sola activación).
- D-14: no es N+1 por alumno: `GET /analytics/groups/{id}` trae las columnas por alumno en una llamada por grupo.
- D-18: `ACKNOWLEDGED` y `RESOLVED` existen como estados; lo que falta es la **operación** que los cambie manualmente.

## 8.3 D-05 — Directorio académico (implementado)

**¿Se podía reutilizar algo?** No. Identity solo ofrecía `POST /api/admin/users` y `PUT /api/admin/users/{id}/password` (ADMIN), y Academic solo tiene un `UserDirectory.Find(id)` interno para validar referencias. `GET /api/academic/groups/{id}/enrollments` e `…/teaching-assignments/{id}/students` listan alumnos *ya asignados*, no candidatos; los tutores y profesores candidatos no se pueden obtener por ninguna ruta.

### Contrato
`GET /api/users` — **solo DIRECTOR** (ADMIN, TEACHER, TUTOR, STUDENT y anónimos no acceden).

| Parámetro | Tipo | Notas |
|---|---|---|
| `role` | `TEACHER` \| `TUTOR` \| `STUDENT` | Opcional. `ADMIN`/`DIRECTOR` o cualquier otro valor → 422 `invalid_filter` |
| `status` | `active` (defecto) \| `inactive` \| `all` | Otro valor → 422 `invalid_filter` |
| `q` | texto ≤ 100 caracteres | Nombre (nombre+apellidos o apellidos+nombre) o número institucional, sin distinguir mayúsculas; `%`, `_` y `\` son literales; caracteres de control → 422 |
| `limit` | 1–200 (50) | `0`, no numérico, negativo o >200 → 422 `invalid_paging` |
| `offset` | ≥ 0 (0) | negativo o no numérico → 422 `invalid_paging` |

Respuesta `200`: `{"data":[{id, institutional_number, first_name, last_name, roles[], is_active}], "total", "limit", "offset"}`. `total` cuenta las coincidencias antes de paginar; un `offset` pasado el final da `data: []` (no es un error). Orden: apellido, nombre, número institucional (único) ⇒ paginación estable (el orden de los textos sigue la *collation* de la base, pero siempre es determinista).

Ejemplo ficticio:
```http
GET /api/users?role=TUTOR&q=martin&limit=20
Authorization: Bearer <access_token del Director>

200 OK
{"data":[{"id":"00000000-0000-4000-8000-000000000051","institutional_number":"50000001",
          "first_name":"Tutora","last_name":"Martínez","roles":["TUTOR"],"is_active":true}],
 "total":1,"limit":20,"offset":0}
```
Errores: 401 sin/ con token inválido; 403 `forbidden` (cualquier otro rol, también con un `?role=` inofensivo) o `password_change_required`; 422 `invalid_filter`/`invalid_paging`.

### Qué NO devuelve (y por qué)
Sin correo (se deriva del número y no hace falta), sin `must_change_password`, sin hash, tokens ni datos de sesión, sin dirección/CURP/foto. `roles` solo contiene roles académicos: la pertenencia a ADMIN o DIRECTOR **no se revela** por esta vía. Solo aparecen cuentas con al menos un rol académico: un ADMIN puro o un DIRECTOR puro no figura.

### Decisiones técnicas
- **Módulo y ruta:** Identity (es el dueño de las cuentas) con ruta `/api/users`; el espacio `/api/admin/…` queda reservado a la administración de cuentas por ADMIN.
- **Capas:** `identity/domain/directory.go` (entrada, filtro y su validación `Normalize`) → puerto `ports.UserDirectory` → caso de uso `Service.ListDirectory` (decide la autorización **antes** de validar, de modo que un rol no autorizado no aprende nada del filtro) → consulta en `idpg.UserRepository.ListDirectory` → handler. `Deps.Directory` es obligatorio (el servicio no arranca sin él).
- **SQL:** parametrizado (`ANY($1)` para roles, `$2` para el estado, patrón `LIKE` escapado en Go); `EXISTS` evita duplicados por varios roles; roles agregados con una subconsulta correlacionada (sin N+1: 2 sentencias en total, página y total). Usa las tablas e índices existentes (`users`, `user_roles`, `roles`; `user_roles_role_id_idx`, la unicidad del número institucional). **Sin migraciones.** Rendimiento: el filtro de texto es un `ILIKE '%…%'` sin índice (secuencial sobre `users`); aceptable para el volumen de una institución (miles de cuentas); si creciera, se añadiría un índice `pg_trgm` en una migración nueva (no necesaria hoy).
- **Auditoría:** las lecturas no se auditan (igual que el resto de listados). **Logs:** el log de peticiones registra el método y la ruta, **no** la cadena de consulta, así que el texto de búsqueda no llega a los logs.
- **ADMIN:** el dominio no le otorga hoy ningún listado de personas ni acceso académico (`CLAUDE.md`); no se amplió. Si hiciera falta para resetear contraseñas, sería otra decisión.

### Limitación conocida (documentada, no resuelta)
El DTO de grupo trae `tutor_id` pero no el nombre del tutor. El frontend lo resolvía con el directorio completo del mock; con el contrato real deberá cargar los tutores (`role=TUTOR&status=all&limit=200`, paginando si `total > 200`) y cachear. Alternativa posterior (no autorizada): incluir un objeto `tutor` en el DTO de grupo.

## 8.4 D-12 — Periodos en el contexto académico (implementado)

**Verificado:** `ListTerms` y `GetTerm` ejecutan `requireDirector` ⇒ un PROFESOR, TUTOR o ALUMNO recibe **403** al llamar `GET /api/academic/terms`. El shell de Angular lo llamaría en los cuatro roles.

### Alternativas evaluadas
| | A. Abrir `/terms` (solo lectura) a todos | B. Operación «contexto de la sesión» | C. Periodos relevantes por relación |
|---|---|---|---|
| Qué expone | **Todos** los periodos de la institución | Un objeto de contexto nuevo (periodo + roles + grupos…) | Los periodos con un grupo relacionado con el usuario |
| Acceso horizontal | Sí (un alumno ve periodos ajenos, incluso en borrador) | No | No |
| Encaje con el código | Cambia la autorización del listado administrativo | Introduce un concepto nuevo sin base en el dominio | Reutiliza exactamente los predicados de `GET /groups` (`Scope`) |
| Elige «el» periodo | No | Tendría que elegirlo (p. ej. el activo) ⇒ arbitrario con varios activos | No: devuelve el conjunto |

**Decisión: C**, porque (1) respeta el principio de mínimo privilegio (cada rol ve solo los periodos en los que tiene un vínculo real), (2) reutiliza el mecanismo de alcance existente (`Scope` construido solo desde el principal), (3) no introduce un concepto nuevo y (4) no obliga al backend a elegir un periodo cuando la regla permite varios activos.

### Contrato
`GET /api/academic/terms/relevant[?status=draft|active|closed]` — cualquier rol académico (DIRECTOR, TEACHER, TUTOR, STUDENT); una cuenta que solo es ADMIN recibe 403.

| Rol | Periodos devueltos |
|---|---|
| DIRECTOR | todos (como `GET /terms`) |
| TEACHER | periodos con un grupo donde imparte una asignación |
| TUTOR | periodos con un grupo que **tutora ahora** (`groups.tutor_id`) |
| STUDENT | periodos con un grupo donde tiene inscripción `ACTIVE` |
| varios roles | unión, cada periodo una vez |
| sin relaciones | `{"data":[]}` — **no** se selecciona ningún periodo «por defecto» |

Respuesta: `{"data":[{id,name,start_date,end_date,status}]}`, más reciente primero. Sin paginación (acotado por las relaciones; misma convención que los demás listados de Academic).

```http
GET /api/academic/terms/relevant?status=active
Authorization: Bearer <access_token de un Profesor>

200 OK
{"data":[{"id":"00000000-0000-4000-8000-000000000041","name":"2026-1",
          "start_date":"2026-01-05","end_date":"2026-04-30","status":"active"}]}
```

### Permisos que NO cambian
`GET /terms`, `GET /terms/{id}`, `POST /terms`, `POST /terms/{id}/activate` y `…/close` siguen siendo **solo DIRECTOR** (hay pruebas negativas para PROFESOR, TUTOR, ALUMNO y ADMIN). La ruta literal `/terms/relevant` no oculta `/terms/{id}`: un id inexistente o no-UUID sigue dando 404 `term_not_found`. Los cambios de relación surten efecto al instante (un tutor sustituido pierde el periodo; un alumno dado de baja también), porque el alcance se evalúa en cada llamada.

### Varios periodos activos — guía para Angular
No se cambió la regla. El cliente decide: con `status=active`, si llega uno, mostrarlo; si llegan varios, mostrar el de `start_date` más reciente cuyo rango contenga hoy (o, si ninguno, el más reciente), **ofreciendo siempre ver el resto**; si no llega ninguno, estado vacío. Ver `docs/FRONTEND_INTEGRATION.md`.

### SQL
Una consulta con `EXISTS` sobre `groups` y los mismos predicados que `GroupRepository.List` ($1 usuario, $2 todos, $3 profesor, $4 tutor, $5 alumno, $6 estado opcional). Sin duplicados, sin N+1, sin migraciones; usa las claves foráneas e índices ya existentes de `groups`, `teaching_assignments` y `enrollments`.

## Item 9 — Lista de alumnos del profesor, tutor y alumno (sin cambios de backend)

| Necesidad | Operación existente | Quién | Notas |
|---|---|---|---|
| Alumnos de una asignación (captura de asistencia y calificaciones) | `GET /api/academic/teaching-assignments/{id}/students` | DIRECTOR y **profesor titular** de esa asignación (otro profesor → 403) | Cada fila trae `id` (= `subject_enrollment_id`), `student{id,institutional_number,first_name,last_name}`, `attempt_number`, `status` |
| Tabla de calificaciones de la asignación | `GET /api/teaching-assignments/{id}/grades` | profesor titular (solo sus intentos), tutor del grupo, DIRECTOR | Unidad por unidad, `grade: null` = sin captura |
| Resumen y sesiones de asistencia | `GET /api/attendance/teaching-assignments/{id}` | profesor titular, tutor del grupo, DIRECTOR | |
| Alumnos de un grupo (tutor/director) | `GET /api/academic/groups/{id}/enrollments` | DIRECTOR y **tutor actual** del grupo | El profesor **no** puede listarlas: no hay listado global de alumnos |
| «Mis alumnos» del tutor | `GET /api/tutoring/students` | TUTOR (sus grupos), DIRECTOR (todos) | |
| Mis inscripciones a materias (alumno) | `GET /api/academic/subject-enrollments` | STUDENT (las propias), profesor (sus asignaciones), DIRECTOR; **el tutor no** | `student_id` solo se respeta para el DIRECTOR |
| Horario | `GET /api/academic/schedules` | por relación | |

Conclusión: **no falta ninguna operación** para el profesor, el tutor ni el alumno; no se habilitó ningún listado global de alumnos.

## 8.5 Autenticación y seguridad (auditoría; sin cambios)

Detalle completo en `HTTP_AUTH_INTEGRATION_PLAN.md`. Resumen verificado:
- **Se integra directamente:** `login`, `me`, `logout` (con access token vigente), `password` (PATCH), manejo de `must_change_password`, errores por `code`.
- **Requiere adaptación del frontend:** refresh por el cuerpo (o cookie en Fase 9), restauración de sesión (la «pista» del mock desaparece), interceptores, renovación single-flight.
- **Hallazgos del backend para la Fase 9:** (1) `logout` exige un access token vigente: con el token vencido la sesión no se revoca; (2) el refresh viaja en el **cuerpo** y la sesión es **deslizante sin vigencia absoluta**; (3) solo el login tiene límite de intentos; (4) el límite por IP y la validación de red del QR dependen de `TRUSTED_PROXIES` correcto detrás de NGINX; (5) un `Content-Type` ausente se trata como JSON (relevante si se introducen cookies).
- **Recomendación:** refresh token en cookie `HttpOnly` + access token en memoria, con Angular y Go bajo el mismo origen detrás de NGINX. **No implementada**: decisión y alcance a aprobar para la Fase 9.
- **Sin regresiones:** ningún endpoint de autenticación se modificó. Las pruebas de Identity (dominio, aplicación, seguridad, limitador, adaptador PostgreSQL y HTTP) siguen en verde.

## 8.6 Contratos de los demás módulos (verificación contra el código)

### Matriz de autorización (verificada en `application/` de cada módulo)
Leyenda: ✔ permitido · ✖ 403 · «rel.» = solo con relación real con el recurso (se relee en cada llamada). **ADMIN no accede a expedientes académicos** (solo cuentas); la única lectura abierta a cualquier usuario autenticado, ADMIN incluido, son los catálogos de referencia (carreras, materias, unidades, plan de estudios).

| Operación | ADMIN | DIRECTOR | TEACHER | TUTOR | STUDENT |
|---|---|---|---|---|---|
| **Identity** `login`, `refresh` | público | público | público | público | público |
| `me`, `logout`, `PATCH password` | ✔ | ✔ | ✔ | ✔ | ✔ |
| `POST /admin/users`, `PUT /admin/users/{id}/password` | ✔ | ✖ | ✖ | ✖ | ✖ |
| `GET /users` (directorio, **nuevo**) | ✖ | ✔ | ✖ | ✖ | ✖ |
| **Academic** catálogos (GET) | ✔ | ✔ | ✔ | ✔ | ✔ |
| catálogos (POST) | ✖ | ✔ | ✖ | ✖ | ✖ |
| periodos `list/get/create/activate/close` | ✖ | ✔ | ✖ | ✖ | ✖ |
| `GET /terms/relevant` (**nuevo**) | ✖ | todos | rel. | rel. | rel. |
| grupos (list/get) | ✖ | todos | donde imparte | los que tutora | donde está inscrito |
| crear grupo, tutor, inscribir, asignaciones, horarios | ✖ | ✔ | ✖ | ✖ | ✖ |
| `GET /groups/{id}/enrollments` | ✖ | ✔ | ✖ | rel. (tutor actual) | ✖ |
| `GET /teaching-assignments` / `{id}` | ✖ | todas | las suyas | de sus grupos | las suyas |
| `GET /teaching-assignments/{id}/students` | ✖ | ✔ | rel. (titular) | ✖ | ✖ |
| `GET /subject-enrollments` | ✖ | ✔ | las suyas | ✖ | las propias |
| **Attendance** abrir/rotar QR/manual/corregir/cerrar | ✖ | ✖ | rel. (titular) | ✖ | ✖ |
| check-in | ✖ | ✖ | ✖ | ✖ | ✔ (propio, red institucional) |
| lecturas (sesión, resumen, alumno) | ✖ | ✔ | rel. | rel. (resumen y sus alumnos) | solo lo propio |
| **Grades** capturar/corregir | ✖ | ✖ | rel. (titular) | ✖ | ✖ |
| lecturas | ✖ | ✔ | rel. | rel. | solo lo propio |
| **Justifications** solicitar | ✖ | ✖ | ✖ | ✖ | ✔ (falta propia `ABSENT`) |
| decidir etapa Tutor / etapa Profesor | ✖ | ✖ | rel. (titular, etapa 2) | rel. (tutor actual, etapa 1) | ✖ |
| leer / descargar evidencia | ✖ | ✔ | rel. | rel. | propios |
| **Tutoring** leer | ✖ | ✔ | ✖ | rel. (tutor actual) | ✖ |
| crear seguimiento (append-only) | ✖ | ✖ | ✖ | rel. (tutor actual) | ✖ |
| **Analytics** lecturas y alertas | ✖ | ✔ | ✖ | rel. (sus grupos) | ✖ |
| recalcular alertas | ✖ | ✔ | ✖ | rel. (tutor del grupo) | ✖ |

**Revisión específica de D-05 y D-12 (acceso horizontal / a nivel de objeto):**
- *D-05:* el único control es el rol DIRECTOR; no hay identificadores de objeto en la ruta (no hay IDOR posible), el filtro por rol solo acepta roles académicos, y la respuesta no incluye datos de otros roles privilegiados. Las pruebas cubren los cuatro roles restantes y a un director con cambio de contraseña pendiente.
- *D-12:* el alcance se construye únicamente desde el principal (`scopeOf`), nunca desde el cliente; un parámetro `status` solo filtra, jamás amplía. Hay pruebas de «sin relación = lista vacía», de pérdida inmediata de contexto (tutor sustituido, alumno dado de baja) y de que el permiso de lectura no abre ninguna operación administrativa.

### Attendance (revisión; ver §Item 13)
- **Integrable directamente:** abrir sesión, rotar QR, captura manual, corrección, cierre, resumen por asignación, historial por alumno, check-in.
- **Diferencias con el mock:** (1) el check-in del alumno exige la **red institucional** (403 `network_not_allowed`), el mock no la simula; (2) el QR es solo `token` + `expires_at`: **el contenido del QR lo define el cliente** (la guía sugiere `{"s":session_id,"t":token}`; hay que acordarlo entre la pantalla del profesor y el lector del alumno); (3) la puntualidad (`PRESENT`/`LATE`) la decide el servidor con `opened_at + late_after_minutes`; (4) el cierre **crea las faltas** (`absences_created`), el mock las derivaba al vuelo; (5) NFC no existe; (6) las herramientas de simulación del docente (QR/NFC demo) no existen en el backend y no deben llegar a producción (ya excluidas del artefacto en la Fase 7).
- **Red y proxies:** `ClientIP` solo confía en `X-Forwarded-For` si el *peer* está en `TRUSTED_PROXIES` y recorre la cadena de derecha a izquierda; producción **no arranca** sin `ALLOWED_NETWORKS`, con `/0` o con `ATTENDANCE_ALLOW_ANY_NETWORK`. Detrás de NGINX, `TRUSTED_PROXIES` debe contener la dirección de NGINX (si no, la red validada sería la de NGINX). **No se desactivó ni se debilitó ninguna validación**; para pruebas locales existe el interruptor de desarrollo ya documentado.
- **Requisitos para Fase 12 (Profesor/Alumno):** `subject_enrollment_id` desde la lista de la asignación; manejar 409 `session_already_open`, `attendance_already_registered`, 403 `network_not_allowed`, 422 `qr_expired`/`invalid_qr_token`, `not_enrolled`; refrescar el QR cada ≈ `QR_TOKEN_TTL`; «marcar a todos» = N llamadas.

### Grades (revisión; ver §Item 14)
Escala 0–100 con a lo sumo 2 decimales (`json.Number`, nunca float en el servidor), categorías NA (<80), SA (<90), DE (<100), AU (=100) calculadas por el backend (coinciden exactamente con las del frontend). **`grade: null` = sin calificar, nunca 0**. Una fila por (inscripción, unidad); `POST` duplicado → 409 `grade_exists`, corrección por `PATCH`. Solo el profesor titular escribe. **No hay promedio ni calificación final**: indicadores como «promedio» o «estado de la materia» requieren definición institucional (D-13); los conteos (`na_units`, `pending_units`) sí son datos reales. No se cambió nada.

### Justifications (revisión; ver §Item 15)
Flujo Alumno → Tutor → Profesor con máquina de estados en el dominio; JUSTIFIED en asistencia solo por la operación interna `JustifyAbsence` (sin endpoint). **Integrable directamente:** crear (JSON o multipart), listar con `?status=`, leer, decisión de tutor y de profesor, descarga autorizada. **Adaptaciones del frontend:** `FormData` con texto antes de los archivos y sin fijar `Content-Type`; descarga con `fetch` + `Authorization` + `blob()`. Evidencias: PDF/JPG/PNG por contenido, ≤ 10 MB, ≤ 5 por solicitud (cuerpo máximo ≈ 51 MiB; NGINX debe permitirlo), claves de almacenamiento aleatorias que **nunca** salen en una respuesta, almacenamiento privado fuera de cualquier carpeta pública. El mock genera un `.txt` de demostración: no hay equivalencia con el almacenamiento real. Sin cambios de reglas ni de almacenamiento.

### Tutoring y Analytics (revisión; ver §Item 16)
Seguimientos append-only con alcance por tutor actual; alertas persistidas (`POST /alerts/recalculate` idempotente por grupo; las lecturas nunca recalculan) y evidencia de riesgo en `evidence`. Umbrales (`ANALYTICS_ABSENCES_THRESHOLD=3`, `ANALYTICS_TREND_WINDOW=5`, `ANALYTICS_TREND_DROP_POINTS=20`) son propuestas del MVP, **sin modificar**; sin severidad oficial, sin resolución manual, sin IA. **Adaptaciones** para el Tutor y el Director: componer `GET /tutoring/students` con `GET /analytics/groups/{id}` (D-14) y mostrar el `message` de la alerta tal cual.

## OpenAPI (8.7)

- **Añadidos y validados contra respuestas reales** (prueba de contrato `internal/app/phase8_contracts_integration_test.go`): `GET /api/users` (+ esquema `DirectoryEntry`) y `GET /api/academic/terms/relevant`; la convención general ahora cita el directorio entre las listas paginadas. No se alteró ningún contrato anterior.
- **Coincidencia con el código:** la prueba existente `TestOpenAPISpecIsValidAndMatchesTheRoutes` compara las rutas registradas con las documentadas en ambos sentidos y pasa; `TestEveryDocumentedOperationRequiresAuthentication` confirma que las dos rutas nuevas rechazan peticiones sin token.
- **Respuestas insuficientemente tipadas (existentes, sin corregir en esta fase; dificultan generar DTO en Angular):** objetos libres (`additionalProperties: true`) en `GET /attendance/sessions/{id}` (`subject`, `students`), `GET /attendance/teaching-assignments/{id}` (`sessions`, `students`), listas de `GET /attendance/students/{id}`, varias respuestas de Tutoring (`overview`, historiales) y de Analytics (`group`, `career`, `academic_term`, `evidence`, `totals`, `justifications`, `attendance_trend`, `by_assignment`); además `Term`, `User`, `Group`… no declaran `required`, de modo que un generador los vuelve opcionales. **Recomendación:** tipar esos objetos y declarar `required` antes de generar un cliente; mientras tanto, el frontend debe escribir los DTO a mano contra las respuestas reales.

## PostgreSQL (8.8)
**Sin migraciones nuevas** y sin tocar las existentes (siguen `0001`–`0012`). Las dos consultas nuevas reutilizan `users`, `user_roles`, `roles`, `academic_terms`, `groups`, `teaching_assignments` y `enrollments` con sus índices y claves foráneas. Todas las entradas del usuario son parámetros enlazados (incluido el texto de búsqueda, con los comodines de `LIKE` escapados). Verificado con pruebas contra PostgreSQL 16 real (inyección SQL, comodines literales, paginación estable, múltiples roles sin duplicados, usuarios inactivos, vacíos).

## Archivos de la fase

**Creados:** `internal/identity/domain/directory.go`, `internal/identity/domain/directory_test.go`, `internal/identity/application/directory_test.go`, `internal/identity/adapters/http/directory_test.go`, `internal/identity/adapters/postgres/directory_integration_test.go`, `internal/academic/application/relevant_terms_test.go`, `internal/app/phase8_contracts_integration_test.go`, `docs/BACKEND_INTEGRATION_PREPARATION.md`, `docs/HTTP_AUTH_INTEGRATION_PLAN.md`, `docs/PHASE8_VALIDATION_REPORT.md`.

**Modificados:** `api/openapi.yaml`, `README.md`, `docs/FRONTEND_INTEGRATION.md`, `internal/app/app.go` (cableado del puerto), `internal/identity/{ports/ports.go, application/service.go, adapters/http/handler.go, adapters/postgres/repositories.go}`, `internal/academic/{domain/domain.go, ports/ports.go, application/terms.go, adapters/http/handler.go, adapters/postgres/terms_groups.go}` y, solo para añadir la nueva dependencia o método, los dobles/constructores de pruebas existentes `internal/identity/application/fakes_test.go`, `internal/identity/adapters/http/handler_test.go`, `internal/identity/adapters/postgres/integration_test.go`, `internal/academic/application/fakes_test.go`.

**Eliminados:** ninguno. **Migraciones:** ninguna. **Dependencias:** ninguna (`go.mod`/`go.sum` sin cambios). **Frontend:** sin cambios.

## Decisiones técnicas registradas
1. Directorio en Identity (`/api/users`), DIRECTOR únicamente; roles devueltos limitados a los académicos; `status` por defecto `active`; paginación acotada (≤ 200).
2. D-12 con la alternativa C (periodos relevantes por relación) en Academic (`/api/academic/terms/relevant`); el backend no elige «el» periodo activo.
3. El servicio de Identity ahora **exige** `Deps.Directory` (falla al arrancar si falta) en lugar de aceptar `nil`.
4. El orden del directorio depende de la *collation* de la base, pero es siempre determinista (desempate por número institucional único).
5. El refresh token **no** se modificó; la recomendación de cookie `HttpOnly` queda para la Fase 9 previa aprobación.

