# Plan de integración de la autenticación HTTP Angular ↔ Go

> **ACTUALIZACIÓN (Fase 9.1): la parte de backend de este plan está IMPLEMENTADA.** Decisiones tomadas: cookie `HttpOnly` para el refresh token (alternativa recomendada), **sin** modo alternativo por cuerpo, tope absoluto de sesión de 30 días configurable y logout por cookie. Lo que describen las secciones de abajo como «estado actual» corresponde a la línea base de la Fase 8; el comportamiento vigente está en [`HTTP_AUTH_IMPLEMENTATION.md`](HTTP_AUTH_IMPLEMENTATION.md) y la guía para Angular en [`ANGULAR_AUTH_INTEGRATION_GUIDE.md`](ANGULAR_AUTH_INTEGRATION_GUIDE.md). La Fase 9.2 (Angular) aún no se ha realizado.

> Fase 8: **análisis y recomendación**. No se ha cambiado ningún endpoint de autenticación ni el transporte del refresh token, y no se ha tocado el frontend. La implementación queda reservada para la **Fase 9, previa aprobación**. Todo lo marcado «verificado» se comprobó leyendo el código de `internal/identity`, `internal/platform/httpx` y `internal/platform/netx`; lo marcado «recomendación» o «propuesta» **no existe todavía**.

## 1. Estado actual de Identity (verificado)

