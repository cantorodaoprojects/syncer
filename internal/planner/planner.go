// Package planner decide, para cada ruta de un par de carpetas, qué hay que hacer
// para que sus dos lados queden sincronizados.
//
// Es una función pura: recibe cómo está cada lado AHORA y cómo estaba la última vez
// que se sincronizó (la «base»), y devuelve una lista ordenada de acciones. No toca
// el disco ni la red, así que se prueba con tablas de casos. Quien la use (el motor)
// ejecuta las acciones y actualiza la base.
//
// Los lados se llaman A (el origen del par) y B (el destino).
//
// Modos:
//   - Mirror: A manda. B se hace igual que A, incluido borrar lo que sobre en B.
//   - Copy:   como Mirror, pero sin borrar nunca nada en B.
//   - TwoWay: bidireccional. Los cambios de un lado pasan al otro, y la base permite
//     distinguir «lo borraron» de «es nuevo» y detectar conflictos.
//
// Reglas que no dependen de la política de conflictos:
//   - Nunca se pierde un cambio: si un lado borró un archivo y el otro lo modificó,
//     se conserva el modificado.
//   - Una carpeta solo se borra si, tras las demás acciones, no queda nada vivo dentro.
//   - Si algo es un archivo en un lado y una carpeta en el otro, no se toca (Conflict).
package planner

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"syncer/internal/scan"
)

// mtimeTolerance es la diferencia de fechas que se considera «la misma» (algunos
// sistemas de archivos, como FAT, guardan las fechas con precisión de 2 segundos).
const mtimeTolerance = 2 * time.Second

// Entry es lo que se sabe de un archivo o carpeta en un lado.
type Entry = scan.Entry

// Side es cómo estaba un archivo en un lado en la última sincronización correcta.
type Side struct {
	Size    int64
	ModTime time.Time
	Version string // ETag u otro identificador de versión (almacenes remotos)
}

// BaseEntry es cómo estaba una ruta en los dos lados tras la última sincronización.
type BaseEntry struct {
	IsDir bool
	A, B  Side
}

// Mode es el modo de sincronización de un par.
type Mode int

const (
	Mirror Mode = iota // A manda; B se hace igual que A, borrando lo que sobre
	Copy               // A manda; no se borra nada en B
	TwoWay             // bidireccional
)

// ConflictPolicy dice qué hacer cuando, en modo TwoWay, los dos lados han cambiado
// el mismo archivo de forma distinta.
type ConflictPolicy int

const (
	KeepBoth ConflictPolicy = iota // se conservan las dos: la más antigua se renombra como copia de conflicto
	Ask                            // no se toca nada y se registra el conflicto
	Newer                          // gana la más reciente (la otra va a la papelera al sobrescribirse)
	PreferA                        // gana siempre A
	PreferB                        // gana siempre B
)

// Motivos de los conflictos (Action.Reason de las acciones Conflict).
const (
	ReasonBothChanged  = "los dos lados han cambiado"
	ReasonTypeMismatch = "es un archivo en un lado y una carpeta en el otro"
)

// Options ajusta cómo se planifica.
type Options struct {
	Mode     Mode
	Conflict ConflictPolicy

	// Only, si no está vacío, limita la planificación a esa ruta (se usa para
	// resolver un conflicto concreto). Los nombres de las copias de conflicto
	// siguen comprobándose contra todo el contenido de a y b.
	Only string

	// Now da la fecha con la que se nombran las copias de conflicto.
	Now time.Time
	// LabelA y LabelB identifican cada lado en el nombre de las copias de conflicto
	// (por ejemplo el nombre del equipo). Por defecto, «A» y «B».
	LabelA, LabelB string

	// SameContent comprueba si un archivo tiene el mismo contenido en los dos lados.
	// Se llama solo cuando el tamaño coincide pero las fechas no permiten saberlo.
	// Si es nil, esos archivos se consideran distintos.
	SameContent func(path string) (bool, error)
}

// Kind es el tipo de una acción.
type Kind int

const (
	MakeDirA   Kind = iota // crear carpeta en A
	MakeDirB               // crear carpeta en B
	CopyAToB               // copiar archivo de A a B (sustituye el de B si existe)
	CopyBToA               // copiar archivo de B a A (sustituye el de A si existe)
	RenameA                // renombrar en A: Path → NewPath
	RenameB                // renombrar en B: Path → NewPath
	DeleteA                // borrar en A (archivo o carpeta vacía)
	DeleteB                // borrar en B (archivo o carpeta vacía)
	Conflict               // no se hace nada; hay que resolverlo a mano
	RecordBase             // los dos lados ya son iguales: anotarlo en la base
	ForgetBase             // ya no existe en ningún lado: quitarlo de la base
)

