# Flujo de trabajo con Git y GitHub

Receta paso a paso para cada pieza del proyecto. Si algo no encaja con lo que ves en pantalla, **para y pregunta**
antes de seguir (con Git es fácil arreglar un error si no se encadenan varios).

## Las ramas

| Rama | Para qué |
|---|---|
| `master` | La versión 1, estable. Solo recibe arreglos urgentes. |
| `v2` | La versión 2 en desarrollo. Siempre debe compilar y pasar los tests. |
| `feat/…`, `fix/…` | Una rama corta por cada pieza o arreglo. Salen de `v2` y vuelven a `v2` con un pull request. |

## Reglas de oro

1. **Nunca se hacen commits directamente en `v2` ni en `master`.** Todo se hace en una rama `feat/…` o `fix/…`.
2. **Antes de crear una rama nueva**, ponte al día: `git switch v2`, `git pull`, y comprueba que `git status` dice
   *«Your branch is up to date with 'origin/v2'»* y *«working tree clean»*.
3. **Una rama = una pieza.** Si surge otra idea, es otra rama.
4. **Todo se mezcla desde GitHub con un pull request**, nunca con `git merge` en tu ordenador.
5. **Después de mezclar:** vuelve a `v2`, `git pull`, y borra la rama.
6. Si en `v2` ves *«Your branch is ahead of 'origin/v2' by N commits»*, alguien (tú) hizo commits directamente en `v2`:
   no sigas, ve a «Problemas frecuentes».

Configura esto una sola vez (hace que `git pull` falle en vez de crear «merge commits» confusos cuando algo no cuadra):

```
git config --global pull.ff only
```

## Receta de una pieza, de principio a fin

### 1. Empezar

```
git switch v2
git pull
git status
git switch -c feat/nombre-de-la-pieza
git push -u origin feat/nombre-de-la-pieza
```

`git status` debe decir *up to date* y *working tree clean*. Si no, para.

### 2. Trabajar

Descomprime el zip encima del proyecto y comprueba:

```
go mod tidy
go vet ./...
go test ./...
```

Prueba también a mano lo que toque. Si algo falla, pásame la salida; no hace falta commitear nada todavía.

### 3. Guardar y subir

```
git status
git add .
git commit -m "feat: descripción corta de lo que hace"
git push
```

Mira el `git status` antes del `add`: si ves archivos que no esperabas (por ejemplo `bin/` o el log), avísame.
Si se añadió una dependencia, `go.mod` y `go.sum` **deben** aparecer entre los modificados.

### 4. Pull request en GitHub (con el ratón)

1. Abre el repositorio en GitHub → pestaña **Pull requests** → botón verde **New pull request**.
2. Arriba hay dos desplegables: **base** y **compare**.
   - **base:** `v2`  ← aquí es donde se va a mezclar (por defecto suele poner `master`: **cámbialo**).
   - **compare:** tu rama `feat/…`.
3. Comprueba que la lista de archivos de abajo es lo que esperas. Pulsa **Create pull request** (título: el mismo del commit).
4. Espera unos minutos a que aparezcan los **checks** (la integración continua). Deben quedar en verde ✓ en Linux y en
   Windows. Si hay una ✗, pulsa **Details**, copia el error y pásamelo.
5. Pulsa el botón verde **Squash and merge** y luego **Confirm squash and merge**. (La flecha ▾ del botón permite elegir
   otras opciones; para casi todo usa *Squash and merge*.)
6. Pulsa **Delete branch** (aparece justo después de mezclar).

### 5. Volver a dejarlo todo limpio

```
git switch v2
git pull
git status
git branch -D feat/nombre-de-la-pieza
git fetch --prune
```

- `git pull` debe traer los cambios mezclados y `git status` debe volver a decir *up to date*.
- Con *Squash and merge* hay que borrar la rama local con `-D` (mayúscula): Git no reconoce que esté mezclada porque
  GitHub la convirtió en un commit nuevo. Hazlo solo después de ver en GitHub que el pull request está **Merged**.

Ya puedes empezar la siguiente pieza desde el paso 1.

## Arreglos urgentes de la versión 1 (`master`)

```
git switch master
git pull
git switch -c fix/lo-que-sea
# …arreglo, vet, test…
git add .
git commit -m "fix: lo que sea"
git push -u origin fix/lo-que-sea
```

Pull request con **base: `master`**, *Squash and merge*, y después, si es una versión nueva, la etiqueta:

```
git switch master
git pull
git tag -a v1.0.2 -m "Arreglo: lo que sea"
git push origin v1.0.2
```

Para llevar ese arreglo a la v2, se hace otro pull request con **base: `v2`** y **compare: `master`**
(*Create a merge commit*, porque aquí no se debe aplastar).

## Cuando termine la versión 2

Pull request de `v2` a `master` (base: `master`, compare: `v2`), con **Create a merge commit**, y la etiqueta `v2.0.0`.

## Problemas frecuentes

**«Your branch is ahead of 'origin/v2' by N commits» estando en `v2`.** Se hicieron commits directamente en `v2`. Para
no perderlos, guárdalos en una rama y deja `v2` como está en GitHub:

```
git switch -c feat/rescate
git push -u origin feat/rescate
git switch v2
git reset --hard origin/v2
```

El último comando descarta lo que hubiera en `v2` local que no esté en GitHub: **solo** hazlo después de ver que
`feat/rescate` se subió bien. Luego abre un pull request de `feat/rescate` a `v2`.

**`git pull` dice «Not possible to fast-forward».** Tu rama local y la de GitHub han divergido. No fuerces nada: copia
la salida de `git status` y `git log --oneline --graph --all -15` y pregúntame.

**Aparece `CONFLICT` al mezclar.** Dos cambios tocan las mismas líneas. No borres los marcadores (`<<<<<<<`) a ciegas:
pásame el archivo.

**Creé la rama desde la rama equivocada.** `git branch --show-current` dice dónde estás. Si no es `v2`, no hagas commits:
`git switch v2`, `git pull` y vuelve a crear la rama.

**Subí algo que no debía (una contraseña, un log).** Avísame antes de hacer nada más: borrarlo del último commit no
basta, porque queda en el historial.

## Ver qué está pasando

```
git status                              # en qué rama estoy y qué ha cambiado
git branch --show-current               # solo el nombre de la rama
git log --oneline --decorate -8         # los últimos commits
git log --oneline --graph --all -15     # el dibujo de las ramas
```