| Aspecto | Comportamiento actual |
|---|---|
| Credenciales | Número institucional de 8 dígitos + contraseña (≥ 10 caracteres). Argon2id. |
| `POST /api/auth/login` | Público. Cuerpo JSON. Responde `200` con `token_type`, `access_token`, `access_expires_at`, **`refresh_token`**, `refresh_expires_at` y `user` en el **cuerpo**. Errores: 401 `invalid_credentials` (mismo mensaje para cuenta inexistente o contraseña errónea), 403 `account_inactive`, 429 `too_many_attempts` + `Retry-After`. |
| Límite de intentos | En memoria (por proceso), antes de consultar al usuario: 5 fallos por cuenta+IP y 150 por IP en 15 min. **Depende de la IP real** (`netx.ClientIP`). |
| Access token | JWT HS256 con `sub`/`sid`, TTL 15 min (`ACCESS_TOKEN_TTL`). En **cada** petición se valida contra su sesión (no revocada, no vencida) y contra el usuario (activo); **los roles se leen de la base de datos en cada petición**, no del token. |
| Refresh token | Cadena aleatoria opaca; en base de datos solo su SHA-256 (`auth_sessions`). TTL 168 h (`REFRESH_TOKEN_TTL`). |
| `POST /api/auth/refresh` | Público. Cuerpo `{"refresh_token":"…"}`. Rota: la sesión vieja queda `ROTATED`, se crea una nueva y se devuelve el mismo formato que el login. El refresh token es **de un solo uso**. |
| Reutilización | Un token ya rotado se trata como reintento benigno (401 simple) durante `ReuseGrace` = **10 s**. Pasado ese plazo se interpreta como robo: se revocan **todas** las sesiones activas del usuario (`REUSE_DETECTED`) y se audita `identity.refresh_reuse_detected`. Logout, cambio o reseteo de contraseña revocan sin provocar cascada y su refresh token da 401 simple. |
| `POST /api/auth/logout` | **Exige access token** (`Bearer`) y revoca la sesión de ese token (`sid`). 204, idempotente. Con el access token vencido responde 401 y la sesión **sigue viva hasta que venza el refresh token**. |
| `GET /api/auth/me` | Cuenta propia (`id`, `institutional_number`, `email`, nombre, `roles`, `must_change_password`). |
| `PATCH /api/auth/password` | `{current_password,new_password}`. Conserva la sesión actual y revoca las demás (`PASSWORD_CHANGED`). 204. (El análisis del frontend decía «PUT/POST»: el método real es **PATCH**.) |
| `must_change_password` | Cuentas nuevas o con reseteo del ADMIN: solo funcionan `me`, `logout` y `password`; el resto responde 403 `password_change_required`. El refresh sigue funcionando. |
| Usuarios | `POST /api/admin/users` (solo ADMIN) y `PUT /api/admin/users/{id}/password` (solo ADMIN). **No existe** `GET /api/admin/users` (el análisis del frontend lo daba por existente). |
| CORS | Orígenes exactos de `CORS_ALLOWED_ORIGINS` (nunca `*`), sin `Access-Control-Allow-Credentials`; métodos `GET, POST, PUT, PATCH, OPTIONS`; cabeceras permitidas `Authorization, Content-Type`; expone `X-Request-Id, Retry-After, Content-Disposition, WWW-Authenticate`. |
| Cookies | **Ninguna.** No hay `Set-Cookie` ni lectura de cookies en el backend. Por eso hoy no existe superficie CSRF. |
| Cabeceras de seguridad | `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, CSP `default-src 'none'`. |
| Auditoría | `user_created`, `password_changed`, `password_reset`, `logout`, `refresh_reuse_detected`. Login (exitoso o fallido) **no** se audita (decisión documentada). Nunca se registran tokens ni contraseñas. |
| Cuerpos JSON | Rechazan campos desconocidos (400) y `Content-Type` distinto de JSON (415); **un `Content-Type` ausente se trata como JSON** (relevante para CSRF, ver §5). |
| Expiración | Cada rotación crea una sesión nueva con vigencia `ahora + REFRESH_TOKEN_TTL`: la sesión es **deslizante** (dura mientras se use al menos una vez cada 7 días). No hay una vigencia máxima absoluta. |

## 2. Qué se puede integrar sin cambios y qué requiere adaptación

| Pieza del frontend | Contrato del backend | Compatibilidad |
|---|---|---|
| `AuthApi.login` | `POST /api/auth/login` | Directa; mapear `user` (incluye `email`) y las fechas ISO a `Date`. |
| `AuthApi.me` | `GET /api/auth/me` | Directa. |
| `AuthApi.changePassword` | `PATCH /api/auth/password` | Directa (método PATCH). Códigos `wrong_current_password` (422) y `same_password` (422). |
| `AuthApi.logout` | `POST /api/auth/logout` | Directa **solo con access token vigente**; ver §6 para el caso de token vencido. |
| `AuthApi.refresh` | `POST /api/auth/refresh` | Con transporte actual: cuerpo. Con cookie: sin cuerpo (Fase 9). |
| `AuthApi.restore` (pista de sesión del mock) | — | No aplica: la restauración real es un refresh. |
| Guards y `SessionStore` | — | Sin cambios de contrato; el almacén conserva el access token en memoria. |
| Manejo de errores | `{error:{code,message,request_id}}` | Mapear por `code` y registrar `request_id`. |
| `must_change_password` | 403 `password_change_required` | Directa: redirigir al cambio obligatorio (el flujo ya existe en el frontend). |

## 3. Alternativas evaluadas

### Alternativa A — tokens únicamente en memoria

- **Seguridad:** ninguna credencial de larga vida queda en disco del navegador; un cierre de pestaña la destruye. **No** protege frente a XSS: un script inyectado puede leer las variables de la aplicación mientras la página está abierta (o simplemente llamar a la API con el token en memoria).
- **Recarga y nuevas pestañas:** el refresh token vive en memoria de **una** pestaña. Recargar o abrir otra pestaña = **volver a iniciar sesión**. Con Web Locks/`BroadcastChannel` se puede compartir el token entre pestañas abiertas, pero no sobrevive a una recarga completa del navegador.
- **Expiración:** el access token (15 min) se renueva con el refresh en memoria; si el navegador suspende o descarta la pestaña (frecuente en móviles, justo el caso del alumno que escanea un QR), la sesión se pierde.
- **Cierre de sesión:** simple: se borran las variables y se llama a `logout`.
- **Límites:** UX pobre en móvil; no cumple «recuperación de sesión». Guardar el refresh token en `localStorage`/`sessionStorage` para mitigarlo **queda descartado** (es exactamente la exposición que se quiere evitar).
- **Coste:** cero cambios en Go. Compatible con el contrato actual.

### Alternativa B — refresh token en cookie `HttpOnly` (+ access token en memoria)

- **Qué protege:** el refresh token deja de ser legible desde JavaScript, así que un XSS **no puede exfiltrarlo** ni usarlo fuera del navegador de la víctima. **No elimina el XSS**: mientras la página está comprometida el atacante puede pedir un access token (`POST /auth/refresh` desde la propia página) y usar la API como el usuario. HttpOnly reduce el daño (no hay robo persistente del refresh token), no lo evita.
- **Recarga y nuevas pestañas:** la aplicación, al arrancar, llama a `POST /api/auth/refresh` sin cuerpo; el navegador envía la cookie; la respuesta trae un access token y rota la cookie. La sesión sobrevive a recargas, pestañas nuevas y suspensión del navegador (mientras la cookie no venza).
- **CSRF (hay que diseñarlo):** al introducir una cookie aparece una credencial ambiental. **Solo** los endpoints que leen la cookie (`/api/auth/refresh` y, si se decide, `/api/auth/logout`) son vulnerables; el resto sigue exigiendo `Authorization: Bearer`, que el navegador no añade solo. Aun así:
  - `SameSite` **no** sustituye a una defensa CSRF: `Strict` ayuda mucho cuando frontend y API son del mismo sitio, pero depende del navegador y no cubre subdominios hermanos comprometidos.
  - Hoy un `Content-Type` ausente se interpreta como JSON, así que una petición `fetch(..., {mode:'no-cors', credentials:'include'})` sin cuerpo es una «petición simple» que **no** dispara preflight y llevaría la cookie.
  - Defensa recomendada (en capas): `SameSite=Strict` + validación de `Origin` en los endpoints con cookie (rechazar con 403 si llega un `Origin` que no sea el propio origen/orígenes permitidos) + exigir una cabecera personalizada (p. ej. `X-Requested-With: edutrak`), que obliga a preflight y solo pasa si el origen está permitido.
  - El impacto de un CSRF sobre `refresh` es bajo (la respuesta no es legible entre orígenes; rotaría la cookie y la víctima tendría que refrescar), sobre `logout` es un cierre de sesión forzado. Aun así se cierra por principio.
- **Atributos de la cookie (recomendación):** nombre `__Secure-edutrak_rt` (el prefijo `__Secure-` exige `Secure`; `__Host-` obligaría a `Path=/`, que enviaría la cookie en todas las rutas); `HttpOnly`; `Secure`; `SameSite=Strict`; `Path=/api/auth` (solo se envía a los endpoints que la necesitan); **sin `Domain`** (cookie de host exacto, no se comparte con subdominios); `Max-Age` = `REFRESH_TOKEN_TTL` (se renueva en cada rotación).
- **Rotación y revocación:** sin cambios de lógica: cada refresh emite una cookie nueva (`Set-Cookie`) y el token anterior queda `ROTATED`. La detección de reutilización sigue igual. Logout borra la cookie (`Max-Age=0`) y revoca la sesión.
- **Renovación concurrente:** dos pestañas que refrescan a la vez enviarían la misma cookie; la segunda cae dentro de la ventana de gracia de 10 s (401 simple, sin revocar), y el cliente reintenta con la cookie ya rotada. Para evitarlo desde el principio: una sola renovación en vuelo por pestaña (single-flight) y entre pestañas `navigator.locks` (+ `BroadcastChannel` para repartir el access token).
- **Compatibilidad con el contrato actual:** el refresh por cuerpo puede mantenerse (clientes no navegador, pruebas, scripts) mientras se añade la cookie; lo que cambiaría es que, en modo cookie, **la respuesta deja de incluir `refresh_token` en el cuerpo** (si se siguiera devolviendo, JavaScript podría leerlo y guardarlo, anulando el beneficio).
- **Desarrollo local:** Angular en `http://localhost:4200` y Go en `http://localhost:8080` son el mismo *sitio* (puertos distintos) pero distinto *origen*. Con `Secure` la cookie solo funciona en navegadores que tratan `localhost` como contexto seguro (Chrome y Firefox sí, Safari no). Recomendación: **usar el proxy de desarrollo de Angular** (`/api` → `http://localhost:8080`) para que el navegador vea un único origen, igual que en producción; así no hace falta CORS con credenciales en desarrollo.
- **Producción:** HTTPS obligatorio (`Secure`), terminación TLS en NGINX.

