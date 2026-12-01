# Autenticación HTTP del cliente web — implementación (Fase 9.1)

> Describe lo **implementado y verificado** en el backend. Las recomendaciones futuras están marcadas como tales. Referencias: contrato en [`api/openapi.yaml`](../api/openapi.yaml), guía para Angular en [`ANGULAR_AUTH_INTEGRATION_GUIDE.md`](ANGULAR_AUTH_INTEGRATION_GUIDE.md), validación en [`PHASE9_1_VALIDATION_REPORT.md`](PHASE9_1_VALIDATION_REPORT.md), plan original en [`HTTP_AUTH_INTEGRATION_PLAN.md`](HTTP_AUTH_INTEGRATION_PLAN.md).

## 1. Decisiones

| # | Decisión | Implementación |
|---|---|---|
| 1 | Access token solo en memoria del frontend | JWT HS256 (`sub`, `sid`, 15 min) en el cuerpo de login/refresh. El backend no lo guarda ni lo envía en cookie. |
| 2 | Refresh token en cookie `HttpOnly` | `Set-Cookie` en login y refresh. **Nunca** aparece en un JSON (ni en entrada ni en salida). |
| 3 | `Secure` obligatoria en producción | Por defecto la cookie es `Secure` con prefijo `__Secure-`; la única forma de quitarla es `AUTH_COOKIE_INSECURE_DEV=true`, rechazada fuera de `APP_ENV=development`. |
| 4–6 | `SameSite=Strict`, sin `Domain`, ruta restringida | `SameSite=Strict`, host-only, `Path=/api/auth`. |
| 7–9 | Rotación, revocación, reutilización | Reutiliza el mecanismo existente (sin duplicarlo): un solo uso, `ROTATED`/`LOGOUT`/… y detección de reuso tras 10 s. |
| 10 | CSRF | `Origin` exacto + cabecera `X-EduTrak-Client: web` + `SameSite=Strict` (§6). |
| 11 | Recuperar sesión al recargar | `POST /api/auth/refresh` con la cookie (§4). |
| 12 | Logout con cookie y access token vencido | `POST /api/auth/logout` identifica la sesión **solo** por la cookie (§5). |
| 13 | Tope absoluto de 30 días configurable | `SESSION_ABSOLUTE_TTL`, columna `auth_sessions.absolute_expires_at` (migración 0013) (§7). |
| 14 | Expiración por inactividad conservada | `REFRESH_TOKEN_TTL` (168 h) sin cambios. |
| 15 | Mismo origen en producción | Documentado (§9); no se configuró NGINX ni AWS. |

Arquitectura (hexagonal, sin dependencias nuevas):

| Capa | Pieza |
|---|---|
| Dominio | `domain.Session.AbsoluteExpiresAt`, `Session.IsActive` (falla cerrado). No conoce `net/http`. |
| Caso de uso | `application.Service`: `SessionAbsoluteTTL`, rotación que hereda el límite, `Logout(ctx, refreshToken)`, `AuthResult.RefreshToken` (para el adaptador) y `SessionExpiresAt`. |
| Persistencia | `postgres.SessionRepository` (nueva columna). |
| Transporte HTTP | `identity/adapters/http/cookie.go` (`CookieConfig`: nombre, `Secure`, ruta; crear **y** borrar con los mismos atributos) y `handler.go` (`WebConfig`). |
| CSRF | `platform/httpx/csrf.go` (`RequireWebOrigin`). |
| CORS | `platform/httpx/middleware.go` (`CORSWithCredentials`). |
| Configuración | `platform/config` (`SESSION_ABSOLUTE_TTL`, `AUTH_ALLOWED_ORIGINS`, `AUTH_COOKIE_INSECURE_DEV`). |

## 2. Cookie

