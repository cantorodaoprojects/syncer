# Syncer — documento de trabajo

> Contexto del proyecto: se pega al empezar una conversación nueva con Claude. Se actualiza al terminar cada paso.
> Última actualización: pulido de la interfaz (versión 2).

## Objetivo

Sincronizador de carpetas en tiempo real, tipo Dropbox/Drive, que empezó siendo **local** (dos carpetas del mismo
equipo) y evoluciona hacia bidireccional con conflictos, papelera de archivos borrados y nube (WebDAV).
Para Windows y Linux. Sin herramientas externas más allá de librerías de Go.

## Cómo trabajamos

- Claude escribe el código y el usuario lo copia al repositorio, ejecuta y pega la salida. **Claude no puede compilar ni
  ejecutar Go en su entorno**, así que todo cambio se verifica con `go vet ./...` y `go test ./...` en la máquina del usuario.
- Pasos pequeños y verificables, con tests desde el principio. Un commit por paso.
- Git: `master` = versión 1 estable; `v2` = rama larga de la versión 2; `feat/*` y `fix/*` salen de `v2` y vuelven con
  pull request. Integración continua en GitHub Actions (Linux + Windows). **Receta detallada, paso a paso y con los clics de
  GitHub: `docs/git-flujo.md`** (Claude debe recordarla y dar los pasos concretos en cada entrega).
- Todo en español: comentarios, mensajes, documentación y conversación.
- Al abrir una conversación nueva: pegar este archivo y, si procede, `docs/v2-diseno.md`.

## Decisiones tomadas (versión 1)

- **Lenguaje:** Go (un ejecutable por sistema, sin runtimes). Windows y Linux.
- **Un solo proceso en segundo plano (`syncerd`)** con motor, icono de bandeja e interfaz web local. No es un servicio de
  Windows (no vería la configuración ni las unidades del usuario ni podría tener icono); arranca al iniciar sesión
  (registro `Run` en Windows, servicio de usuario de systemd en Linux).
- **Interfaz = página web local** (`127.0.0.1`, puerto libre, token por arranque, sin frameworks), abierta en una ventana
  de Edge en modo aplicación si existe. Rutas escritas a mano (sin botón «Examinar» todavía).
- **Vigilancia:** en Windows, `ReadDirectoryChangesW` propio con un único manejador en la raíz (el modo recursivo de
  `fsnotify` no avisa de archivos de subcarpetas, y un manejador por carpeta impide moverlas/borrarlas desde el
  Explorador). En el resto, `fsnotify` con un watch por carpeta. Cada aviso dispara una comparación completa.
- **Copias seguras:** fichero temporal en el mismo directorio y renombrado al final. Los temporales `.syncer-*.tmp` se
  ignoran siempre.
- **Borrado opcional por carpeta (`delete`)**, desactivado por defecto. Un origen ilegible nunca borra el destino.
- **Papelera de sincronización (v2):** lo que se borra o se sobrescribe en un destino se mueve antes a
  `.syncer/papelera/` o `.syncer/versiones/` de ese mismo almacén (30 días y 5 GB por carpeta por defecto) y se restaura
  desde la interfaz hacia la carpeta de origen. `.syncer/` es una carpeta reservada que ningún almacén lista.
- **Configuración:** JSON versionado en `%AppData%\syncer\config.json` (Linux: `~/.config/syncer/`), con validación
  completa y campos desconocidos rechazados. Log con rotación en `%LocalAppData%\syncer\syncer.log`.
- **Patrones de exclusión** globales y por carpeta (sintaxis glob con `/`; sin `**`).
- **Instancia única** (mutex en Windows, `flock` en Linux).
- **Estado en SQLite (v2):** `%LocalAppData%\syncer\state.db`, por equipo y fuera de las carpetas sincronizadas; asociado al
  `id` estable de cada par, no a su nombre. Si se daña se aparta y se crea otra: nunca impide sincronizar.

## Lecciones aprendidas

- Siempre commitear `go.mod` y `go.sum` al añadir una dependencia (el tag `v1.0.0` salió sin la de `fyne.io/systray`:
  arreglado en `v1.0.1`).
- PowerShell 5 lee UTF-8 como ANSI: usar `Get-Content -Encoding UTF8` y mantener los `.ps1` sin tildes.
- En JSON de Windows usar `/` en las rutas (o `\\`).
- `go vet` con `$env:GOOS="linux"` comprueba desde Windows que el código de Linux compila.
- Nunca commitear directamente en `v2`; los commits locales que GitHub no conoce complican los pull requests
  (`git config --global pull.ff only` evita merges accidentales).
- SQLite en modo WAL guarda lo reciente en `state.db-wal`: para simular una base dañada hay que borrar también `-wal` y `-shm`
  (y escribir basura de más de 100 bytes). Con un fichero vacío SQLite crea una base nueva sin quejarse, y es correcto.
- Un clic en el icono de la bandeja no debe abrir otra ventana si ya hay una: se busca la ventana de Chromium titulada «Syncer»
  y se trae al frente (solo Windows por ahora).
- Un archivo abierto por otro programa (una grabación de vídeo, un reproductor) hace fallar la copia o el borrado en Windows:
  por eso hay reintentos automáticos con espera creciente.

## Estructura del código

