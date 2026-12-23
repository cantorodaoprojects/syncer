# Syncer v2 — diseño

Documento vivo. Estado: borrador acordado en conversación; se ajusta al terminar cada pieza.

## 1. Objetivos

1. **No perder datos**: papelera de sincronización y versiones anteriores antes de borrar o sobrescribir.
2. **Bidireccional** con detección de conflictos fiable.
3. **Nube** mediante WebDAV (primero Scramble) con el mismo motor que lo local.
4. Mantener lo bueno de la v1: tiempo real, copias atómicas, interfaz sencilla, un solo proceso.

No objetivos por ahora: sincronización directa entre equipos de la red (peer-to-peer), cifrado propio en el cliente,
sincronización selectiva por archivo, cambios de permisos/atributos.

## 2. Principios

- La lógica que decide **qué hacer** es una función pura (estado anterior + lado A + lado B → acciones) y se prueba con
  tablas de casos, sin tocar el disco.
- Los almacenes se describen con **capacidades**, no con `if proveedor == ...`.
- Todo almacén nuevo debe superar la batería `storetest.Run`.
- El estado de «qué se sincronizó la última vez» vive en una base de datos fuera de las carpetas sincronizadas.
- Ante la duda, **conservar**: un conflicto nunca borra información.

## 3. Arquitectura

```
 interfaz web / bandeja
          │
       manager   ── pausa, reanudar, aplicar configuración, estado
          │
        engine   ── un Job por par: vigila, planifica, aplica
       ┌──┴─────────────┐
   planificador      estado (SQLite)
   (función pura)    base / conflictos / papelera
       │
   ┌───┴────┐
 Store A   Store B     (Local, WebDAV, ...)
```

Cada lado tiene su propio mecanismo de avisos: **eventos del sistema** en un almacén local; **sondeo periódico** en uno remoto.

## 4. Almacenamiento (`internal/store`) — hecho en `feat/almacen-abstracto`

Interfaz `Store`: `Name`, `Capabilities`, `EnsureRoot`, `List`, `Open`, `Put`, `Mkdir`, `Delete`; todas reciben `context.Context`.