### Comparación

| Criterio | A: memoria | B: cookie HttpOnly |
|---|---|---|
| Robo del refresh token por XSS | No persistente, pero legible mientras la pestaña vive | **No legible** |
| Uso de la sesión por XSS en vivo | Posible | Posible |
| Recarga / pestaña nueva / móvil suspendido | Se pierde la sesión | **Se recupera** |
| CSRF | No aplica | Hay que defenderlo (Origin + cabecera + SameSite) |
| Cambios en Go | Ninguno | Moderados (ver §5) |
| Cambios en Angular | Moderados | Moderados |
| Complejidad operativa | Baja | Media (HTTPS, mismo origen) |

## 4. Recomendación

**Alternativa B desplegando Angular y la API bajo el mismo origen detrás de NGINX**, con el access token solo en memoria.

- **Mismo origen:** NGINX sirve el build de Angular en `/` y proxifica `/api/` a Go. Ventajas: sin CORS (se puede dejar `CORS_ALLOWED_ORIGINS` vacío en producción: el navegador aplica la misma política de origen), la cookie con `Path=/api/auth` y `SameSite=Strict` funciona de forma natural, una sola URL pública, una sola configuración de TLS/HSTS. En desarrollo, el proxy de Angular reproduce lo mismo.
- **Estrategia por fases** para no bloquear al frontend: (9.1) Angular implementa `HttpClient`, interceptores y el `AuthApi` real **con el contrato actual** (tokens en memoria; recargar = iniciar sesión) detrás de la misma interfaz; (9.2) el backend añade el transporte por cookie de forma retrocompatible; (9.3) Angular pasa a restaurar la sesión con `refresh`. La interfaz `AuthApi` no cambia entre 9.1 y 9.3.
- **Decisiones que necesitan aprobación:** (1) adoptar B; (2) si se deja el refresh por cuerpo como modo alternativo o se elimina; (3) vigencia **absoluta** máxima de sesión (hoy es deslizante e ilimitada mientras se use) — propuesta: 30 días absolutos; (4) si `logout` debe poder ejecutarse solo con la cookie (propuesta: sí, ver §6).