| Atributo | Valor |
|---|---|
| Nombre | `__Secure-edutrak_refresh` (modo local explícito: `edutrak_refresh`) |
| Valor | token opaco de 256 bits (base64url); en BD solo su SHA-256. Sin datos personales. |
| `HttpOnly` | sí |
| `Secure` | sí (no en el modo local explícito) |
| `SameSite` | `Strict` |
| `Path` | `/api/auth` (rutas reales: `login`, `refresh`, `logout`, `me`, `password`; `me` y `password` la ignoran) |
| `Domain` | ausente (host-only) |
| `Max-Age` / `Expires` | hasta el fin efectivo de la sesión (`min(ahora + REFRESH_TOKEN_TTL, tope absoluto)`); nunca se renueva más allá del tope |
| Borrado | `Max-Age=0`, `Expires` en 1970, mismo nombre, `Path` y atributos |
| `__Host-` | **no** se usa: exige `Path=/` |

## 3. Login — `POST /api/auth/login`
- **Entrada:** `{"institutional_number":"40000001","password":"…"}` + `Origin` permitido + `X-EduTrak-Client: web` + `Content-Type: application/json` (otro → 415).
- **Orden:** CSRF → límite de intentos (cuenta+IP e IP, antes de consultar al usuario) → validación → contraseña (Argon2id, con tiempo constante para cuentas inexistentes) → cuenta activa → sesión.
- **200:** `{token_type:"Bearer", access_token, access_expires_at, session_expires_at, user:{id, institutional_number, email, first_name, last_name, roles[], must_change_password}}` + `Set-Cookie`.
- **Errores:** 401 `invalid_credentials` (cuenta inexistente y contraseña errónea, idénticos), 403 `account_inactive` (contraseña correcta pero cuenta desactivada; solo lo ve quien conoce la contraseña), 403 `csrf_*`, 415, 400, 422, 429 + `Retry-After`. Un login fallido no toca la cookie.
- `must_change_password` se devuelve tal cual; el bloqueo lo aplica el backend en cada petición.
- Cada login crea una sesión nueva; la cookie se sobrescribe. Las sesiones previas de otros dispositivos siguen vigentes hasta su expiración (comportamiento anterior, sin cambios).

## 4. Refresh — `POST /api/auth/refresh`
- **Sin cuerpo.** La credencial es la cookie. Un token en cuerpo, query, cabecera o `Authorization` **se ignora** (no hay modo alternativo).
- **Orden:** CSRF → cookie → sesión por hash → ¿revocada? (reglas de reuso) → ¿vigente? (inactividad **y** tope absoluto) → usuario activo → rotación atómica → nueva cookie.
- **Rotación atómica:** `UPDATE auth_sessions SET revoked_at … WHERE id = $1 AND revoked_at IS NULL` y la creación del sucesor van en **una transacción**; solo una de varias peticiones simultáneas obtiene `true`. Verificado con 12 refresh simultáneos sobre PostgreSQL real: exactamente 1 `200` y 11 `401`, un solo sucesor.
- **200:** igual que login (`access_token` nuevo, `user` con roles y `must_change_password` **actuales**, `session_expires_at` **sin cambio**) + `Set-Cookie` nueva.
- **401** idéntico para: cookie ausente/desconocida, sesión revocada (cualquier motivo), expirada por inactividad o por tope absoluto, usuario inexistente o desactivado, perdedor de una carrera. **No modifica la cookie** (la del ganador ya está en el navegador; borrarla desde la respuesta del perdedor la destruiría).
- Reutilizar un token `ROTATED` pasados 10 s revoca todas las sesiones del usuario (`REUSE_DETECTED`) y audita `identity.refresh_reuse_detected`. No se amplió la tolerancia.
- Una sesión vencida por el tope **no** es una reutilización (sin cascada, sin auditoría).
- No puede saltarse el cambio obligatorio de contraseña: el access token emitido sigue sujeto a `must_change_password` en cada petición.