- `Open` devuelve los metadatos del archivo realmente abierto (no los del último listado).
- `Put` es atómico, crea las carpetas que falten y devuelve los metadatos resultantes (con la `Version` en remotos).
- `Delete` es idempotente. Lo que no existe da un error que cumple `errors.Is(err, fs.ErrNotExist)`.
- Las rutas son relativas, con `/`, validadas con `fs.ValidPath` (más rechazo de `\` y `:` en Windows) para que un
  almacén nunca pueda salirse de su raíz.
- `Capabilities`: `PreservesModTime`, `AtomicPut`, `Versions`.
- Añadidos en `feat/papelera`: `Stat`, `Move` (sustituye un archivo existente; falla sobre una carpeta) y `ListDir`
  (lista una subcarpeta sin excluir nada). `List` oculta siempre la carpeta reservada `.syncer` de la raíz.

`storetest.Run` es la batería de contrato: lista vacía, carpetas anidadas, ida y vuelta de `Put`/`Open`, sobrescritura sin
restos, borrado, inexistentes, rutas no válidas, `ignore`, nombres con caracteres especiales y cancelación (también a
mitad de una copia). El almacén WebDAV deberá pasarla entera (con un servidor de pruebas, y opcionalmente contra Scramble).

## 5. Estado persistente (SQLite) — en `feat/estado-sqlite`

Paquete `internal/state`, con `modernc.org/sqlite` (SQLite en Go puro: compila en Windows sin compilador de C).

- **Ubicación:** `%LocalAppData%\syncer\state.db` (Linux: `~/.local/state/syncer/state.db`). Es propia de cada equipo y nunca
  está dentro de una carpeta sincronizada.
- **Conexión:** una sola (los `PRAGMA` valen por conexión y las escrituras quedan serializadas), modo WAL y
  `busy_timeout` de 5 s.
- **Migraciones:** `PRAGMA user_version` cuenta los pasos aplicados. Un paso ya publicado **nunca se edita**: los cambios son
  pasos nuevos al final. Cada paso va en su propia transacción. Una base más nueva que el programa no se abre ni se toca
  (`ErrTooNew`).
- **Recuperación:** al abrir se hace una comprobación de integridad (`PRAGMA quick_check`, se omite si el fichero pasa de
  256 MB). Si el fichero está dañado, se aparta como `state.db.corrupta-AAAAMMDD-HHMMSS` y se crea uno nuevo. Ojo con el modo
  WAL: lo más reciente vive en `state.db-wal`, así que estropear solo `state.db` a mano no se nota mientras exista ese fichero.
  Perder el estado solo obliga a volver a comparar las carpetas; nunca impide sincronizar. Si la base de datos no se puede
  abrir, el programa avisa en el log y sigue sin guardar estado.
- **Identidad de los pares:** el estado se asocia al **ID estable** de cada par (`pairs[].id` en `config.json`), no a su nombre.
  Syncer lo asigna solo (las configuraciones antiguas se actualizan al arrancar) y no cambia al renombrar el par. Quitar un par
  borra su estado.

Esquema (versión 1):

```sql
CREATE TABLE base (            -- cómo estaba cada archivo tras la última sincronización correcta
  pair TEXT NOT NULL, path TEXT NOT NULL, is_dir INTEGER NOT NULL,
  a_size INTEGER, a_mtime_ns INTEGER, a_version TEXT, a_hash TEXT,
  b_size INTEGER, b_mtime_ns INTEGER, b_version TEXT, b_hash TEXT,
  synced_at INTEGER NOT NULL,
  PRIMARY KEY (pair, path)) WITHOUT ROWID;

CREATE TABLE pair_run (        -- resultado de la última pasada de cada par
  pair TEXT PRIMARY KEY, last_sync INTEGER, last_actions INTEGER, last_error TEXT, updated_at INTEGER) WITHOUT ROWID;
```

`A` es el lado origen del par y `B` el destino. La tabla `conflict` llegará con su propia migración cuando se construyan
los conflictos; la papelera no necesita tabla (su índice son las carpetas, §8).

Qué se usa ya: `pair_run` (la interfaz recuerda la última comprobación tras reiniciar). La API de `base` (`PutBase`,
`DeleteBase`, `ListBase`, `ClearBase`) está completa y probada, y la usará el motor v2 (§6).

## 6. Planificador — en `feat/planificador`

Paquete `internal/planner`: **una función pura**, `Plan(a, b, base, opciones) → []Action`. Recibe cómo está cada lado ahora
(`a` = origen, `b` = destino) y cómo estaban en la última sincronización (la «base»), y devuelve acciones ordenadas. No toca el
disco ni la red: se prueba con tablas de casos y con generadores aleatorios. **Todavía no está conectado al motor**
(`feat/bidireccional` lo hará); el motor v1 sigue usando `mirror.Plan`.

**Modos**

| Modo | Qué hace |
|---|---|
| `Mirror` | A manda; B se hace igual que A, incluido borrar lo que sobre en B |
| `Copy` | como `Mirror`, pero sin borrar nunca nada en B |
| `TwoWay` | bidireccional: los cambios de cada lado pasan al otro |

En `Mirror` y `Copy` el resultado es el mismo que el de `mirror.Plan` del motor v1 (hay un test que lo comprueba con 500
árboles aleatorios), con una mejora: si hay base, un archivo que no ha cambiado respecto a ella no se vuelve a copiar aunque las
fechas de los dos lados no coincidan (imprescindible para almacenes remotos que no conservan fechas).

**¿Ha cambiado un lado?** Se compara con la base: si hay `Version` (ETag) en los dos, decide la versión; si no, el tamaño y la
fecha (con 2 s de tolerancia; si falta alguna fecha, solo el tamaño). Entre lados distintos, «mismo contenido» es: mismo tamaño
y fecha dentro de la tolerancia, o, si no, lo que diga la función opcional `SameContent` (el motor la implementará con huellas).

**Casos de un archivo en `TwoWay`** (A y B son su estado actual; «igual» = sin cambios respecto a la base):

| Base | A | B | Acción |
|---|---|---|---|
| no | existe | no | copiar A → B |
| no | no | existe | copiar B → A |
| no | existe | existe, mismo contenido | registrar en la base |
| no | existe | existe, distinto | **conflicto** |
| sí | igual | igual | nada |
| sí | cambió | igual | copiar A → B |
| sí | igual | cambió | copiar B → A |
| sí | cambió | cambió, mismo contenido | registrar en la base |
| sí | cambió | cambió, distinto | **conflicto** |
| sí | borrado | igual | borrar B (a la papelera) |
| sí | igual | borrado | borrar A (a la papelera) |
| sí | borrado | cambió | se conserva el cambiado: copiar B → A |
| sí | cambió | borrado | se conserva el cambiado: copiar A → B |
| sí | borrado | borrado | olvidar de la base |

**Carpetas.** Una carpeta se crea en el lado que no la tiene. Si un lado la borró, solo se borra en el otro si, tras el resto de
acciones, no queda nada vivo dentro; si algo se conserva (un archivo nuevo o modificado), la carpeta se recrea en el lado donde
faltaba. Si algo es un archivo en un lado y una carpeta en el otro, no se toca nada (ni de lo que haya dentro) y se avisa.

**Acciones** (`Kind`): `MakeDirA/B`, `CopyAToB/BToA`, `RenameA/B`, `DeleteA/B`, `Conflict` (sin cambios; hay que resolverlo a
mano), `RecordBase` (los lados ya son iguales: anotarlo) y `ForgetBase`. Salen en un orden ejecutable seguido: avisos de
conflicto, crear carpetas (las padres antes), renombrar, copiar, borrar (archivos antes que carpetas, las más profundas primero)
y, al final, las anotaciones de la base. Cada acción lleva un `Reason` legible para el log y la interfaz.

## 7. Modos y conflictos

Política de conflictos (por par), cuando los dos lados cambiaron el mismo archivo de forma distinta:

| Política | Resultado |
|---|---|
| `KeepBoth` (por defecto) | se conservan las dos: la versión **más antigua** se renombra como copia de conflicto y se sincroniza como un archivo más. Con la misma fecha, la copia es la de B |
| `Ask` | no se toca nada: se registra el conflicto y la interfaz ofrecerá mantener A, B o ambas |
| `Newer` | gana la más reciente; la otra se sobrescribe (y va a la papelera) |
| `PreferA` / `PreferB` | gana siempre ese lado; la otra va a la papelera |

El nombre de la copia es `nombre (conflicto AAAA-MM-DD etiqueta).ext`, donde la etiqueta identifica al lado cuya versión se
renombró (el nombre del equipo; por defecto «A» o «B»). Si ya existe, se añade un número: `… B 2).ext`.

Dos reglas valen con cualquier política, porque nunca se debe perder trabajo:

1. **Borrado frente a modificación**: si un lado borró y el otro modificó, se conserva lo modificado.
2. Todo lo que se sobrescribe o se borra pasa por la papelera (§8).

Garantías que comprueban los tests: ejecutar el plan sobre árboles aleatorios deja siempre los dos lados iguales, volver a
planificar no encuentra trabajo, y con `KeepBoth` ningún contenido escrito por un usuario desaparece.

## 8. Papelera y versiones — en `feat/papelera`

Antes de borrar o sobrescribir un archivo en un almacén, el motor lo **mueve** (un renombrado dentro del mismo almacén:
instantáneo en local) a una carpeta reservada de ese mismo almacén:

```
.syncer/papelera/AAAAMMDD-HHMMSS/<ruta original>    archivos borrados
.syncer/versiones/AAAAMMDD-HHMMSS/<ruta original>   versiones anteriores de archivos sobrescritos
```

La fecha (UTC) es cuándo se movió; si dos entradas de la misma ruta coinciden en el mismo segundo, la segunda lleva un
sufijo `-2`, `-3`… Sin base de datos: la propia disposición de carpetas es el índice (la tabla `trash` del §5 pasa a ser opcional).

- **Dónde:** en el lado donde ocurre la acción destructiva (en modo espejo, el destino).
- **`.syncer/` es una carpeta reservada**: `Store.List` la oculta siempre, así que ni se sincroniza ni se borra, y no
  puede provocar bucles. Para verla existe `Store.ListDir`.
- **Qué se guarda:** archivos (no carpetas vacías). Si no se puede guardar en la papelera, **no se borra ni se sobrescribe**
  (la acción falla y se informa). Si una sobrescritura falla a mitad, el archivo anterior vuelve a su sitio.
- **Política** (global, en `config.json`, sección `trash`): activada por defecto, **30 días** y **5 GB por carpeta**; `0` =
  sin límite. Primero se eliminan las entradas caducadas y, si aún se supera el tamaño, las más antiguas. Se limpia al
  primer sincronizado y después como mucho una vez por hora.
- **Restaurar** (interfaz web, sección «Papelera»): el elemento se copia a la carpeta de **origen** del par y la siguiente
  sincronización lo vuelve a copiar al destino. Si la ruta original ya existe, o si es una versión anterior, se restaura
  con otro nombre (`a (restaurado 20261214-103000).txt`, `a (versión 20261214-103000).txt`); nunca se pisa nada.
- **Vaciar** borra definitivamente (pide confirmación).
- La línea de comandos (`syncer -src … -dst …`) también usa la papelera con los valores por defecto.
- Se implementa **antes** que la bidireccionalidad: con sincronización en ambos sentidos un error borraría datos en los dos lados.
- Limitación conocida: en Windows, las rutas muy profundas pueden superar los 260 caracteres al añadirles
  `.syncer/papelera/<fecha>/`.
- En remoto servirá lo mismo sobre `MOVE` (confirmado en Scramble).

## 9. Vigilancia y bucles

- Local: los eventos actuales; en bidireccional se vigilan las dos carpetas.
- Remoto: sondeo cada N segundos (por defecto 60) comparando el listado con la base.
- **Reintentos:** si una pasada de sincronización falla (archivo en uso por otro programa, disco ausente), se reintenta
  sola con espera creciente (30 s, 1 min, 2 min, 5 min) hasta que funcione; un cambio nuevo adelanta el reintento.
- Evitar bucles: tras escribir un archivo, se registra en la base lo que se escribió; un cambio que coincide con ello
  no cuenta como cambio del usuario.

## 10. WebDAV y Scramble

El cliente de escritorio de Scramble expone un **servidor WebDAV local** (`127.0.0.1`, puerto configurable, autenticación
Basic o Digest, cabecera `Server: Scramble WebDAV`) que cifra y descifra al vuelo. Resultados de `davprobe` (13-12-2026,
Basic, `http://127.0.0.1:1900/`):

