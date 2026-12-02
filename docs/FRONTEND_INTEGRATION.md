# Guía de integración Frontend ↔ Backend

El contrato exacto de cada endpoint está en [`api/openapi.yaml`](../api/openapi.yaml) (validado por pruebas contra las respuestas reales). Esta guía explica **cómo consumirlo**; no repite el contrato.

## 1. Conexión
- **URL base:** la de la API (`http://localhost:8080` en desarrollo). Todo el negocio cuelga de `/api/...`; `GET /healthz` y `GET /readyz` no requieren token.
- **Mismo origen (recomendado y previsto en producción):** NGINX sirve Angular y reenvía `/api/` a Go; en desarrollo usa el proxy de `ng serve` hacia `http://localhost:8080`. Así no hay CORS.
- **CORS (solo si Angular y la API están en orígenes distintos):** el backend responde cabeceras CORS únicamente a los orígenes de `CORS_ALLOWED_ORIGINS` (exactos, sin `*`) y concede credenciales solo a los de `AUTH_ALLOWED_ORIGINS`.
- **Cookies:** la autenticación de las peticiones es `Authorization: Bearer <access_token>` (en memoria). La **única** cookie es el refresh token (`HttpOnly`, no accesible desde JavaScript). Guía completa y vigente para la Fase 9.2: [`ANGULAR_AUTH_INTEGRATION_GUIDE.md`](ANGULAR_AUTH_INTEGRATION_GUIDE.md).
- **Cuerpos JSON:** envía siempre `Content-Type: application/json`. Otro tipo → 415; JSON mal formado o con campos que el endpoint no define → 400 `invalid_body` (el backend rechaza campos desconocidos: no mandes `student_id`, `recorded_by`, `tutor_id` del actor, etc. donde el token ya identifica a la persona).

## 2. Sesión
```
POST /api/auth/login   {institutional_number, password}      (+ cabecera X-EduTrak-Client: web)
 → {token_type:"Bearer", access_token, access_expires_at, session_expires_at, user:{id, roles[], must_change_password…}}
 + Set-Cookie: __Secure-edutrak_refresh=…; HttpOnly; Secure; SameSite=Strict; Path=/api/auth
```
- **Access token:** corto (15 min por defecto), **solo en memoria**. Envíalo en cada petición. **Refresh token:** nunca aparece en el JSON ni es legible desde JavaScript; viaja en la cookie. Es de **un solo uso**: `POST /api/auth/refresh` (sin cuerpo, con `X-EduTrak-Client: web`) devuelve un access token nuevo y rota la cookie.
- **Renovación segura:** renueva cuando una petición responda 401 (o poco antes de `access_expires_at`) y **serializa** la renovación (una sola llamada a `/refresh` en vuelo por pestaña; coordinación entre pestañas en la guía). Dos refresh simultáneos con la misma cookie: solo uno gana, el otro recibe 401 y debe reintentar con la cookie nueva; pasados 10 s, reutilizar un token ya rotado **revoca todas las sesiones** del usuario (señal de robo). Si `/refresh` responde 401 → pantalla de login.
- **Recargar la página:** el access token en memoria se pierde; recupera la sesión con `POST /api/auth/refresh`.
- **Vigencia:** la sesión termina en `session_expires_at` (30 días desde el login, no se renueva) o antes, tras 7 días sin refrescar.
- **Dónde guardar tokens:** el access token, solo en memoria (nunca `localStorage`/`sessionStorage`); el refresh token no lo guardas tú.
- **`must_change_password: true`** (cuenta nueva o con reset del ADMIN): solo funcionan `GET /api/auth/me`, `POST /api/auth/logout` y `PATCH /api/auth/password`; el resto responde **403** con código `password_change_required`. Redirige a "cambiar contraseña" (`{current_password, new_password}` ≥ 10 caracteres). Tras cambiarla, las demás sesiones del usuario se cierran y la actual sigue válida.
- **Logout:** `POST /api/auth/logout` (204, solo con la cookie y `X-EduTrak-Client: web`; funciona aunque el access token ya haya expirado) y descarta el access token de memoria. El backend borra la cookie.
- **Roles** (`user.roles`, puede haber varios): `ADMIN` (solo cuentas), `DIRECTOR`, `TEACHER`, `TUTOR`, `STUDENT`. Úsalos para decidir qué menús mostrar, pero **la autorización real la decide el backend** por rol *y relación* (ser TUTOR no basta: debe ser el tutor de ese grupo ahora). Un 403 en una pantalla "permitida por rol" es normal (p. ej. el tutor anterior tras un cambio de tutor).