## 5. Cambios necesarios en Go (Fase 9, no implementados)

1. **Configuración nueva:** `AUTH_REFRESH_TRANSPORT` = `body` (actual, por defecto) | `cookie`; `AUTH_COOKIE_NAME` (por defecto `__Secure-edutrak_rt`), `AUTH_COOKIE_PATH` (`/api/auth`), `AUTH_COOKIE_SECURE` (`true` en producción; el arranque falla si producción lo desactiva), `AUTH_COOKIE_SAMESITE` (`Strict`). En producción, `cookie` exigiría HTTPS (`APP_ENV=production`).
2. **Login y refresh:** en modo `cookie` emitir `Set-Cookie` con el refresh token y **omitir `refresh_token` del cuerpo** (el esquema OpenAPI lo marcaría como opcional). `refresh_expires_at` se mantiene en el cuerpo (no es secreto).
3. **Refresh:** aceptar el token de la cookie cuando el cuerpo viene vacío; responder `401` y **borrar la cookie** (`Max-Age=0`) si el token es inválido/vencido/revocado.
4. **Logout:** aceptar `Authorization` **o** la cookie (hoy exige access token vigente); revocar la sesión correspondiente y borrar la cookie. Sin esto, un usuario con el access token vencido «cierra sesión» en el navegador sin revocarla en el servidor.
5. **CSRF** en los endpoints que leen la cookie: validar `Origin` (si está presente y no coincide con el origen público configurado → 403) y exigir la cabecera personalizada; rechazar `Content-Type` ausente o no JSON también en estos endpoints. Pruebas negativas incluidas.
6. **CORS (solo si se mantiene un origen distinto):** `Access-Control-Allow-Credentials: true` con origen exacto (ya es exacto), añadir la cabecera personalizada a `Access-Control-Allow-Headers`; en el despliegue de mismo origen no se necesita.
7. **Sesión absoluta (si se aprueba):** columna/regla de vigencia máxima en la creación de la sesión rotada (requeriría una migración nueva; **no** se editan migraciones históricas).
8. **Rate limiting:** extender (o conservar) el límite a `/api/auth/refresh` por IP; hoy solo se limita el login.
9. **Pruebas:** Set-Cookie con todos los atributos; cookie ausente/alterada; rotación y reutilización con cookie; logout con y sin access token; CSRF (Origin ajeno, sin cabecera); modo `body` sin regresiones; la respuesta no contiene `refresh_token` en modo `cookie`.