| Capacidad | Resultado |
|---|---|
| Clases WebDAV | `DAV: 1, 2` (anuncia bloqueos; sin probar) |
| ETag por archivo | sí, y cambia al modificar |
| ETag de carpetas | no: la raíz devuelve siempre `0`, y no cambia si cambia algo dentro |
| Subida condicional (`If-Match`) | **ignorada**: sobrescribe aunque el ETag sea erróneo |
| Conservar la fecha original (`X-OC-Mtime`, `PROPPATCH`) | no: la fecha es la de subida |
| `MOVE` | **funciona** (204; confirmado en la segunda sonda); con `Overwrite: F` sobre un destino existente responde 403 (no 412) y no sobrescribe; con `Overwrite: T` reemplaza |
| `Depth: infinity` | permitido: un solo `PROPFIND` lista todo el árbol |
| Nombres con tildes, espacios, `& # %` | correctos |
| Latencias (dos ejecuciones) | `PROPFIND` de un archivo 7–8 ms; listar una carpeta 281–483 ms; `PUT` de 4 bytes 0,9–2,3 s; `GET` ~425 ms; `MKCOL` 181–236 ms; `MOVE` 16 ms |
| Velocidad | subida 3,9–5,0 MiB/s; descarga 9,0–10,1 MiB/s |