## 5. Logout — `POST /api/auth/logout`
- Identifica la sesión **solo** por la cookie: funciona con el access token vencido y no puede cerrar sesiones ajenas (hay que conocer el secreto). Un `Authorization` enviado se ignora.
- **Siempre 204 y borra la cookie**: sesión viva (se revoca con `LOGOUT` y se audita una vez), ya revocada, expirada, cookie inválida o ausente, usuario desactivado o con contraseña pendiente. Repetirlo es inocuo.
- **Sin cascada hacia otras sesiones:** un token revocado (cualquier motivo) o rotado hace más de 10 s no toca nada, así que un logout con una cookie obsoleta no cierra al sucesor vivo. **Única excepción, dentro de la gracia de 10 s ya existente:** si el token enviado fue rotado hace ≤ 10 s, el logout cierra además la sesión que esa rotación creó (la identifica porque una rotación guarda el mismo instante en `revoked_at` de la vieja y `created_at` de la nueva). Es lo que impide que un `refresh` y un `logout` concurrentes (dos pestañas, o una respuesta de refresh aún en vuelo) dejen una sesión viva después de un logout confirmado.
- **Access tokens emitidos antes del logout:** quedan invalidados **al instante**, porque `Authenticate` vuelve a leer la sesión en cada petición (`sid`); no conservan validez hasta su expiración. Limitación residual: una petición que ya pasó la autenticación puede terminar de ejecutarse.
- Solo ese dispositivo: las demás sesiones del usuario no se tocan.

## 6. CSRF
Aplica a `login`, `refresh` y `logout` (`me` y `password` usan `Authorization`, que el navegador no añade solo).

| Caso | Resultado |
|---|---|
| `Origin` ausente | 403 `csrf_origin_rejected` |
| `Origin: null` | 403 `csrf_origin_rejected` |
| `Origin` repetido o no incluido en `AUTH_ALLOWED_ORIGINS` (comparación exacta: sin prefijos, sufijos, mayúsculas, barra final ni subdominios) | 403 `csrf_origin_rejected` |
| `Origin` permitido y `X-EduTrak-Client` ausente, repetido o distinto de `web` | 403 `csrf_header_required` |
| Ambos correctos | continúa |
| Preflight `OPTIONS` | lo responde el middleware CORS antes de las rutas (§8) |
| Clientes que no son navegador (curl, Postman, scripts) | deben enviar ellos mismos `Origin` y la cabecera, y gestionar la cookie; no hay modo alternativo ni exención |

Una petición rechazada no lee el cuerpo, no consulta sesiones y no escribe nada (verificado: el número de sesiones no cambia). La cabecera **no es un secreto**; protege porque una página de otro sitio no puede añadirla sin un preflight que CORS solo concede a orígenes configurados. `SameSite=Strict` es una tercera capa, nunca la única.

## 7. Vigencia
| Concepto | Valor | Dónde |
|---|---|---|
| Access token | 15 min (`ACCESS_TOKEN_TTL`, sin cambios) | JWT |
| Inactividad / refresh token | 168 h (`REFRESH_TOKEN_TTL`, sin cambios); se renueva en cada refresh | `auth_sessions.expires_at` |
| **Tope absoluto** | 720 h (`SESSION_ABSOLUTE_TTL`); se fija al iniciar sesión y se **copia** a cada sucesor | `auth_sessions.absolute_expires_at` |
| Fin efectivo | `min(ahora + inactividad, tope)`; `Session.IsActive` exige ambos | |

Validaciones: `SESSION_ABSOLUTE_TTL` positiva, no menor que `REFRESH_TOKEN_TTL` (168 h por defecto) y **como máximo 720 h (30 días)**, el tope aprobado para el MVP (`config.MaxSessionAbsoluteTTL`). Se pueden configurar valores menores (p. ej. 336 h); subir el tope exige modificar esa constante con autorización expresa, no basta una variable de entorno. Un valor mayor impide arrancar.

**Transición (migración 0013, aditiva, sin borrar ni cambiar valores):** las sesiones existentes reciben `absolute_expires_at = expires_at`, es decir, **no se extiende ninguna**. Siguen funcionando hasta la expiración que ya tenían (≤ 7 días) y sus sucesores heredan ese mismo límite; después se inicia sesión de nuevo y se obtienen los 30 días. Además, el cambio de transporte hace que cualquier cliente que dependiera del refresh en el cuerpo deba iniciar sesión otra vez (no existe ninguno conocido: el frontend aún no consume el backend). La columna es `NOT NULL` con `CHECK (absolute_expires_at >= expires_at)`; un valor cero en el dominio se trata como vencido.