| Paquete | Qué hace |
|---|---|
| `cmd/syncer` | línea de comandos (un par, configuración, `-install/-uninstall/-status`) |
| `cmd/syncerd` | aplicación en segundo plano (motor + bandeja + interfaz web) |
| `cmd/davprobe` | herramienta de desarrollo: sonda de capacidades de un servidor WebDAV |
| `internal/scan` | inventario de un directorio local (`Entry`: tamaño, fecha, permisos, versión) |
| `internal/store` | interfaz `Store` (un lado de la sincronización: listar, abrir, escribir, mover, borrar...) + `Local`; `storetest` = batería que debe superar todo almacén |
| `internal/state` | base de datos SQLite local: base de la sincronización por archivo y resultado de la última pasada de cada par |
| `internal/trash` | papelera y versiones sobre cualquier `Store`: mover, listar, restaurar, limpiar por edad y tamaño |
| `internal/mirror` | planificador `Plan` (puro) y `Apply` (sobre `Store`) del modo espejo |
| `internal/filecopy` | escritura atómica |
| `internal/watch` | vigilancia de cambios (nativa en Windows, `fsnotify` en el resto) |
| `internal/ignore` | patrones de exclusión |
| `internal/config` | configuración y validación |
| `internal/planner` | decide qué hacer con cada ruta (modos espejo/copiar/bidireccional, conflictos): función pura, aún no conectada al motor |
| `internal/engine` | un par origen → destino: comparar, copiar, vigilar; `RunAll` |
| `internal/manager` | controla el motor: pausa, reanudar, cambios de configuración en caliente, estado |
| `internal/api` | interfaz web local (API JSON + página incrustada) |
| `internal/tray` | icono de la bandeja |
| `internal/openurl`, `autostart`, `instance`, `logfile`, `daemon` | utilidades de sistema |

## Estado

- **Versión 1: completa** (pasos 1–6: escaneo y copia segura, vigilancia en tiempo real, configuración con varios pares,
  proceso en segundo plano, bandeja e interfaz). Etiquetas `v1.0.0` y `v1.0.1`.
- **Versión 2 (rama `v2`): en curso.** Diseño en `docs/v2-diseno.md`.

### Hoja de ruta de la versión 2

- [x] Sonda de WebDAV contra Scramble (`cmd/davprobe`) y conclusiones en el diseño.
- [x] **Almacenamiento abstracto** (`feat/almacen-abstracto`): interfaz `Store`, `Local`, batería `storetest`,
      contexto de cancelación en todo el motor, escritura atómica desde un `io.Reader`.
- [x] **Papelera y versiones** (`feat/papelera`): `.syncer/`, política de retención, restaurar y vaciar desde la
      interfaz; `Store` gana `Stat`, `Move` y `ListDir`.
- [x] **Reintentos automáticos** (`fix/reintentos`): tras un fallo, vuelve a intentarlo a los 30 s, 1, 2 y 5 min; el log
      dice qué se movió a la papelera; el log de Windows lleva marca UTF-8 para que PowerShell muestre las tildes.
- [x] **Estado persistente en SQLite** (`feat/estado-sqlite`, `modernc.org/sqlite`, sin CGO): migraciones, recuperación si
      se daña, ID estable por par (`pairs[].id`, automático), la interfaz recuerda la última comprobación al reiniciar.
      La API de `base` queda lista para el motor v2.
- [x] **Planificador** (`feat/planificador`): función pura a tres bandas con modos espejo/copiar/bidireccional y
      políticas de conflicto (conservar ambas, preguntar, la más reciente, A, B). En espejo/copiar equivale al motor v1.
- [x] **Bidireccional, fase 1: el motor** (`feat/bidireccional-motor`): el motor usa el planificador en los pares `twoway`,
      lee y graba la `base`, compara contenido por SHA-256 cuando las fechas no sirven, vigila las dos carpetas y no
      recrea una carpeta que desaparece. Modo y política de conflictos por par (`mode`, `conflict` en `config.json`).
- [x] **Conflictos** (`feat/conflictos`): los conflictos pendientes se guardan en SQLite (migración 2), la interfaz los lista y
      permite quedarse con el origen, con el destino o con las dos; los archivos vacíos ya no pasan por la papelera.
- [x] **Pulido de la interfaz** (`fix/interfaz-pulido`): ajustes generales arriba y en dos columnas; selector de modo con iconos
      (📋 Copiar, 🪞 Espejo, ⇄ Bidireccional) y leyenda en un «?»; pausa/reanudar por carpeta; papelera con 3 elementos visibles,
      «Mostrar todos» con desplazamiento y filtro por nombre; en bidireccional, papelera de las dos carpetas (se restaura en la misma).
- Ideas para la versión 3: **perfiles** de configuración (ver README).
- [ ] Almacén WebDAV con sondeo periódico y transferencias en paralelo.
- [ ] Interfaz: conflictos pendientes, restaurar de la papelera, botón «Examinar».
- Más adelante (quizá): SFTP/otros almacenes, red local entre equipos.

## Compilar y probar

```
go vet ./...
go test ./...
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS      # comprobar Linux desde Windows

go build -o bin\syncer.exe .\cmd\syncer
go build -ldflags "-H=windowsgui" -o bin\syncerd.exe .\cmd\syncerd
```
