# Guía de integración de la autenticación en Angular (referencia de la Fase 9.2)

> Todo lo marcado **[Implementado]** existe en el backend y está probado. Lo marcado **[Recomendación]** es una indicación para Angular; el backend no la impone. Esta guía no implica que el frontend haya cambiado: en la Fase 9.1 no se tocó Angular. Detalle del backend: [`HTTP_AUTH_IMPLEMENTATION.md`](HTTP_AUTH_IMPLEMENTATION.md); contrato máquina-legible: [`api/openapi.yaml`](../api/openapi.yaml).

## 1. Resumen del modelo
- El **access token** (JWT, 15 min) vive **solo en memoria** del servicio de sesión. Nunca en `localStorage`, `sessionStorage`, IndexedDB ni cookies propias.
- El **refresh token** vive en una cookie `HttpOnly` que JavaScript no puede leer: Angular no lo ve, no lo guarda y no lo envía a mano. El navegador lo adjunta solo a `/api/auth/*`.
- Todas las demás peticiones llevan `Authorization: Bearer <access_token>`.
- Al recargar la página el access token se pierde; la sesión se **restaura** llamando a `POST /api/auth/refresh`.

## 2. URL base y mismo origen
- **[Implementado]** Rutas bajo `/api/...`. En producción Angular y la API comparten esquema, host y puerto (NGINX). Usa URLs **relativas** (`/api/auth/login`).
- **[Recomendación] Desarrollo:** `proxy.conf.json` de `ng serve`: `{"/api": {"target": "http://localhost:8080", "secure": false}}`. Así el navegador ve un solo origen y no hay CORS.
- Alternativa (orígenes distintos): backend con `CORS_ALLOWED_ORIGINS=http://localhost:4200` y `AUTH_ALLOWED_ORIGINS=http://localhost:4200`, y `withCredentials: true` en las llamadas de autenticación.
- En ambos casos el origen del navegador (`http://localhost:4200` en desarrollo, el origen público `https://…` en producción) debe estar en `AUTH_ALLOWED_ORIGINS`.

## 3. Reglas obligatorias de las tres rutas con cookie
Aplican a `POST /api/auth/login`, `POST /api/auth/refresh` y `POST /api/auth/logout`:

| Requisito | Detalle |
|---|---|
| Método | `POST` |
| `Origin` | Lo añade el navegador solo (no se puede fijar desde JS). Debe coincidir **exactamente** con un valor de `AUTH_ALLOWED_ORIGINS`. |
| `X-EduTrak-Client: web` | **Obligatoria**, valor exacto `web`, una sola vez. No es un secreto. Un interceptor puede añadirla a estas tres rutas. |
| Credenciales | `withCredentials: true` (imprescindible si hay otro origen; inocuo en mismo origen). |
| `Content-Type: application/json` | Solo en login (lleva cuerpo). Refresh y logout **no llevan cuerpo**. |
| `Authorization` | **No** es necesaria en ninguna de las tres (se ignora en logout; en login/refresh no se usa). |

Si falta algo → **403** `csrf_origin_rejected` o `csrf_header_required` (el cuerpo `error.code` lo dice) y no se lee ni cambia ningún dato. Un 403 `csrf_*` es un error de configuración o de despliegue, **no** una sesión caducada: no lo trates como logout ni lo reintentes.

## 4. Cookie (referencia; Angular no la maneja)
`__Secure-edutrak_refresh` · `HttpOnly` · `Secure` · `SameSite=Strict` · `Path=/api/auth` · sin `Domain` · vence cuando termina la sesión. En el modo local explícito `AUTH_COOKIE_INSECURE_DEV=true` se llama `edutrak_refresh` y no es `Secure`. Angular no debe depender del nombre.

## 5. Contratos

### 5.1 Login — `POST /api/auth/login`
```http
POST /api/auth/login
Content-Type: application/json
X-EduTrak-Client: web
Origin: https://app.example.edu      (lo pone el navegador)

{"institutional_number":"40000001","password":"student-passphrase-123"}
```
```http
200 OK
Set-Cookie: __Secure-edutrak_refresh=<opaco>; Path=/api/auth; Expires=…; Max-Age=…; HttpOnly; Secure; SameSite=Strict
Cache-Control: no-store

{
  "token_type": "Bearer",
  "access_token": "<jwt>",
  "access_expires_at": "2026-03-01T12:15:00Z",
  "session_expires_at": "2026-03-31T12:00:00Z",
  "user": {"id":"00000000-0000-4000-8000-000000000001","institutional_number":"40000001",
           "email":"40000001@uttcampus.edu.mx","first_name":"Ana","last_name":"Prueba",
           "roles":["STUDENT"],"must_change_password":false}
}
```
El JSON **no** contiene el refresh token. `session_expires_at` es el fin absoluto del inicio de sesión (no se mueve al refrescar); úsalo para avisar al usuario, nunca para decidir permisos.