## 8. CORS
- `CORS_ALLOWED_ORIGINS`: orígenes exactos; vacío = sin cabeceras CORS (producción con mismo origen). `*` se rechaza al arrancar.
- `Access-Control-Allow-Origin` siempre refleja el origen **exacto** permitido, nunca `*`.
- `Access-Control-Allow-Credentials: true` solo si el origen está **además** en `AUTH_ALLOWED_ORIGINS`.
- `Allow-Headers: Authorization, Content-Type, X-EduTrak-Client`; `Allow-Methods: GET, POST, PUT, PATCH, OPTIONS`; `Max-Age` 10 min.
- Un origen no permitido: sin cabeceras CORS; su preflight recibe 403.
- Los orígenes de desarrollo no se activan solos en producción: el valor por defecto `http://localhost:4200` de `AUTH_ALLOWED_ORIGINS` aplica **solo** con `APP_ENV=development`; producción exige la lista explícita y `https`.

## 9. Producción (mismo origen) y proxies
**Arquitectura prevista (no configurada aquí):** NGINX sirve Angular y reenvía `/api/` a Go; esquema, host y puerto públicos son los mismos, así que no hay CORS (`CORS_ALLOWED_ORIGINS` vacío) y la cookie es de primera parte. Ejemplo **ilustrativo**:
```
location /api/ {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $remote_addr;   # sobrescribe: el cliente no puede inyectar una cadena
    proxy_set_header X-Forwarded-Proto $scheme;
    client_max_body_size 52m;                         # evidencias: ~51 MiB de multipart
}
```
Requisitos:
- `APP_ENV=production` (valor exacto; otro valor no activa las protecciones de producción), `AUTH_ALLOWED_ORIGINS=https://<origen público>`, sin `AUTH_COOKIE_INSECURE_DEV`.
- NGINX debe pasar el `Origin` del navegador sin reescribirlo.
- **`TRUSTED_PROXIES` debe contener la dirección de NGINX** (la que ve Go como `RemoteAddr`). Si no: el límite de intentos por IP se comparte entre todos los usuarios y la red del QR se valida contra NGINX. `X-Forwarded-For` solo se interpreta si el par TCP es un proxy confiable y se recorre de derecha a izquierda; Go **no** deduce HTTPS de ninguna cabecera (la bandera `Secure` es configuración, no inferencia), así que un cliente no puede degradarla.
- No cambió nada de Attendance ni del QR.

## 10. Desarrollo local
| Opción | Cuándo | Configuración |
|---|---|---|
| **Proxy de Angular al mismo origen** (recomendada) | `ng serve` con `proxy.conf.json` `/api → http://localhost:8080` | `AUTH_ALLOWED_ORIGINS=http://localhost:4200`; sin CORS; la cookie es de primera parte. |
| Orígenes distintos | `ng serve` llama a `http://localhost:8080` directamente | `CORS_ALLOWED_ORIGINS=http://localhost:4200` y `AUTH_ALLOWED_ORIGINS=http://localhost:4200`; Angular debe usar `withCredentials: true`. `localhost:4200` y `localhost:8080` son *same-site*, por lo que `SameSite=Strict` funciona. |
| HTTPS local | para ver el comportamiento real de `Secure`/`__Secure-` | Certificado local (p. ej. mkcert) delante; `AUTH_ALLOWED_ORIGINS=https://localhost:4200`. |
| HTTP local con excepción explícita | solo si el navegador rechaza la cookie `Secure` (depende del navegador; no se verificó en este entorno) | `AUTH_COOKIE_INSECURE_DEV=true` con `APP_ENV=development`. Cookie `edutrak_refresh` sin `Secure`. **Rechazado en cualquier otro entorno** (incluido `production`). |