## 3. Errores
Todos: `{"error":{"code","message","request_id"}}`. Haz la lógica con `code` (estable), muestra `message` solo como apoyo y **registra `request_id`** en soporte.

| HTTP | Significado en la UI |
|---|---|
| 400 `invalid_body` | bug del cliente (JSON/campos) |
| 401 | sin sesión/expirada → renovar o login |
| 403 | sin permiso por rol/relación (o `password_change_required`) |
| 404 | no existe (también si el id no es UUID) |
| 409 | conflicto de estado: `term_closed`, `grade_exists`, `session_already_open`, `attendance_already_registered`, `absence_not_eligible`… → mensaje específico por `code` |
| 413 / 415 | archivo/cuerpo demasiado grande / tipo no soportado |
| 422 | validación del campo o referencia inexistente en el cuerpo; mostrar junto al formulario |
| 429 | demasiados intentos de login; respeta la cabecera `Retry-After` (segundos) |
| 500 | error interno; mostrar el `request_id` |

## 4. Convenciones de datos
- **Listas:** `{"data":[...]}`. Solo los seguimientos de Tutoring, las alertas de Analytics y el directorio académico (`GET /api/users`) están paginados (`limit` 1–200, `offset`; la respuesta trae `total`, `limit`, `offset`). El resto devuelve todo lo visible para el rol.
- **Fechas:** `YYYY-MM-DD` (día en la zona de la institución, `America/Mexico_City` por defecto); instantes en RFC 3339 **UTC** (`2026-02-02T14:00:00Z`): conviértelos a hora local para mostrarlos. `session_date` ya es la fecha local de la clase. No mandes horas del cliente: el servidor usa la suya (puntualidad, vigencia del QR).
- **Calificaciones:** números con a lo sumo dos decimales (0–100) enviados y recibidos como número JSON (`89.99`). Para mostrar usa `toFixed(2)`. **No calcules promedios** (no hay política institucional). `category` (NA/SA/DE/AU) viene del backend; no la recalcules.
- **`null` significa "no hay dato", no cero:** `grade: null` = unidad sin capturar; `attendance_pct: null` = sin registros que cuenten; `lates_per_absence: null` = sin sesiones. Pinta un guion, nunca `0`.
- **Estados** (para chips/colores): periodo `draft|active|closed`; inscripción `ACTIVE|WITHDRAWN`; sesión `OPEN|CLOSED`; asistencia `PRESENT|LATE|ABSENT|JUSTIFIED`; justificante `PENDING_TUTOR|PENDING_TEACHER|TUTOR_REJECTED|TEACHER_REJECTED|JUSTIFIED`; alerta `OPEN|ACKNOWLEDGED|RESOLVED`.
- **ids:** UUID en cadena.

## 5. Flujos

### Asistencia con QR
1. **Profesor:** `POST /api/attendance/sessions {teaching_assignment_id}` → `id` de la sesión. Si la pantalla se recarga y pierdes el id, recupéralo con `GET /api/attendance/teaching-assignments/{id}` (lista de sesiones con su estado `OPEN`).
2. Cada ≈30 s (`expires_at` del último token, `QR_TOKEN_TTL`) llama `POST /api/attendance/sessions/{id}/qr/rotate` → `{token, expires_at}` y **dibuja un QR en el cliente** (el backend no genera imágenes) con el contenido que decidan, p. ej. `{"s":"<session_id>","t":"<token>"}`. Cada rotación invalida el token anterior.
3. **Alumno:** escanea, parsea y llama `POST /api/attendance/sessions/{id}/check-in {"token":"…"}` (solo ese campo). 201 → `status` `PRESENT` o `LATE` (según el servidor). Errores a mostrar: `qr_expired`/`invalid_qr_token` (pedir escanear de nuevo), `network_not_allowed` (**debe estar en la red/Wi-Fi institucional**), `attendance_already_registered` (ya registrado), `not_enrolled`, `session_closed`.
4. **Profesor:** captura manual `POST …/sessions/{id}/manual {subject_enrollment_id, status}`; corrección `PATCH /api/attendance/records/{id}`; cierre `POST …/sessions/{id}/close` (genera las ausencias y responde `absences_created`).
5. Consulta: `GET /api/attendance/sessions/{id}` (detalle en vivo), `…/teaching-assignments/{id}` (resumen), `…/students/{id}` (historial del alumno).