## 6. Cambios necesarios en Angular (Fase 9, no implementados)

- `provideHttpClient(withInterceptors(...))`: interceptor de **autorización** (añade `Authorization: Bearer` solo a `/api/...`, nunca a URLs externas), interceptor de **errores** (mapea `{error:{code,message,request_id}}`, registra `request_id`) y interceptor de **renovación** (ante 401 con token vencido llama a refresh una sola vez y reintenta **una** vez; nunca reintenta escrituras no idempotentes tras un error de red).
- `HttpAuthApi` implementa la interfaz `AuthApi`; `MOCK_WIRING` y el artefacto de producción siguen sin contener mocks. Con `withCredentials: true` **solo** en `/api/auth/refresh` y `/api/auth/logout`.
- **Single-flight** del refresh dentro de la pestaña y `navigator.locks` + `BroadcastChannel` entre pestañas.
- **Arranque de la aplicación (`APP_INITIALIZER`):** intentar `refresh`; si responde 401, mostrar login; si 200, cargar `me` y continuar. Mientras tanto, los guards esperan a que el estado de sesión esté resuelto (evita parpadeo hacia `/login`).
- **Logout:** `POST /logout`; limpiar el estado en memoria aunque falle la llamada; con el access token vencido, primero refrescar o usar el logout por cookie (§5.4).
- **Tokens vencidos:** si el refresh devuelve 401 → limpiar estado y redirigir a login conservando solo un `returnUrl` interno.
- **Seguridad del cliente:** nada de tokens en `localStorage`/`sessionStorage`, URL, logs ni mensajes de error; CSP en NGINX para los activos de Angular (`default-src 'self'`, sin `unsafe-inline` si es viable); sin `innerHTML` sin sanitizar.
- **Descarga de evidencias y multipart:** `fetch`/`HttpClient` con el token y `blob()`; `FormData` con campos de texto **antes** de los archivos y sin fijar `Content-Type` (ver `docs/FRONTEND_INTEGRATION.md`).
- **Proxy de desarrollo:** `proxy.conf.json` con `/api` → `http://localhost:8080` y `changeOrigin` desactivado para conservar el origen.

## 7. Flujos propuestos (modo cookie)

**Login:** `POST /api/auth/login {institutional_number,password}` → `200` con `access_token`, `access_expires_at`, `refresh_expires_at`, `user` + `Set-Cookie: __Secure-edutrak_rt=…; HttpOnly; Secure; SameSite=Strict; Path=/api/auth; Max-Age=…` (sin `refresh_token` en el cuerpo). Si `must_change_password`, redirigir a cambio obligatorio.

**Petición normal:** `Authorization: Bearer <access>`; 401 → refresh (§refresh) y un solo reintento.

**Refresh:** `POST /api/auth/refresh` (sin cuerpo, `credentials: 'include'`, cabecera anti-CSRF) → `200` + cookie rotada y nuevo `access_token`; `401` → cookie borrada → login.

