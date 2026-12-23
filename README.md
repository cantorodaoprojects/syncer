# Syncer

Sincronizador de carpetas en tiempo real, al estilo de Dropbox o Google Drive, pero **local**:
mantiene una carpeta de destino como reflejo de una carpeta de origen dentro del mismo equipo.

> **Estado: en desarrollo.** La versión 1 (rama `master`, etiquetas `v1.x`) sincroniza carpetas del
> mismo equipo en un solo sentido (origen → destino). Está probada en Windows; en Linux se comprueba
> con integración continua (GitHub Actions), pero no se ha probado a mano.
> La versión 2 (rama `v2`) trabaja en: papelera para los archivos borrados, sincronización bidireccional,
> gestión de conflictos y nube mediante WebDAV. Su diseño está en [docs/v2-diseno.md](docs/v2-diseno.md).

## Qué hace

- Copia y mantiene al día un destino a partir de un origen, **en tiempo real** (detecta cambios al instante y los agrupa para no sincronizar mil veces seguidas).
- Varias parejas origen → destino a la vez, cada una con sus opciones.
- Copias seguras: se escribe en un fichero temporal y se renombra al final, así que nunca queda un archivo a medias.
- Borrado opcional: por defecto el destino **conserva** lo que borres en el origen; se puede activar por carpeta.
- **Tres modos por carpeta:** *copiar* (el destino recibe los cambios; no se borra nada), *espejo* (el destino queda igual
  que el origen) y *bidireccional* (los cambios de cualquiera de las dos carpetas pasan a la otra; si se cambia el mismo
  archivo en las dos se conservan las dos versiones). El bidireccional es **experimental** y por ahora solo entre dos carpetas locales.
- **Conflictos:** cuando no se pueden resolver solos (política «no tocar nada y avisar», o un archivo que es una carpeta en el otro
  lado), quedan en una lista de la interfaz desde la que se elige qué versión se queda (la otra va a la papelera) o se conservan las dos.
- **Papelera:** lo que se borra o se sobrescribe en el destino no se pierde. Se guarda en `.syncer/papelera` (archivos
  borrados) o `.syncer/versiones` (versiones anteriores), 30 días y 5 GB por carpeta por defecto, y se restaura desde la interfaz.
- Patrones de exclusión (`*.tmp`, `node_modules/`…), globales y por carpeta. Por defecto ignora ficheros de bloqueo de Office, `Thumbs.db`, etc.
- Funciona en segundo plano con **icono en la bandeja del sistema** (estado, pausar/reanudar, abrir, salir) y una **interfaz local** para gestionar las carpetas.
- Arranque automático al iniciar sesión, log con rotación y una sola instancia a la vez.

## Requisitos