### Calificaciones
Profesor: tabla `GET /api/teaching-assignments/{id}/grades` (celda por unidad, `grade: null` si falta) → `POST /api/grades` para capturar (409 `grade_exists` si ya hay; entonces `PATCH /api/grades/{id}`). Alumno: `GET /api/students/{su id}/grades`.

### Justificantes
1. Alumno ve sus ausencias en `GET /api/attendance/students/{id}` (`status: ABSENT`) y crea la solicitud: JSON `{attendance_record_id, reason}` **o** `multipart/form-data` con los campos de texto `attendance_record_id` y `reason` **antes** de los archivos y hasta 5 en el campo `evidence` (PDF/JPG/PNG ≤ 10 MB; el tipo se valida por **contenido**, no por el nombre; en `FormData` agrega primero los campos de texto y después los archivos). No fijes tú el `Content-Type` de `FormData`: el navegador agrega el boundary.
2. Tutor: `POST /api/justifications/{id}/tutor-decision {decision, comment}` (comentario obligatorio al rechazar). Profesor: `…/teacher-decision`. Cada etapa se decide una vez; la bandeja de cada rol es `GET /api/justifications?status=PENDING_TUTOR|PENDING_TEACHER`. `awaiting_stage` dice quién debe actuar.
3. **Descarga de evidencia:** `GET /api/justifications/{id}/evidence/{evidenceId}` exige el `Authorization`, así que **un `<a href>` o `<img src>` no funciona**. Usa `fetch` con el token, toma el `blob()` y ábrelo con `URL.createObjectURL` (o fuerza descarga con el nombre de `original_filename`).
4. Una aprobación final puede responder 409 `absence_not_eligible` si el profesor ya corrigió la asistencia: refresca la solicitud y la ausencia.

### Contexto académico (periodo del encabezado)
`GET /api/academic/terms` es **solo DIRECTOR**: no lo uses para mostrar el periodo en el encabezado de los demás roles (daría 403). Usa `GET /api/academic/terms/relevant[?status=active]`, disponible para cualquier rol académico y acotado por relación: el DIRECTOR recibe todos los periodos; un PROFESOR los de los grupos donde imparte; un TUTOR los de los grupos que tutora ahora; un ALUMNO los de sus inscripciones activas (con varios roles, la unión). Responde `{"data":[Term…]}`, más reciente primero; sin relaciones devuelve `{"data":[]}` (no es un error: pinta «Sin periodo asignado»).
- **El backend permite varios periodos `active` a la vez y nunca elige uno por ti.** Regla propuesta para el cliente: si `data` (con `status=active`) trae un solo periodo, muéstralo; si trae varios, muestra el de `start_date` más reciente cuyo rango contenga hoy y, si ninguno lo contiene, el de `start_date` más reciente, **siempre ofreciendo ver el resto**; si no trae ninguno, muestra el vacío. Es una decisión de presentación, no una regla académica.
- Es solo lectura: crear, activar, cerrar o leer un periodo por id siguen siendo operaciones del DIRECTOR.

### Directorio académico (selectores del Director)
`GET /api/users` (**solo DIRECTOR**) lista a las personas con rol `TEACHER`, `TUTOR` o `STUDENT` para elegir tutor, profesor o alumno. Parámetros opcionales: `role` (`TEACHER|TUTOR|STUDENT`), `status` (`active` por defecto, `inactive`, `all`), `q` (texto ≤ 100 caracteres sobre nombre o número institucional; `%` y `_` son literales), `limit` (1–200, 50 por defecto) y `offset`. Cada elemento trae únicamente `id`, `institutional_number`, `first_name`, `last_name`, `roles` (solo roles académicos) e `is_active`; nunca correo, credenciales ni datos de sesión. Orden estable: apellido, nombre, número institucional.
- Para llenar un selector con pocos candidatos (p. ej. tutores) usa `role=TUTOR&limit=200` y pagina con `offset` mientras `offset + data.length < total`. Para alumnos, prefiere búsqueda (`q`) con paginación en lugar de descargar todo.
- El DTO de grupo trae `tutor_id` pero **no** el nombre del tutor. Para mostrarlo, resuélvelo con este directorio (`status=all`, porque un tutor dado de baja sigue figurando en grupos antiguos) y guarda el resultado en un caché del cliente.

### Tutoría
`GET /api/tutoring/students` (mis alumnos) → `GET /api/tutoring/students/{id}?group_id=` (resumen académico) → `POST /api/tutoring/follow-ups {student_id, group_id, note, followup_date?}`; historial `GET …/students/{id}/follow-ups`. Los seguimientos no se editan ni se borran. Pasa siempre `group_id` si el alumno tiene varios grupos/periodos.