Consecuencias para el diseño:

1. **Paralelismo**: con ~2 s por archivo pequeño, sincronizar miles de archivos en serie sería inviable. El almacén
   remoto usará varios trabajadores simultáneos (4–8 por defecto, configurable).
2. **Detección de cambios remotos** con un `PROPFIND` `Depth: infinity` por ciclo, comparando los ETag con la base. No hay
   ETag de carpeta, así que no existe una consulta barata de «¿hay algo nuevo?»; el intervalo de sondeo será configurable.
3. **Sin control de concurrencia en el servidor**: antes de sobrescribir un archivo remoto se vuelve a consultar su ETag
   (hay una ventana pequeña de carrera), el archivo anterior se mueve a `.syncer/papelera` remota si `MOVE` funciona, y se
   evaluará el bloqueo `LOCK`.
4. **Fechas**: el servidor no las conserva, así que la fecha local va a la base de datos. Entre equipos distintos la
   fecha no es fiable; en modo bidireccional con remoto se compara por ETag/hash, no por fecha.
5. **Subida atómica** con `PUT` a un nombre temporal y `MOVE` al final (`MOVE` confirmado).
6. **Credenciales** fuera de `config.json`: almacén seguro del sistema (DPAPI en Windows; en Linux, `libsecret` o un
   fichero con permisos 0600). Decisión pendiente.
7. Autenticación Basic primero (el servidor solo escucha en `127.0.0.1`); Digest más adelante si hace falta.

Pendiente en una tercera versión de la sonda: probar `LOCK`/`UNLOCK`, propiedades personalizadas con
`PROPPATCH` (para guardar la fecha), subidas en paralelo (¿escala?), tiempo de un listado grande (1000 archivos) y HTTPS.

## 11. Hoja de ruta por ramas