func (k Kind) String() string {
	switch k {
	case MakeDirA:
		return "MKDIR A"
	case MakeDirB:
		return "MKDIR B"
	case CopyAToB:
		return "COPY A→B"
	case CopyBToA:
		return "COPY B→A"
	case RenameA:
		return "RENAME A"
	case RenameB:
		return "RENAME B"
	case DeleteA:
		return "DELETE A"
	case DeleteB:
		return "DELETE B"
	case Conflict:
		return "CONFLICT"
	case RecordBase:
		return "RECORD"
	case ForgetBase:
		return "FORGET"
	}
	return "?"
}

// IsIO dice si la acción toca el disco o la red (a diferencia de las que solo
// actualizan la base o avisan de un conflicto).
func (k Kind) IsIO() bool {
	switch k {
	case Conflict, RecordBase, ForgetBase:
		return false
	}
	return true
}

// Action es una operación sobre una ruta relativa (con «/» como separador).
type Action struct {
	Kind    Kind
	Path    string
	NewPath string // solo en RenameA y RenameB
	Reason  string // explicación breve, para el log y la interfaz
}

// Plan calcula las acciones necesarias. a y b son el estado actual de cada lado y
// base el de la última sincronización (puede ser nil; solo se usa si hay entrada
// para la ruta). Las acciones salen en un orden en el que se pueden ejecutar
// seguidas: primero los conflictos (solo informativos), después crear carpetas,
// renombrar, copiar y borrar (archivos antes que carpetas, las más profundas
// primero), y al final las anotaciones de la base.
func Plan(a, b map[string]Entry, base map[string]BaseEntry, opts Options) ([]Action, error) {
	p := &planner{a: a, b: b, base: base, opts: opts, used: map[string]bool{}}
	p.dead[sideA], p.dead[sideB] = map[string]bool{}, map[string]bool{}
	return p.run()
}

const (
	sideA = 0
	sideB = 1
)

type verdict int

const (
	same verdict = iota
	aChanged
	bChanged
	bothChanged
)

type planner struct {
	a, b map[string]Entry
	base map[string]BaseEntry
	opts Options

	conflicts, mkdirs, renames, copies, deletes, books []Action

	dirDeletes [2][]string     // carpetas que podrían borrarse, por lado
	dead       [2]map[string]bool // rutas que se van a borrar en cada lado
	blocked    []string        // rutas con conflicto de tipo: no se toca nada por debajo
	used       map[string]bool // nombres de copias de conflicto ya asignados
}

func (p *planner) run() ([]Action, error) {
	for _, path := range p.paths() {
		if p.isBlocked(path) {
			continue
		}
		if err := p.decide(path); err != nil {
			return nil, err
		}
	}
	p.resolveDirDeletes()
	return p.assemble(), nil
}

func (p *planner) paths() []string {
	if p.opts.Only != "" {
		return []string{p.opts.Only}
	}
	set := make(map[string]struct{}, len(p.a)+len(p.b)+len(p.base))
	for k := range p.a {
		set[k] = struct{}{}
	}
	for k := range p.b {
		set[k] = struct{}{}
	}
	for k := range p.base {
		set[k] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out) // una carpeta siempre va antes que su contenido
	return out
}

func (p *planner) isBlocked(path string) bool {
	for _, b := range p.blocked {
		if strings.HasPrefix(path, b+"/") {
			return true
		}
	}
	return false
}

func (p *planner) decide(path string) error {
	a, aok := p.a[path]
	b, bok := p.b[path]
	bs, hasBase := p.base[path]

	switch {
	case !aok && !bok:
		if hasBase {
			p.books = append(p.books, Action{Kind: ForgetBase, Path: path})
		}
		return nil
	case aok && bok:
		return p.both(path, a, b, bs, hasBase)
	case aok:
		p.onlyA(path, a, bs, hasBase)
		return nil
	default:
		p.onlyB(path, b, bs, hasBase)
		return nil
	}
}

// ---------------------------------------------------------------- en los dos lados

func (p *planner) both(path string, a, b Entry, bs BaseEntry, hasBase bool) error {
	if a.IsDir != b.IsDir {
		p.conflicts = append(p.conflicts, Action{Kind: Conflict, Path: path, Reason: ReasonTypeMismatch})
		p.blocked = append(p.blocked, path)
		return nil
	}
	if a.IsDir {
		if !hasBase || !bs.IsDir {
			p.record(path)
		}
		return nil
	}

	v, err := p.classify(path, a, b, bs, hasBase)
	if err != nil {
		return err
	}
	switch v {
	case same:
		if !hasBase || bs.IsDir || changed(a, bs.A) || changed(b, bs.B) {
			p.record(path)
		}
	case aChanged:
		p.copy(CopyAToB, path, "")
	case bChanged:
		if p.opts.Mode == TwoWay {
			p.copy(CopyBToA, path, "")
		} else {
			p.copy(CopyAToB, path, "A manda")
		}
	case bothChanged:
		if p.opts.Mode != TwoWay {
			p.copy(CopyAToB, path, "A manda")
		} else {
			p.resolve(path, a, b)
		}
	}
	return nil
}