### 5.2 Refresh — `POST /api/auth/refresh`
Sin cuerpo. Mismas cabeceras (`X-EduTrak-Client: web`, `withCredentials`).
`200`: mismo cuerpo que login (access token nuevo, `user` con **roles y `must_change_password` actuales**, mismo `session_expires_at`) y `Set-Cookie` con la cookie rotada.
`401` (siempre el mismo, sin detalle): no hay sesión recuperable (cookie ausente, caducada por inactividad o por el tope de 30 días, revocada, cuenta desactivada, o perdiste una carrera de rotación). La cookie **no** se modifica.

### 5.3 Logout — `POST /api/auth/logout`
Sin cuerpo y sin `Authorization`. **Siempre `204`** (y borra la cookie) aunque no hubiera sesión, la cookie fuera inválida o el access token ya hubiera vencido. Repetirlo es inocuo. Tras recibirlo: descarta el access token de memoria y navega a login.

### 5.4 Usuario actual — `GET /api/auth/me`
`Authorization: Bearer`. `200` → objeto `user` (arriba). Funciona aunque `must_change_password` sea `true`. No usa la cookie.

### 5.5 Cambio de contraseña — `PATCH /api/auth/password`
`Authorization: Bearer`, `{"current_password":"…","new_password":"…"}` (≥ 10 caracteres, ≤ 128 bytes). `204`. Mantiene la sesión desde la que se hizo y **revoca todas las demás** (también las de otras pestañas/dispositivos). Tras el cambio, la cookie de esta sesión sigue siendo válida y `refresh` devuelve `must_change_password: false`. Errores: 422 `wrong_current_password`, 422 `weak_password`, 422 `same_password`, 401.
**El método es `PATCH`** (no `PUT`/`POST`).

### 5.6 Cambio obligatorio de contraseña
Si `user.must_change_password` es `true` (cuenta nueva o con reset del ADMIN), el backend solo permite `GET /api/auth/me`, `POST /api/auth/logout` y `PATCH /api/auth/password`; el resto responde **403** `password_change_required`. `refresh` **no** lo salta: devuelve el indicador en `true` y el nuevo access token sigue limitado. **[Recomendación]** un guard que, con el indicador activo, redirija a la pantalla de cambio y que no dependa de que el servidor responda 403.

## 6. Códigos de error relevantes
Cuerpo: `{"error":{"code","message","request_id"}}`. Decide con `code`; registra `request_id`.

| HTTP | `code` | Dónde | Qué hacer |
|---|---|---|---|
| 400 | `invalid_body` | login | Error de programación (JSON inválido o campo desconocido). |
| 401 | `invalid_credentials` | login | Mostrar «credenciales incorrectas» (mismo texto para cuenta inexistente o contraseña errónea). |
| 401 | `unauthenticated` | refresh; cualquier ruta con Bearer | En refresh: no hay sesión → login. En otra ruta: access token vencido/revocado → intentar **una** renovación (§8). |
| 403 | `account_inactive` | login | Cuenta desactivada (solo con contraseña correcta). |
| 403 | `csrf_origin_rejected`, `csrf_header_required` | login/refresh/logout | Configuración (origen o cabecera). No reintentar. |
| 403 | `password_change_required` | rutas protegidas | Ir a «cambiar contraseña». |
| 403 | `forbidden` | rutas protegidas | Falta de permiso (rol o relación); **no** cerrar sesión. |
| 415 | `unsupported_media_type` | login | `Content-Type` distinto de JSON. |
| 429 | `too_many_attempts` | login | Esperar `Retry-After` segundos. |

## 7. Restauración de sesión al cargar la aplicación
1. Al arrancar (`APP_INITIALIZER` o guard raíz) llama **una vez** a `POST /api/auth/refresh`.
2. `200` → guarda el access token y el `user` en memoria; programa la renovación (§8); continúa a la ruta pedida.
3. `401` → no hay sesión: estado «anónimo» y redirige a login. **No** es un error que mostrar.
4. Error de red/5xx → mostrar «sin conexión / reintentar»; **no** asumas que la sesión terminó.
5. Con `SameSite=Strict`, la restauración funciona porque el refresh sale desde una página de la propia aplicación (mismo sitio). Un enlace externo que abra la aplicación no manda la cookie en esa navegación, pero sí en el `fetch` posterior, que es el que importa.
La respuesta incluye el `user`: no hace falta un `GET /api/auth/me` adicional.