**Recuperación de sesión (recarga):** arranque → refresh → `me` → continuar; `401` → login.

**Logout:** `POST /api/auth/logout` (Bearer o cookie) → `204` + cookie borrada; el cliente descarta el access token.

**Cambio de contraseña:** `PATCH /api/auth/password` (Bearer); las demás sesiones del usuario se revocan, la actual continúa.

## 8. NGINX y entorno (referencia, sin cambios de infraestructura en esta fase)

- Servir Angular en `/` (con `try_files … /index.html`) y `location /api/ { proxy_pass http://<api>:8080; }`.
- `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;` y `proxy_set_header Host $host;` Go **solo** lee `X-Forwarded-For` si el *peer* está en `TRUSTED_PROXIES` y recorre la cadena de derecha a izquierda, así que las entradas que anteponga el cliente no cuentan. **`TRUSTED_PROXIES` debe contener la dirección con la que NGINX alcanza a Go**; si no, para Go todos los clientes tendrían la IP de NGINX y: (a) el límite de login por IP (150 / 15 min) se compartiría entre todos los usuarios, y (b) el check-in por QR validaría la red de NGINX en lugar de la del alumno.
- Subidas de evidencias: el límite del backend es **5 archivos × 10 MiB + 1 MiB de formulario = 51 MiB** por solicitud; NGINX necesita `client_max_body_size` ≥ 52m y tiempos (`client_body_timeout`, `proxy_read_timeout`) coherentes con el límite de lectura de 2 min del backend. Si NGINX queda por debajo, el usuario vería `413` de NGINX (sin el cuerpo JSON estándar).
- HSTS, `X-Content-Type-Options`, CSP del frontend y redirección HTTP→HTTPS en NGINX. `STORAGE_DIR` jamás bajo una ruta servida por NGINX.

## 9. Riesgos

| Riesgo | Mitigación |
|---|---|
| XSS en Angular sigue pudiendo usar la sesión en vivo | CSP, sanitización de Angular, sin scripts de terceros, access token de 15 min, auditoría de dependencias |
| CSRF sobre `refresh`/`logout` | SameSite=Strict + Origin + cabecera personalizada + pruebas negativas |
| Sesión deslizante sin límite | Vigencia absoluta (decisión pendiente) |
| IP de clientes incorrecta tras NGINX | `TRUSTED_PROXIES` correcto y verificado con un móvil en la red del campus y otro con datos |
| Condiciones de carrera entre pestañas | single-flight + Web Locks; la gracia de 10 s evita falsos positivos de robo |
| Rate limit en memoria (una sola instancia) | Si hay más de una instancia, mover el almacén (documentado en `ports.LoginLimiter`) |
| Cookie `Secure` en desarrollo | Proxy de Angular con origen único; probar en Chrome/Firefox |

## 10. Criterios de aceptación de la Fase 9 (propuestos)

1. Login, refresh, logout, `me` y cambio de contraseña funcionan de punta a punta desde Angular contra el backend real, en los cuatro roles.
2. El refresh token **no** es legible desde JavaScript, no aparece en el cuerpo de ninguna respuesta (modo cookie), ni en `localStorage`/`sessionStorage`/URL/logs.
3. Recargar la página y abrir una pestaña nueva conservan la sesión; un refresh token vencido o revocado lleva a login sin bucles.
4. Dos pestañas renovando a la vez no provocan revocación de sesiones ni cierres espurios.
5. Pruebas negativas de CSRF en `refresh` y `logout` (Origin ajeno, sin cabecera) devuelven 403; el modo `body` conserva su comportamiento y sus pruebas.
6. `must_change_password` bloquea el resto de la API y el flujo de cambio obligatorio funciona.
7. El artefacto de producción de Angular no contiene mocks ni credenciales; `go test ./... -race` y las suites del frontend siguen en verde.
8. Documentación (`docs/FRONTEND_INTEGRATION.md`, OpenAPI, README, configuración de NGINX de referencia) actualizada, y la aprobación explícita de las decisiones del §4.