- [Go](https://go.dev/dl/) 1.22 o superior (desarrollado con 1.27).
- Windows 10/11 o Linux. En Linux, el icono de bandeja necesita un entorno de escritorio con soporte de «StatusNotifier» (en GNOME, la extensión AppIndicator).

## Compilar

Genera dos ejecutables en `bin/`:

- `syncer`: la línea de comandos.
- `syncerd`: la aplicación en segundo plano (icono de bandeja, sin ventana de consola).

**Windows** (PowerShell):

```powershell
mkdir bin
go build -o bin\syncer.exe .\cmd\syncer
go build -ldflags "-H=windowsgui" -o bin\syncerd.exe .\cmd\syncerd
```

(También existe `scripts\build.ps1`; si PowerShell lo bloquea, ejecútalo con
`powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1`.)

**Linux**:

```sh
./scripts/build.sh
```

## Uso

### Con la aplicación en segundo plano (lo normal)

1. Arranca `syncerd` (en Windows: `Start-Process .\bin\syncerd.exe`). Aparece el icono en la bandeja.
   La primera vez, se abre sola la interfaz para añadir carpetas.
2. Clic en el icono (o menú → *Abrir Syncer…*) para ver y editar las carpetas, sus opciones y los patrones de exclusión.
3. Menú del icono → *Pausar sincronización* / *Reanudar* / *Salir*.
4. Para que arranque al iniciar sesión:

```
bin\syncer.exe -install      # instalar el arranque automático
bin\syncer.exe -status       # ver si está instalado y en ejecución
bin\syncer.exe -uninstall    # quitarlo
```

En Windows se registra en el inicio del usuario (sin permisos de administrador); en Linux, como servicio de usuario de systemd.

### Desde la línea de comandos

```
syncer -src ORIGEN -dst DESTINO              sincroniza una vez
syncer -src ORIGEN -dst DESTINO -watch       sincroniza y se queda vigilando
syncer -src ORIGEN -dst DESTINO -dry-run     solo muestra lo que haría
syncer -src ORIGEN -dst DESTINO -delete      también borra en el destino lo que ya no esté en el origen
syncer                                       sincroniza los pares de la configuración y vigila
syncer -dry-run                              simula los pares de la configuración
syncer -init                                 crea una configuración inicial
```

## Dónde guarda las cosas

| Qué | Windows | Linux |
|---|---|---|
| Configuración | `%AppData%\syncer\config.json` | `~/.config/syncer/config.json` |
| Log | `%LocalAppData%\syncer\syncer.log` | `~/.cache/syncer/syncer.log` |
| Estado (SQLite) | `%LocalAppData%\syncer\state.db` | `~/.local/state/syncer/state.db` |

La configuración se edita desde la interfaz, pero es un JSON sencillo:

```json
{
  "version": 1,
  "debounce_ms": 500,
  "ignore": ["~$*", "*.tmp", "Thumbs.db", "desktop.ini", ".DS_Store"],
  "trash": { "enabled": true, "retention_days": 30, "max_size_mb": 5120 },
  "pairs": [
    {
      "id": "3f9a1c2b7d10",
      "name": "fotos",
      "source": "D:/Fotos",
      "destination": "E:/Copia/Fotos",
      "delete": false,
      "paused": false,
      "ignore": ["*.raw"]
    }
  ]
}
```

El campo `id` de cada carpeta lo asigna Syncer solo (si falta, lo añade al arrancar) y no cambia al renombrarla: no lo toques.
Si lo editas a mano en Windows, usa `/` en las rutas (con `\` hay que escribirlas dobles).
Los patrones se escriben con `/` como separador: sin barra (`*.tmp`) valen para cualquier carpeta;
con barra al final (`node_modules/`) solo para carpetas; con barra en medio o al principio (`docs/*.bak`, `/build`) son rutas desde el origen.

## Hoja de ruta

- **Ahora:** pulido de la interfaz (papelera plegable con búsqueda, pausa por carpeta, selector de modo con iconos, ajustes en dos columnas).
- **Versión 2 (en desarrollo):** papelera, estado persistente, bidireccional entre carpetas locales, gestión de conflictos en la
  interfaz y, más adelante, la nube mediante WebDAV.
- **Versión 3 (ideas):**
  - **Perfiles:** poder tener varios perfiles de configuración (por ejemplo, trabajo y personal), cada uno con sus propias
    carpetas y opciones. El diseño concreto se definirá al empezar esa versión.

## Limitaciones conocidas

- En modo bidireccional, la sección «Papelera» de la interfaz solo muestra la papelera de la carpeta de destino; la de la carpeta
  de origen está en su `.syncer` (se atenderá en la siguiente fase).
- `.syncer` es una carpeta reservada de cada destino: no se sincroniza ni se puede usar para tus archivos.

- Solo un sentido (origen → destino): los cambios hechos en el destino no vuelven al origen.
- Mientras `syncerd` vigila una carpeta, esa carpeta raíz no se puede borrar ni renombrar (las de dentro, sí).
- Tras un cambio en el origen se vuelve a comparar todo el árbol; en carpetas enormes será lento. Se optimizará más adelante.
- Los enlaces simbólicos no se sincronizan.

## Estructura del proyecto

```
cmd/syncer        línea de comandos
cmd/syncerd       aplicación en segundo plano
cmd/davprobe      herramienta de desarrollo: comprueba qué soporta un servidor WebDAV
internal/
  scan            inventario de un directorio
  store           interfaz de almacenamiento (hoy: carpeta local) y su batería de pruebas
  trash           papelera y versiones anteriores
  state           base de datos SQLite con el estado entre ejecuciones
  mirror          qué copiar/borrar para que el destino refleje el origen (motor v1)
  planner         planificador a tres bandas para la versión 2 (espejo, copiar, bidireccional)
  filecopy        escritura atómica (fichero temporal + renombrado)
  watch           vigilancia de cambios (API nativa en Windows, fsnotify en el resto)
  ignore          patrones de exclusión
  config          fichero de configuración y su validación
  engine          un par origen → destino (comparar, copiar, vigilar)
  manager         controla el motor: pausa, reanudación, cambios de configuración, estado
  api             interfaz web local (solo 127.0.0.1, con token)
  tray            icono de la bandeja
  openurl         abre la interfaz en una ventana
  autostart       arranque automático al iniciar sesión
  instance        una sola instancia a la vez
  logfile         log con rotación
  daemon          carga de la configuración para la línea de comandos
```

## Desarrollo

```
go vet ./...
go test ./...
```

Para comprobar que el código de Linux compila desde Windows:

```powershell
$env:GOOS="linux"; go vet ./...; Remove-Item Env:GOOS
```

Cada subida a `master` o `v2` y cada pull request ejecutan `go build`, `go vet` y `go test` en Linux y Windows
(`.github/workflows/ci.yml`).

Las decisiones de diseño y la hoja de ruta están en [PROJECT.md](PROJECT.md), y el diseño de la versión 2 en
[docs/v2-diseno.md](docs/v2-diseno.md).

## Ramas y versiones

- `master`: la versión 1, estable. Solo recibe arreglos.
- `v2`: la versión 2 en desarrollo.
- `feat/*`: ramas cortas para cada pieza de la v2; salen de `v2` y vuelven a ella mediante pull request.

## Licencia

Pendiente de decidir.