## 8. Renovación del access token y concurrencia
**[Implementado] comportamiento del backend:** cada cookie vale una sola vez. Con varias peticiones de refresh simultáneas con la misma cookie, **una** gana (200 + cookie nueva) y las demás reciben 401 sin tocar la cookie. Reutilizar un token ya rotado pasados **10 s** revoca todas las sesiones del usuario.

**[Recomendación] dentro de una pestaña:** un único refresh en vuelo (un `Subject`/`shareReplay` o una promesa compartida). Las peticiones que reciban 401 esperan ese refresh y se reintentan **una** vez con el token nuevo.
Renueva (a) al recibir un 401 de una ruta con Bearer o (b) poco antes de `access_expires_at` (p. ej. 60 s). Elige una estrategia coherente; no dispares un refresh por petición.

**[Recomendación] entre pestañas** (sin compartir tokens ni usar almacenamiento web):
- La cookie es compartida por todas las pestañas, así que **cada pestaña mantiene su propio access token en memoria**.
- Serializa el refresh entre pestañas con la **Web Locks API**: `navigator.locks.request('edutrak-auth-refresh', async () => { …POST /api/auth/refresh… })`. La pestaña que obtiene el candado refresca; las demás esperan y, al obtenerlo, refrescan a su vez con la cookie ya rotada (cada refresh es válido porque ocurre después del anterior). Sin Web Locks, ante un 401 de refresh **reintenta una vez** tras un breve retardo aleatorio (p. ej. 200–500 ms): la cookie del ganador ya está en el navegador.
- Un `BroadcastChannel` puede avisar a las demás pestañas de «sesión cerrada» (logout) para que descarten su estado; **no** envíes tokens por él.
- Si dos pestañas pierden la carrera y el reintento también da 401 → la sesión terminó: login.

**Reintentos tras fallo de red del refresh:**
- Sin respuesta y sin saber si el servidor rotó: **no** reintentes de inmediato con ciegas. Reintenta una vez; si responde 401, ve a login.
- **Cookies ambiguas [Implementado]:** si el navegador envía **dos** cookies con el nombre de refresh (otra aplicación del mismo host), `refresh` responde 401 sin elegir ninguna y `logout` cierra todas las que correspondan a una sesión; el usuario deberá iniciar sesión de nuevo. No intentes leer ni borrar la cookie desde JavaScript (es `HttpOnly`).
- **Limitación [Implementado]:** si la respuesta 200 de un refresh exitoso se pierde (el navegador no recibe el `Set-Cookie`), la cookie del navegador sigue siendo el token ya rotado: el reintento recibe 401 y el usuario debe iniciar sesión de nuevo. El backend no amplía su tolerancia para evitarlo.

## 9. Manejo de 401 y 403 en el interceptor
| Respuesta | Acción |
|---|---|
| 401 en una ruta con Bearer (no de `/api/auth/*`) | Renovar (§8) y **reintentar la petición original una vez**. Si el refresh falla (401) → estado anónimo + login. |
| 401 en `login` | Credenciales incorrectas; no es sesión caducada. |
| 401 en `refresh` | No hay sesión → login (sin reintento). |
| 403 `password_change_required` | Ir a «cambiar contraseña». |
| 403 `forbidden` | Mostrar «sin permiso»; **no** cerrar sesión ni renovar. |
| 403 `csrf_*` | Error de configuración; no reintentar. |
| 429 | Respetar `Retry-After`. |

### Evitar ciclos de interceptores
- El interceptor **no** debe intentar renovar ante un 401 de `/api/auth/login`, `/api/auth/refresh` ni `/api/auth/logout` (se excluyen por URL o por un `HttpContextToken`).
- La llamada de refresh se hace **sin pasar por la lógica de reintento** (contexto marcado) para que su 401 no dispare otro refresh.
- Límite de **un** reintento por petición (marca en el contexto); si vuelve a dar 401 → login.
- El interceptor que añade `Authorization` no debe añadirlo a las rutas con cookie (inofensivo, pero innecesario) y añade `X-EduTrak-Client: web` + `withCredentials` solo a `/api/auth/login|refresh|logout`.

### Reintentos inseguros de operaciones de escritura
- Un `POST`/`PATCH`/`PUT` que recibe 401 por access token vencido **no se ejecutó** (la autenticación falla antes de cualquier efecto), por lo que reintentarlo **una vez** tras renovar es seguro.
- **No** reintentes automáticamente una escritura que falló por **error de red o timeout** (puede haberse ejecutado): confirma el estado leyéndolo, o pide al usuario que reintente. Esto aplica sobre todo a altas, pases de lista, calificaciones y justificantes, que no son idempotentes (algunos responden 409 si se repiten).
- Nunca reintentes un `login` automáticamente.