| Rama | Contenido | Estado |
|---|---|---|
| (v2) | Sonda de WebDAV | hecha |
| `feat/almacen-abstracto` | `Store` + `Local` + `storetest`, contexto en el motor, `WriteAtomic` | hecha |
| `feat/papelera` | `.syncer/`, retención, restaurar; añade `Stat`, `Move` y `ListDir` a `Store` | hecha |
| `fix/reintentos` | reintentos con espera creciente, log más claro, log UTF-8 con marca en Windows | hecha |
| `feat/estado-sqlite` | `internal/state`, migraciones, recuperación, `base` y `pair_run`, ID estable de los pares | hecha |
| `fix/ventana-unica` | un clic en el icono trae al frente la ventana abierta, `quick_check`, reintentos más espaciados | hecha |
| `feat/planificador` | `internal/planner`: función pura a tres bandas, modos, conflictos | hecha |
| `feat/planificador` (cerrada) | — | hecha |
| `feat/bidireccional-motor` | el motor usa el planificador en pares `twoway`: `base`, SHA-256, dos vigilantes, seguridad ante carpetas que desaparecen | hecha |
| `feat/conflictos` | conflictos pendientes en SQLite, resolverlos a mano desde la interfaz, archivos vacíos fuera de la papelera | **en curso** |
| `fix/interfaz-pulido` | plegables y búsqueda en la papelera, pausa por carpeta, selector de modo con iconos y leyenda, ajustes generales en dos columnas, papelera de las dos carpetas | pendiente |
| `feat/webdav` | almacén WebDAV, sondeo, transferencias en paralelo, credenciales | pendiente |
| `feat/conflictos-ui` | conflictos pendientes y restaurar en la interfaz, «Examinar» | pendiente |

## 12. Riesgos y preguntas abiertas

- ¿El rendimiento del puente local de Scramble escala con transferencias en paralelo? (sonda v2)
- Tamaño máximo de árbol razonable con un `PROPFIND` recursivo cada minuto.
- Renombrados: de momento un renombrado se ve como borrado + creación; detectarlo por hash evitaría retransmitir archivos grandes.
- Archivos abiertos o bloqueados (Office) durante la copia.
- Relojes distintos entre equipos en modo bidireccional con carpetas locales en red.

## 13. El motor bidireccional (fase 1)

- **Configuración por par:** `mode` (`copy`, `mirror`, `twoway`; vacío = el de siempre según `delete`) y `conflict` (`keep_both`,
  `newer`, `prefer_a`, `prefer_b`, `ask`). Los modos copiar y espejo siguen usando el motor v1; solo `twoway` pasa por el planificador.
- **Una pasada** (`engine/twoway.go`): lee la `base` de SQLite, lista los dos lados, planifica, ejecuta las acciones con las mismas
  piezas de siempre (`mirror.Apply`: papelera y versiones anteriores incluidas) y, al terminar, vuelve a listar y anota en la
  `base` lo que ha quedado igual en los dos lados (salvo lo que falló o está en conflicto). Si se interrumpe, no toca la `base`:
  la siguiente pasada llega al mismo resultado.
- **Seguridad:** si una carpeta desaparece (disco desconectado) y ya hay `base`, la pasada falla sin recrearla ni borrar nada
  (parecería que «se ha borrado todo»). Solo la primera sincronización crea el destino. Sin base de datos de estado, el modo
  bidireccional se niega a funcionar.
- **Vigilancia:** se vigilan las dos carpetas y las pasadas se serializan. No hay bucles porque una pasada sin cambios no escribe
  nada: lo que escribe el motor provoca, como mucho, una pasada más que no encuentra trabajo.
- **Conflictos:** los que no se resuelven solos (política `ask`, o un archivo que es carpeta en el otro lado) se guardan en la tabla
  `conflict` de SQLite, se avisa en el log solo la primera vez y la interfaz los lista. Se pueden resolver a mano
  (`Job.ResolveConflict`): quedarse con el origen, con el destino o conservar las dos versiones (el planificador con
  `Only: ruta`). Lo que se sobrescribe va a la papelera. Los conflictos archivo/carpeta no se resuelven desde la interfaz: al
  arreglarlos a mano, el aviso desaparece en la siguiente pasada. Una pasada y una resolución a mano del mismo par no se pisan
  (candado por par en el `Manager`).
- **Archivos vacíos:** un archivo de 0 bytes que se borra o se sobrescribe no pasa por la papelera (no hay nada que conservar). Evita
  que cada «Nuevo documento…» que Windows crea con el clic derecho y se renombra enseguida deje basura en la papelera.
- **Al pasar un par de espejo a bidireccional**, la `base` está vacía: lo que sea distinto en los dos lados se trata como conflicto.