// classify compara el estado actual de un archivo presente en los dos lados con la
// base. Sin base, o si los dos lados han cambiado, compara los lados entre sí.
func (p *planner) classify(path string, a, b Entry, bs BaseEntry, hasBase bool) (verdict, error) {
	if hasBase && !bs.IsDir {
		ca, cb := changed(a, bs.A), changed(b, bs.B)
		switch {
		case !ca && !cb:
			return same, nil
		case ca && !cb:
			return aChanged, nil
		case !ca && cb:
			return bChanged, nil
		}
	}
	eq, err := p.sameContent(path, a, b)
	if err != nil {
		return 0, err
	}
	if eq {
		return same, nil
	}
	return bothChanged, nil
}

func (p *planner) sameContent(path string, a, b Entry) (bool, error) {
	if a.Size != b.Size {
		return false, nil
	}
	if absDur(a.ModTime.Sub(b.ModTime)) <= mtimeTolerance {
		return true, nil
	}
	if p.opts.SameContent == nil {
		return false, nil
	}
	eq, err := p.opts.SameContent(path)
	if err != nil {
		return false, fmt.Errorf("comparando %q: %w", path, err)
	}
	return eq, nil
}

// changed dice si un archivo ha cambiado respecto a como estaba en la base.
func changed(cur Entry, base Side) bool {
	if cur.Version != "" && base.Version != "" {
		return cur.Version != base.Version
	}
	if cur.Size != base.Size {
		return true
	}
	if cur.ModTime.IsZero() || base.ModTime.IsZero() {
		return false // sin fechas fiables, solo se puede comparar el tamaño
	}
	return absDur(cur.ModTime.Sub(base.ModTime)) > mtimeTolerance
}

// resolve aplica la política de conflictos a un archivo que han cambiado los dos
// lados de forma distinta.
func (p *planner) resolve(path string, a, b Entry) {
	aWins := !b.ModTime.After(a.ModTime) // A gana salvo que B sea estrictamente más reciente
	switch p.opts.Conflict {
	case Ask:
		p.conflicts = append(p.conflicts, Action{Kind: Conflict, Path: path, Reason: ReasonBothChanged})
	case PreferA:
		p.copy(CopyAToB, path, "los dos lados cambiaron: gana A")
	case PreferB:
		p.copy(CopyBToA, path, "los dos lados cambiaron: gana B")
	case Newer:
		if aWins {
			p.copy(CopyAToB, path, "los dos lados cambiaron: gana la más reciente (A)")
		} else {
			p.copy(CopyBToA, path, "los dos lados cambiaron: gana la más reciente (B)")
		}
	default: // KeepBoth
		p.keepBoth(path, aWins)
	}
}

// keepBoth conserva las dos versiones: la perdedora (la más antigua) se renombra en
// su lado como copia de conflicto, la ganadora se copia al otro lado con el nombre
// original, y la copia de conflicto se copia también al otro lado.
func (p *planner) keepBoth(path string, aWins bool) {
	reason := "los dos lados cambiaron: se conservan las dos versiones"
	if aWins { // la versión de B pierde
		name := p.conflictName(path, p.label(sideB))
		p.renames = append(p.renames, Action{Kind: RenameB, Path: path, NewPath: name, Reason: reason})
		p.copy(CopyAToB, path, reason)
		p.copy(CopyBToA, name, reason)
		return
	}
	name := p.conflictName(path, p.label(sideA))
	p.renames = append(p.renames, Action{Kind: RenameA, Path: path, NewPath: name, Reason: reason})
	p.copy(CopyBToA, path, reason)
	p.copy(CopyAToB, name, reason)
}

func (p *planner) label(side int) string {
	if side == sideA {
		if p.opts.LabelA != "" {
			return p.opts.LabelA
		}
		return "A"
	}
	if p.opts.LabelB != "" {
		return p.opts.LabelB
	}
	return "B"
}

// conflictName da un nombre libre en los dos lados: «a (conflicto 2026-12-16 B).txt».
func (p *planner) conflictName(path, label string) string {
	date := p.opts.Now.Format("2006-01-02")
	for n := 1; ; n++ {
		tag := fmt.Sprintf("conflicto %s %s", date, label)
		if n > 1 {
			tag = fmt.Sprintf("%s %d", tag, n)
		}
		cand := suffixName(path, tag)
		_, inA := p.a[cand]
		_, inB := p.b[cand]
		if !inA && !inB && !p.used[cand] {
			p.used[cand] = true
			return cand
		}
	}
}