## 10. Logout
1. `POST /api/auth/logout` (sin cuerpo, con `X-EduTrak-Client`, `withCredentials`). Hazlo **aunque el access token haya vencido**.
2. Ignora el resultado (siempre 204); si la red falla, informa al usuario de que la sesión puede seguir abierta en el servidor.
3. Limpia el estado en memoria (access token, `user`, cachés) y navega a login.
4. **[Recomendación]** avisa a las demás pestañas por `BroadcastChannel`.
Los access tokens de esa sesión dejan de funcionar **de inmediato** en el servidor (el backend consulta la sesión en cada petición): un token que sigue «vigente» por su `access_expires_at` no sirve tras el logout, ni al llegar `session_expires_at`, ni si la cuenta se desactiva o cambia su contraseña desde otro dispositivo. Por eso `access_expires_at` puede ser posterior a `session_expires_at`: **manda `session_expires_at`**.

### Ignorar una respuesta de refresh que llega después del logout
Un refresh puede estar en vuelo cuando el usuario pulsa «cerrar sesión» (o cuando otra pestaña lo hace). Si su respuesta 200 llega después, **no debe reactivar la sesión**:
1. Mantén en el servicio de sesión un **contador de generación** (`sessionEpoch`) que se incrementa en cada logout, en cada login y al recibir el aviso de logout de otra pestaña.
2. Al iniciar un refresh, guarda el valor actual; al llegar la respuesta, si el contador cambió, **descártala** (no guardes el access token ni el `user`, no programes renovaciones, no navegues). Con un `Observable`, `takeUntil(logout$)`/`switchMap`; con promesas, la comparación de generación.
3. Marca el estado como «cerrado» **antes** de enviar el `POST /api/auth/logout`, para que ninguna respuesta tardía lo pise.
4. **[Implementado] respaldo en el servidor:** si el logout se envía con la cookie vieja mientras el refresh está en vuelo (≤ 10 s), el backend cierra también la sesión que el refresh crea; el access token y la cookie que lleguen tarde son inservibles (401). Aun así descártalos en el cliente: la respuesta tardía puede traer un `Set-Cookie` que el navegador aplica; la sesión ya está cerrada en el servidor, así que el siguiente refresh dará 401 y llevará a login.
5. Un logout que no obtiene respuesta (red) no demuestra que la sesión siga abierta: deja el estado local cerrado y vuelve a intentar el logout cuando haya conexión si el navegador aún conserva la cookie.

## 11. Configuración local (resumen)
| Objetivo | Backend (`.env`) | Angular |
|---|---|---|
| Mismo origen (recomendado) | `AUTH_ALLOWED_ORIGINS=http://localhost:4200`, `CORS_ALLOWED_ORIGINS` vacío | `proxy.conf.json` `/api → :8080`; URLs relativas |
| Orígenes distintos | `CORS_ALLOWED_ORIGINS=http://localhost:4200`, `AUTH_ALLOWED_ORIGINS=http://localhost:4200` | URL absoluta `http://localhost:8080`; `withCredentials: true` |
| El navegador rechaza la cookie `Secure` en http | `APP_ENV=development` + `AUTH_COOKIE_INSECURE_DEV=true` | — |
Usuarios de demostración: `go run ./cmd/seed demo` (datos ficticios; la contraseña de demostración está documentada en el README del backend).

## 12. Pruebas de integración que deberá tener la Fase 9.2
1. Login correcto: access token en memoria, **nada** en `localStorage`/`sessionStorage`, `user` con roles; la cookie no es legible por `document.cookie`.
2. Login incorrecto (401) y cuenta desactivada (403 `account_inactive`): sin sesión.
3. Recarga de página: restaura la sesión vía refresh y conserva rol y ruta.
4. Sin sesión (401 en refresh): queda anónimo y redirige a login sin mostrar error.
5. 401 por access token vencido en una ruta de negocio: **un** refresh, **un** reintento, resultado correcto.
6. N peticiones simultáneas con token vencido → **un solo** refresh.
7. Dos pestañas refrescando a la vez → ambas terminan con sesión válida (Web Locks) o la perdedora reintenta una vez.
8. Refresh que da 401 → logout local sin bucle de interceptores.
9. Logout con access token vencido → 204, estado limpio, login; el access token anterior ya no sirve.
10. `must_change_password: true` tras login y tras refresh → redirección a cambio de contraseña; tras cambiarla, acceso normal.
11. 403 `forbidden` no cierra la sesión; 403 `csrf_*` no se reintenta.
12. Escritura con fallo de red → no se reintenta automáticamente.
13. Las tres rutas con cookie llevan `X-EduTrak-Client: web` y `withCredentials`; ninguna otra ruta lleva la cabecera.
14. Contra un backend real (HTTPS local o proxy): cookie `HttpOnly`/`Secure`/`SameSite=Strict`/`Path=/api/auth` presente tras login y borrada tras logout.