Algunos navegadores tratan `http://localhost` como contexto seguro y aceptan cookies `Secure` allí (no se verificó en este entorno); por eso el modo inseguro no es el predeterminado y es una excepción explícita.

## 11. Compatibilidad con el transporte anterior
**Eliminado** (cambio de contrato deliberado): el refresh token ya no se acepta ni se devuelve en JSON, y `POST /api/auth/refresh` ya no recibe cuerpo. Análisis de consumidores: pruebas de `internal/app` e `identity` (actualizadas), `api/openapi.yaml`, README y `docs/FRONTEND_INTEGRATION.md` (actualizados); `cmd/seed` crea datos por servicio y no usa el endpoint; no se conocen integraciones externas ni scripts; el frontend aún no consume el backend. No existe ningún modo de compatibilidad, así que no hay forma de pedir el token en JSON mediante un parámetro. `POST /api/auth/logout` ya no exige `Authorization`.

Cambios de expectativa en pruebas existentes (todos por el contrato autorizado): refresh/logout por cookie en lugar de cuerpo/Bearer; cabeceras CSRF añadidas por el ayudante de pruebas a las tres rutas; `NewHandler` recibe `WebConfig`; `AUTH_ALLOWED_ORIGINS` obligatorio en la configuración de producción de `config_test`; `Session` sin tope absoluto = vencida; el `INSERT` directo de una prueba de esquema incluye la columna nueva.

## 12. Auditoría y datos sensibles
- Se auditan igual que antes: `identity.logout` (una vez por sesión), `identity.refresh_reuse_detected`, `password_changed`, `password_reset`, `user_created`. Login y refresh exitosos no se auditan (como antes).
- El log de acceso registra método, ruta y estado, nunca cabeceras, cookies, cuerpos ni la query (probado). Los errores no incluyen el token. Las respuestas llevan `Cache-Control: no-store`.

## 13. Limitaciones y riesgos pendientes
1. **Respuesta perdida tras una rotación:** si el `Set-Cookie` de un refresh exitoso nunca llega al navegador, la cookie sigue siendo el token ya rotado: el reintento recibe 401 (no se amplió la tolerancia) y hay que iniciar sesión de nuevo. El sucesor huérfano caduca por inactividad.
2. **XSS:** `HttpOnly` impide robar el refresh token, no que un script malicioso use la sesión mientras la página esté abierta ni que lea el access token en memoria.
3. **Sin rate limit propio en refresh/logout** (solo el de login); los tokens son de 256 bits y la ruta exige CSRF.
4. ~~`APP_ENV` exacto~~ **Resuelto en el cierre de la Fase 9.1:** ver §14.1.
5. Las sesiones no usadas de otros dispositivos persisten hasta su expiración (sin lista de sesiones ni cierre remoto: fuera de alcance).
6. El límite de intentos de login sigue en memoria (una instancia).
7. `Sec-Fetch-Site` no se utiliza (la comprobación de `Origin` y la cabecera son suficientes y deterministas).

## 14. Cierre de la Fase 9.1 (verificaciones adicionales)

### 14.1 `APP_ENV` estricto
Valores admitidos (los únicos que usan el proyecto, sus pruebas, el compose y la infraestructura existente): **`development`** y **`production`**, comparación exacta y sensible a mayúsculas. **Sin definir o en blanco = `development`** (el valor por defecto documentado). Cualquier otro valor (`Production`, `PRODUCTION`, `prod`, `staging`, `test`, `dev`…) **impide arrancar** con `APP_ENV must be exactly "development" or "production"`; nunca se convierte en `development`. Así un error tipográfico no puede saltarse los controles de producción (redes de asistencia, secretos de ejemplo, `AUTH_ALLOWED_ORIGINS` https, `STORAGE_DIR`, etc.). `AUTH_COOKIE_INSECURE_DEV` solo se admite con `development` (o el valor por defecto).
Consumidores: `config.Load`, `logging.New` (JSON solo en producción), `cmd/seed` (se niega en producción), `internal/app` (`ATTENDANCE_ALLOW_ANY_NETWORK` ignorado en producción), `docker-compose.yml` (`development`) y el rol `servidor_web` de Ansible (`production`).