// suffixName inserta « (tag)» antes de la extensión: «docs/a.txt» → «docs/a (tag).txt».
func suffixName(p, tag string) string {
	dir, file := path.Split(p)
	ext := path.Ext(file)
	name := strings.TrimSuffix(file, ext)
	if name == "" { // archivo oculto como «.env»: no tiene extensión
		name, ext = file, ""
	}
	return dir + name + " (" + tag + ")" + ext
}

// ---------------------------------------------------------------- solo en un lado

func (p *planner) onlyA(path string, a Entry, bs BaseEntry, hasBase bool) {
	twoWay := p.opts.Mode == TwoWay

	if a.IsDir {
		if twoWay && hasBase && bs.IsDir {
			// Existía en los dos y B la borró: se borra en A si no queda nada vivo dentro.
			p.dirDeletes[sideA] = append(p.dirDeletes[sideA], path)
			return
		}
		p.mkdir(sideB, path)
		return
	}

	if twoWay && hasBase && !bs.IsDir {
		if !changed(a, bs.A) {
			p.deleteFile(sideA, path, "borrado en B")
			return
		}
		p.copy(CopyAToB, path, "borrado en B pero modificado en A: se conserva")
		return
	}
	p.copy(CopyAToB, path, "")
}

func (p *planner) onlyB(path string, b Entry, bs BaseEntry, hasBase bool) {
	switch p.opts.Mode {
	case Copy:
		return // copiar nunca borra
	case Mirror:
		if b.IsDir {
			p.dirDeletes[sideB] = append(p.dirDeletes[sideB], path)
		} else {
			p.deleteFile(sideB, path, "no existe en A")
		}
		return
	}

	// TwoWay
	if b.IsDir {
		if hasBase && bs.IsDir {
			p.dirDeletes[sideB] = append(p.dirDeletes[sideB], path) // A la borró
		} else {
			p.mkdir(sideA, path)
		}
		return
	}
	if hasBase && !bs.IsDir {
		if !changed(b, bs.B) {
			p.deleteFile(sideB, path, "borrado en A")
			return
		}
		p.copy(CopyBToA, path, "borrado en A pero modificado en B: se conserva")
		return
	}
	p.copy(CopyBToA, path, "")
}

// resolveDirDeletes decide las carpetas que se borran: solo las que quedan sin
// nada vivo dentro. Las demás se recrean en el otro lado, porque algo de dentro se
// conserva.
func (p *planner) resolveDirDeletes() {
	for side := sideA; side <= sideB; side++ {
		snap := p.a
		if side == sideB {
			snap = p.b
		}
		dirs := p.dirDeletes[side]
		sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) }) // las más profundas primero

		for _, d := range dirs {
			if p.hasSurvivors(side, snap, d) {
				if p.opts.Mode == TwoWay {
					p.mkdir(1-side, d) // algo de dentro se conserva: la carpeta se recrea en el otro lado
				}
				continue
			}
			p.deleteFile(side, d, "carpeta borrada en el otro lado")
		}
	}
}

func (p *planner) hasSurvivors(side int, snap map[string]Entry, dir string) bool {
	prefix := dir + "/"
	for q := range snap {
		if strings.HasPrefix(q, prefix) && !p.dead[side][q] {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- acciones

func (p *planner) record(path string) {
	p.books = append(p.books, Action{Kind: RecordBase, Path: path})
}

func (p *planner) copy(kind Kind, path, reason string) {
	p.copies = append(p.copies, Action{Kind: kind, Path: path, Reason: reason})
}

func (p *planner) mkdir(side int, path string) {
	kind := MakeDirB
	if side == sideA {
		kind = MakeDirA
	}
	p.mkdirs = append(p.mkdirs, Action{Kind: kind, Path: path})
}

// deleteFile planifica un borrado (de un archivo o de una carpeta ya comprobada).
func (p *planner) deleteFile(side int, path, reason string) {
	kind := DeleteB
	if side == sideA {
		kind = DeleteA
	}
	p.dead[side][path] = true
	p.deletes = append(p.deletes, Action{Kind: kind, Path: path, Reason: reason})
}

func (p *planner) assemble() []Action {
	byPath := func(s []Action) {
		sort.SliceStable(s, func(i, j int) bool { return s[i].Path < s[j].Path })
	}
	byPath(p.mkdirs)
	byPath(p.copies)

	out := make([]Action, 0, len(p.conflicts)+len(p.mkdirs)+len(p.renames)+len(p.copies)+len(p.deletes)+len(p.books))
	out = append(out, p.conflicts...)
	out = append(out, p.mkdirs...)
	out = append(out, p.renames...)
	out = append(out, p.copies...)
	out = append(out, p.deletes...)
	out = append(out, p.books...)
	return out
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