### Analytics y alertas
- `GET /api/analytics/students/{id}?group_id=` y `/groups/{id}` calculan **en vivo** (`signals`, `signals_now`). `GET /api/analytics/alerts` devuelve las alertas **persistidas**, tan frescas como el último `POST /api/analytics/alerts/recalculate {group_id}`: ofrece un botón "Actualizar alertas" que lo llame y luego recargue la lista; muestra `evaluated_at`. Ninguna lectura recalcula por sí sola.
- `attendance_pct` es la **asistencia ajustada por justificaciones**: (asistencias+retardos) / (asistencias+retardos+faltas), con las faltas justificadas fuera del denominador. Rotúlalo así en la UI para no compararlo con "asistencias / sesiones totales".
- Los umbrales de las alertas (3 faltas, ventana de 5, caída de 20 puntos) son **propuestas del MVP**, no reglas oficiales; muestra el texto `message` de la alerta tal cual (ya cita las cifras y el umbral).
- Solo TUTOR (de ese grupo) y DIRECTOR acceden a Analytics; el resto recibe 403 (no hay vista para alumno ni profesor).

## 6. Cambios de relación mientras la app está abierta
Si el Director cambia el tutor de un grupo o el profesor de una asignación, el acceso cambia **al instante** en todos los módulos. La UI debe tolerar 403/404 en pantallas que antes funcionaban y refrescar sus listas.

## 6.1 MFA, sesiones y recuperación (Unidad 3)
- `POST /api/auth/login` puede responder **`mfa_required: true` + `challenge_token`** en lugar de una sesión; se canjea en `POST /api/auth/mfa/verify` con un código TOTP de 6 dígitos o un código de respaldo (un solo uso). El desafío dura 5 min y admite 5 intentos.
- Gestión (con access token): `GET /api/auth/security`, `POST /api/auth/mfa/{enroll,confirm,disable}`, `POST /api/auth/mfa/backup-codes`, `GET /api/auth/sessions`, `DELETE /api/auth/sessions/{id}`, `PUT /api/auth/phone`, `POST /api/auth/phone/{verify,remove}`, `PUT /api/auth/secret-question`, `POST /api/auth/secret-question/remove`. Las acciones sensibles exigen la contraseña actual (y el código en `disable`, que responde 403 `mfa_required_by_policy` para los roles de `MFA_REQUIRED_ROLES`).
- Si `MFA_REQUIRED_ROLES` incluye el rol del usuario y aún no tiene MFA, las rutas protegidas responden **403 `mfa_setup_required`**: la UI debe llevar a la pantalla de seguridad.
- Recuperación (anónima, protegida contra CSRF como el login): `GET /api/auth/recovery/methods`, `POST /api/auth/recovery/request` (respuesta genérica 202 con `recovery_id`), `POST /api/auth/recovery/verify`, `POST /api/auth/recovery/reset`. Un canal sin proveedor responde 503 `channel_unavailable`; 429 con `Retry-After` al exceder el límite.
- Revocar la propia sesión actual desde la lista no está permitido como «otra sesión»; usa logout. Tras restablecer la contraseña todas las sesiones quedan cerradas y la MFA se conserva.
- Contrato completo: `api/openapi.yaml` (95 operaciones).

## 7. Incompatibilidades y límites conocidos
- El token de evidencia/QR no puede ir en la URL (por diseño); ver descarga con `fetch`.
- No hay endpoint de listado de sesiones de asistencia por fecha. Para los selectores del DIRECTOR (tutor, profesor, alumno) usa `GET /api/users`; para el profesor, los alumnos de una asignación salen de `GET /api/academic/teaching-assignments/{id}/students` (cada fila trae el `subject_enrollment_id` que piden asistencia manual y calificaciones).
- Los listados de Academic no están paginados (devuelven todo lo visible); el directorio de personas (`GET /api/users`) sí.
- `ADMIN` no ve datos académicos; su UI se limita a alta de usuarios y reseteo de contraseña.
- El backend no envía notificaciones ni eventos en tiempo real: usa sondeo/recarga donde lo necesites (p. ej. el panel de asistencia del profesor).
- La validación de red del check-in depende de la configuración `ALLOWED_NETWORKS` del despliegue; en desarrollo se desactiva con `ATTENDANCE_ALLOW_ANY_NETWORK=true`.