### 14.2 Access token frente al fin de la sesión
`Authenticate` **consulta la sesión y el usuario en BD en cada petición protegida** (una consulta de sesión y una de usuario, ya existentes; no se añadió ninguna). El JWT solo contiene `sub` y `sid`: no autoriza nada por sí mismo. Por tanto, aunque el JWT siga dentro de sus 15 minutos, **deja de funcionar en el mismo instante** en que ocurra cualquiera de estos eventos (cada uno probado en el límite temporal exacto o en el momento del evento):

| Evento | Efecto sobre el access token |
|---|---|
| Fin de la ventana de inactividad (`expires_at`) | rechazado desde ese instante (1 s antes aún sirve) |
| Tope absoluto (`absolute_expires_at`) | rechazado desde ese instante, aunque la ventana de inactividad siga abierta |
| Logout | rechazado de inmediato |
| Rotación por refresh | el token de la sesión rotada deja de servir; sirve el nuevo |
| Cambio de contraseña (otras sesiones) / reset del ADMIN (todas) | rechazado de inmediato |
| Detección de reutilización | rechazado de inmediato |
| Usuario desactivado o eliminado | rechazado de inmediato |
| Cambio de roles | efecto inmediato (los roles se leen de BD) |

Un token emitido segundos antes del fin de la sesión **no** puede autorizar nada después de ese fin (probado). No se acortó el `exp` del JWT a la vigencia restante porque no aporta seguridad (el control es la consulta de sesión) y no se introdujo ningún cambio en el emisor. Consecuencia para el cliente: `access_expires_at` puede ser posterior a `session_expires_at`; **manda `session_expires_at`**. Limitación residual: una petición que ya pasó la autenticación puede terminar de ejecutarse.

### 14.3 Concurrencia de refresh, logout y cambio de contraseña
Verificado sobre PostgreSQL real (`phase9_closure_integration_test.go`, `phase9_auth_integration_test.go`):

| Escenario | Resultado |
|---|---|
| 12 refresh simultáneos | 1 éxito, 11 × 401, un solo sucesor |
| Refresh y logout simultáneos sobre la misma sesión (3 × 40 carreras con retardo escalonado; ambos órdenes ocurren, p. ej. refresh primero 27/40) | siempre 204 en logout y **0 sesiones vivas**; el token entregado por un refresh tardío no refresca ni autoriza |
| Logout justo después de una rotación, con la cookie vieja (≤ 10 s) o con la nueva | 0 sesiones vivas |
| Logout repetido; refresh tras el logout | 204 siempre, una sola fila de auditoría; refresh = 401 y no modifica la cookie |
| Logout de un dispositivo durante un refresh del mismo | el otro dispositivo sigue abierto |
| Cambio de contraseña y refresh de otra sesión simultáneos (40 carreras) | la sesión que cambió la contraseña sigue viva; ninguna otra sobrevive, ni rotada |

**Hallazgo y corrección:** la primera versión del logout salía sin hacer nada cuando su `UPDATE` perdía la carrera contra un refresh, dejando vivo al sucesor (reproducido en la primera ejecución con retardo escalonado, iteración 5 de 40). Ahora, si pierde frente a una rotación, cierra el sucesor; solo dentro de los 10 s de gracia existentes (no hay ninguna ventana nueva). Además la rotación bloquea la fila del usuario en modo compartido (`FOR SHARE`), con el mismo orden de bloqueos que el cambio/reset de contraseña (usuario → sesiones) y revalida allí que la cuenta siga activa; esto evita que un cambio de contraseña simultáneo no vea al sucesor recién creado. **Nota de honestidad:** ese bloqueo se añadió por análisis del aislamiento READ COMMITTED; las pruebas confirman que el invariante se cumple, pero quitando el bloqueo no logré reproducir el fallo (40 × 3 carreras en un solo proceso), de modo que es una defensa no demostrada empíricamente.

Respuesta de refresh retrasada tras un logout: si el navegador envía el logout con la cookie vieja mientras el refresh está en vuelo, el logout cierra el sucesor, de modo que el access token y la cookie que llegue después son inservibles (401 en cualquier uso). Angular debe además descartarlos (ver la guía §10).

### 14.4 Respuestas y registros
- **Sin caché:** toda respuesta de la API (login, refresh, logout, `me`, errores 401/403 y preflight) lleva `Cache-Control: no-store` y `X-Content-Type-Options: nosniff` (middleware global; probado en 10 variantes). No se modificó el mecanismo.
- **Registros:** el log de acceso guarda solo método, ruta, estado y duración; nunca contraseñas, access/refresh tokens, `Cookie`, `Set-Cookie` ni `Authorization`, ni la query (probado con valores centinela). Los errores de aplicación no incluyen tokens.
- **Cookies duplicadas o ambiguas:** si una petición trae **más de una** cookie con el nombre de refresh (otra aplicación del mismo host o un subdominio hermano puede plantarla), `refresh` la trata como «sin cookie utilizable» (401, sin elegir una) y `logout` procesa **todos** los valores (cada uno es un secreto que debe corresponder a una sesión viva para revocar algo, así que no puede cerrar sesiones ajenas) y borra la cookie propia. Una cookie con el nombre del otro modo (`edutrak_refresh` frente a `__Secure-…`) se ignora.

### 14.5 Compatibilidad con la infraestructura existente (solo lectura; no se modificó nada)
Revisados `infra/` (Terraform, Ansible, scripts) y `.github/workflows/infra-aws.yml`. Ninguno define todavía `AUTH_ALLOWED_ORIGINS`, `AUTH_COOKIE_INSECURE_DEV` ni `SESSION_ABSOLUTE_TTL`; sí usan `APP_ENV`, `TRUSTED_PROXIES`, `CORS_ALLOWED_ORIGINS`, `ALLOWED_NETWORKS`, `JWT_SECRET`, `STORAGE_DIR`. **A coordinar con quienes mantienen la infraestructura antes de desplegar esta versión:**

| # | Incompatibilidad o decisión | Detalle |
|---|---|---|
| 1 | **La API no arrancará** | `p3_app_entorno_comun` fija `APP_ENV: production` y ahora producción exige `AUTH_ALLOWED_ORIGINS` (https). Falta una variable (p. ej. `AUTH_ALLOWED_ORIGINS: "https://<dominio público>"`) en `servidor_web/defaults/main.yml` y su entrada en `edutrak.env.j2`. |
| 2 | **No hay HTTPS** | `infra/README.md` indica que la entrada es HTTP en el puerto 80 (HTTPS requiere dominio). Con origen `http://` la API de producción rechaza la configuración, y un navegador no guarda cookies `Secure`/`__Secure-` recibidas por HTTP: el login web no podría mantener sesión. Hace falta TLS (certificado y dominio) en el balanceador antes de la integración real de Angular. No existe ni se debe usar una excepción de producción. |
| 3 | **No hay mismo origen** | Ambos NGINX (`balanceador.conf.j2`, `sitio.conf.j2`) envían **todo** `/` a la API; no sirven Angular ni separan `/api/`. Decidir dónde se aloja Angular y enrutar `/api/` a Go bajo un único esquema/host/puerto. |
| 4 | Cabecera `Origin` | NGINX la reenvía sin tocarla (comportamiento por defecto); compatible. No debe reescribirse. |
| 5 | `TRUSTED_PROXIES` | `127.0.0.1/32,<IP del balanceador>/32`; el balanceador **reemplaza** `X-Forwarded-For` por la IP real y el NGINX de cada nodo la **añade**. Go recorre la cadena de derecha a izquierda saltando proxies confiables: obtiene la IP del cliente. **Compatible.** `X-Forwarded-Proto` no se usa en Go. |
| 6 | Dos nodos | Comparten BD y `JWT_SECRET`: sesiones, rotación, bloqueos de fila y revocaciones funcionan entre nodos (son de PostgreSQL). **El límite de intentos de login es en memoria por nodo**: con reparto entre dos nodos el límite efectivo se duplica (hasta 10 fallos por cuenta e IP). |
| 7 | **Orden de despliegue de la migración 0013** | La columna `absolute_expires_at` es `NOT NULL`: un nodo con el binario anterior fallaría al crear sesiones tras migrar, y un binario nuevo falla antes de migrar. Migrar y actualizar **ambos** nodos en una misma ventana (el rol `servidor_web` ya ejecuta `migrate` y reinicia). |
| 8 | `client_max_body_size 12m` (`nginx_base`) | Suficiente para una evidencia de hasta 10 MB; el límite multipart de la API admite varios archivos (≈ 51 MiB), por lo que una petición con varios archivos mayor de 12 MB recibiría 413 de NGINX. Decidir el tope real de evidencias. |
| 9 | Cookie | Host-only: debe emitirse y usarse siempre bajo el mismo host público (no mezclar la IP del balanceador y el dominio). |
| 10 | Variables a documentar en el inventario | `AUTH_ALLOWED_ORIGINS` (obligatoria), `SESSION_ABSOLUTE_TTL` (opcional, ≤ 720h), `REFRESH_TOKEN_TTL` (opcional). `AUTH_COOKIE_INSECURE_DEV` **no** debe aparecer. |
`seed` (alta del ADMIN) usa el servicio, no la API, y no se ve afectado; `seed demo` inicia sesión por la API y ya envía el origen permitido.

### 14.6 Limitación de tasa (refresh y logout)
**Riesgo.** Los tokens son de 256 bits (no adivinables), el CSRF se evalúa antes de tocar la BD y una petición con token inventado cuesta una búsqueda por un índice único (sin Argon2). El riesgo real no es adivinar tokens sino **agotar recursos**: inundar `refresh`/`logout` con cookies válidas o inválidas, o rotar sin parar una sesión propia (cada rotación inserta una fila en `auth_sessions`; no existe aún depuración de filas caducadas).
**Suficiente hoy:** para un entorno local de integración (una instancia, usuarios conocidos) las protecciones actuales bastan: CSRF previo a la BD, un solo uso por token, límite de login por cuenta+IP e IP, tiempos de lectura del servidor y cuerpo máximo.
**Antes de producción (recomendado, sin Redis ni servicios nuevos):**
1. **En el balanceador** (`limit_req`/`limit_conn` de NGINX sobre `/api/auth/`): primera defensa, corta antes de llegar a Go y vale para todas las instancias porque es el único punto de entrada. Clave = IP real del cliente, con un techo **holgado** (cientos de peticiones/minuto) porque toda la red institucional puede salir por una IP (NAT); un exceso devuelve 429, nunca bloquea cuentas.
2. **En la aplicación, por sesión y no por IP:** limitador para `refresh` con clave `sha256(refresh token)` (un token legítimo se usa una vez cada ~14 min; más de unas pocas peticiones por minuto con el mismo token son reintentos o abuso) y una clave por cuenta para rotaciones sucesivas. Como la clave es la credencial, un usuario no bloquea a otro aunque compartan IP.
3. **Varias instancias:** el limitador en memoria multiplica el límite por el número de nodos (aceptable para los techos holgados de los puntos 1 y 2). Para contadores estrictos (fallos de login por cuenta) sustituir el puerto `ports.LoginLimiter` por una tabla `UNLOGGED` en PostgreSQL (`clave, ventana, contador`) con `INSERT … ON CONFLICT DO UPDATE`; así se comparte entre nodos sin Redis.
4. Nunca bloquear una cuenta por intentos desde una IP compartida (el límite por cuenta va combinado con la IP, como hoy), y responder siempre 429 + `Retry-After`.
5. **Depuración:** programar la eliminación de sesiones caducadas/revocadas antiguas (p. ej. > 60 días) para acotar el crecimiento de la tabla.
Nada de esto está implementado: es la estrategia propuesta (decisión pendiente).
