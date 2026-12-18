package planner

import (
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"time"

	"syncer/internal/mirror"
)

var (
	t0 = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	t1 = t0.Add(time.Minute)
	t2 = t0.Add(2 * time.Minute)
)

// ---------------------------------------------------------------- ayudas

func file(size int64, mt time.Time) Entry { return Entry{Size: size, ModTime: mt} }
func dir() Entry                           { return Entry{IsDir: true} }
func ptr[T any](v T) *T                    { return &v }

func synced(size int64, mt time.Time) BaseEntry {
	s := Side{Size: size, ModTime: mt}
	return BaseEntry{A: s, B: s}
}

func sigs(actions []Action) []string {
	out := make([]string, 0, len(actions))
	for _, a := range actions {
		s := a.Kind.String() + " " + a.Path
		if a.NewPath != "" {
			s += " → " + a.NewPath
		}
		out = append(out, s)
	}
	return out
}

func mustPlan(t *testing.T, a, b map[string]Entry, base map[string]BaseEntry, opts Options) []string {
	t.Helper()
	acts, err := Plan(a, b, base, opts)
	if err != nil {
		t.Fatal(err)
	}
	return sigs(acts)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func check(t *testing.T, got, want []string) {
	t.Helper()
	if !equalStrings(got, want) {
		t.Errorf("acciones distintas:\n  obtenidas: %q\n  esperadas: %q", got, want)
	}
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func contains(s []string, want string) bool {
	for _, x := range s {
		if x == want {
			return true
		}
	}
	return false
}

// single arma los mapas de un único archivo "f.txt".
func single(a, b *Entry, base *BaseEntry) (map[string]Entry, map[string]Entry, map[string]BaseEntry) {
	am, bm, bs := map[string]Entry{}, map[string]Entry{}, map[string]BaseEntry{}
	if a != nil {
		am["f.txt"] = *a
	}
	if b != nil {
		bm["f.txt"] = *b
	}
	if base != nil {
		bs["f.txt"] = *base
	}
	return am, bm, bs
}

// ---------------------------------------------------------------- bidireccional: archivos

func TestTwoWayFiles(t *testing.T) {
	conflictA := "f (conflicto 2026-12-16 A).txt"
	conflictB := "f (conflicto 2026-12-16 B).txt"

	cases := []struct {
		name string
		a, b *Entry
		base *BaseEntry
		opts Options
		want []string
	}{
		{"nuevo en A", ptr(file(5, t0)), nil, nil, Options{}, []string{"COPY A→B f.txt"}},
		{"nuevo en B", nil, ptr(file(5, t0)), nil, Options{}, []string{"COPY B→A f.txt"}},
		{"nuevo en los dos e igual", ptr(file(5, t0)), ptr(file(5, t0.Add(time.Second))), nil, Options{}, []string{"RECORD f.txt"}},
		{"sin cambios", ptr(file(5, t0)), ptr(file(5, t0)), ptr(synced(5, t0)), Options{}, []string{}},
		{"cambio dentro de la tolerancia de fechas", ptr(file(5, t0.Add(time.Second))), ptr(file(5, t0)), ptr(synced(5, t0)), Options{}, []string{}},
		{"cambió A", ptr(file(6, t1)), ptr(file(5, t0)), ptr(synced(5, t0)), Options{}, []string{"COPY A→B f.txt"}},
		{"cambió B", ptr(file(5, t0)), ptr(file(6, t1)), ptr(synced(5, t0)), Options{}, []string{"COPY B→A f.txt"}},
		{"cambiaron los dos y ahora son iguales", ptr(file(6, t1)), ptr(file(6, t1)), ptr(synced(5, t0)), Options{}, []string{"RECORD f.txt"}},
		{"borrado en A, B sin tocar", nil, ptr(file(5, t0)), ptr(synced(5, t0)), Options{}, []string{"DELETE B f.txt"}},
		{"borrado en B, A sin tocar", ptr(file(5, t0)), nil, ptr(synced(5, t0)), Options{}, []string{"DELETE A f.txt"}},
		{"borrado en A pero B cambiado: se conserva", nil, ptr(file(6, t1)), ptr(synced(5, t0)), Options{}, []string{"COPY B→A f.txt"}},
		{"borrado en B pero A cambiado: se conserva", ptr(file(6, t1)), nil, ptr(synced(5, t0)), Options{}, []string{"COPY A→B f.txt"}},
		{"borrado en los dos", nil, nil, ptr(synced(5, t0)), Options{}, []string{"FORGET f.txt"}},

		// Conflictos: los dos lados cambiaron de forma distinta.
		{"conflicto, conservar ambas (B más reciente)", ptr(file(6, t1)), ptr(file(7, t2)), ptr(synced(5, t0)), Options{},
			[]string{"RENAME A f.txt → " + conflictA, "COPY A→B " + conflictA, "COPY B→A f.txt"}},
		{"conflicto, conservar ambas (A más reciente)", ptr(file(7, t2)), ptr(file(6, t1)), ptr(synced(5, t0)), Options{},
			[]string{"RENAME B f.txt → " + conflictB, "COPY B→A " + conflictB, "COPY A→B f.txt"}},
		{"nuevos y distintos en los dos lados, conservar ambas", ptr(file(5, t1)), ptr(file(6, t0)), nil, Options{},
			[]string{"RENAME B f.txt → " + conflictB, "COPY B→A " + conflictB, "COPY A→B f.txt"}},
		{"conflicto, preguntar", ptr(file(6, t1)), ptr(file(7, t2)), ptr(synced(5, t0)), Options{Conflict: Ask}, []string{"CONFLICT f.txt"}},
		{"conflicto, gana A", ptr(file(6, t1)), ptr(file(7, t2)), ptr(synced(5, t0)), Options{Conflict: PreferA}, []string{"COPY A→B f.txt"}},
		{"conflicto, gana B", ptr(file(7, t2)), ptr(file(6, t1)), ptr(synced(5, t0)), Options{Conflict: PreferB}, []string{"COPY B→A f.txt"}},
		{"conflicto, gana la más reciente (B)", ptr(file(6, t1)), ptr(file(7, t2)), ptr(synced(5, t0)), Options{Conflict: Newer}, []string{"COPY B→A f.txt"}},
		{"conflicto, gana la más reciente (A)", ptr(file(7, t2)), ptr(file(6, t1)), ptr(synced(5, t0)), Options{Conflict: Newer}, []string{"COPY A→B f.txt"}},
		{"conflicto con la misma fecha: gana A", ptr(file(6, t1)), ptr(file(7, t1)), ptr(synced(5, t0)), Options{Conflict: Newer}, []string{"COPY A→B f.txt"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, b, base := single(c.a, c.b, c.base)
			opts := c.opts
			opts.Mode = TwoWay
			opts.Now = t0
			check(t, mustPlan(t, a, b, base, opts), c.want)
		})
	}
}

func TestConflictNamesUseLabelsAndAreUnique(t *testing.T) {
	// B más reciente: pierde A. Ya existe una copia de conflicto con ese nombre en A.
	a := map[string]Entry{"f.txt": file(6, t1), "f (conflicto 2026-12-16 A).txt": file(1, t0)}
	b := map[string]Entry{"f.txt": file(7, t2)}
	base := map[string]BaseEntry{"f.txt": synced(5, t0)}

	got := mustPlan(t, a, b, base, Options{Mode: TwoWay, Now: t0})
	if !contains(got, "RENAME A f.txt → f (conflicto 2026-12-16 A 2).txt") {
		t.Errorf("debería usar un nombre libre con sufijo 2: %q", got)
	}

	// Con etiquetas de equipo.
	a = map[string]Entry{"f.txt": file(7, t2)}
	b = map[string]Entry{"f.txt": file(6, t1)}
	got = mustPlan(t, a, b, base, Options{Mode: TwoWay, Now: t0, LabelA: "portátil", LabelB: "nube"})
	if !contains(got, "RENAME B f.txt → f (conflicto 2026-12-16 nube).txt") {
		t.Errorf("debería usar la etiqueta del lado perdedor: %q", got)
	}
}

func TestSameContentCallback(t *testing.T) {
	a := map[string]Entry{"f.txt": file(5, t0)}
	b := map[string]Entry{"f.txt": file(5, t0.Add(time.Hour))}

	var asked []string
	opts := Options{Mode: TwoWay, Conflict: Ask, Now: t0}

	opts.SameContent = func(p string) (bool, error) { asked = append(asked, p); return true, nil }
	check(t, mustPlan(t, a, b, nil, opts), []string{"RECORD f.txt"})
	if !equalStrings(asked, []string{"f.txt"}) {
		t.Errorf("debería haber preguntado por f.txt: %q", asked)
	}

	opts.SameContent = func(string) (bool, error) { return false, nil }
	check(t, mustPlan(t, a, b, nil, opts), []string{"CONFLICT f.txt"})

	opts.SameContent = func(string) (bool, error) { return false, errors.New("disco ausente") }
	if _, err := Plan(a, b, nil, opts); err == nil || !strings.Contains(err.Error(), "f.txt") {
		t.Errorf("el error de la comparación debería propagarse con la ruta: %v", err)
	}

	// No se pregunta si el tamaño ya los distingue, ni si las fechas coinciden.
	asked = nil
	opts.SameContent = func(p string) (bool, error) { asked = append(asked, p); return true, nil }
	mustPlan(t, a, map[string]Entry{"f.txt": file(6, t0)}, nil, opts)
	mustPlan(t, a, map[string]Entry{"f.txt": file(5, t0.Add(time.Second))}, nil, opts)
	if len(asked) != 0 {
		t.Errorf("no debería haber preguntado: %q", asked)
	}
}

func TestVersionsDetectChangesWithoutDates(t *testing.T) {
	// B es un almacén remoto: no conserva fechas, pero da una versión (ETag).
	base := map[string]BaseEntry{"f.txt": {
		A: Side{Size: 5, ModTime: t0},
		B: Side{Size: 5, ModTime: t2, Version: "v1"},
	}}
	a := map[string]Entry{"f.txt": file(5, t0)}

	unchanged := map[string]Entry{"f.txt": {Size: 5, ModTime: t0.Add(time.Hour), Version: "v1"}}
	check(t, mustPlan(t, a, unchanged, base, Options{Mode: TwoWay, Now: t0}), []string{})

	edited := map[string]Entry{"f.txt": {Size: 5, ModTime: t2, Version: "v2"}}
	check(t, mustPlan(t, a, edited, base, Options{Mode: TwoWay, Now: t0}), []string{"COPY B→A f.txt"})

	// En modo espejo también: sin cambios no se vuelve a subir aunque las fechas difieran.
	check(t, mustPlan(t, a, unchanged, base, Options{Mode: Mirror, Now: t0}), []string{})
}

// ---------------------------------------------------------------- espejo y copiar

func TestMirrorAndCopyFiles(t *testing.T) {
	cases := []struct {
		name string
		mode Mode
		a, b *Entry
		base *BaseEntry
		want []string
	}{
		{"nuevo en A (espejo)", Mirror, ptr(file(5, t0)), nil, nil, []string{"COPY A→B f.txt"}},
		{"nuevo en A (copiar)", Copy, ptr(file(5, t0)), nil, nil, []string{"COPY A→B f.txt"}},
		{"sobra en B (espejo): se borra", Mirror, nil, ptr(file(5, t0)), nil, []string{"DELETE B f.txt"}},
		{"sobra en B (copiar): se deja", Copy, nil, ptr(file(5, t0)), nil, []string{}},
		{"A borrado con base (espejo)", Mirror, nil, ptr(file(5, t0)), ptr(synced(5, t0)), []string{"DELETE B f.txt"}},
		{"A borrado con base (copiar)", Copy, nil, ptr(file(5, t0)), ptr(synced(5, t0)), []string{}},
		{"B editado con A sin tocar: A manda", Mirror, ptr(file(5, t0)), ptr(file(9, t2)), ptr(synced(5, t0)), []string{"COPY A→B f.txt"}},
		{"B editado con A sin tocar (copiar)", Copy, ptr(file(5, t0)), ptr(file(9, t2)), ptr(synced(5, t0)), []string{"COPY A→B f.txt"}},
		{"los dos cambiaron: A manda", Mirror, ptr(file(6, t1)), ptr(file(9, t2)), ptr(synced(5, t0)), []string{"COPY A→B f.txt"}},
		{"distintos sin base: A manda", Mirror, ptr(file(5, t0)), ptr(file(5, t2)), nil, []string{"COPY A→B f.txt"}},
		{"iguales sin base", Mirror, ptr(file(5, t0)), ptr(file(5, t0)), nil, []string{"RECORD f.txt"}},
		{"iguales con base", Mirror, ptr(file(5, t0)), ptr(file(5, t0)), ptr(synced(5, t0)), []string{}},
		{"borrado en los dos", Mirror, nil, nil, ptr(synced(5, t0)), []string{"FORGET f.txt"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, b, base := single(c.a, c.b, c.base)
			check(t, mustPlan(t, a, b, base, Options{Mode: c.mode, Now: t0}), c.want)
		})
	}
}

// ---------------------------------------------------------------- carpetas

func TestTwoWayDirectories(t *testing.T) {
	opts := Options{Mode: TwoWay, Now: t0}
	dirBase := BaseEntry{IsDir: true}

	t.Run("carpeta nueva en A", func(t *testing.T) {
		check(t, mustPlan(t, map[string]Entry{"d": dir()}, nil, nil, opts), []string{"MKDIR B d"})
	})
	t.Run("carpeta nueva en B", func(t *testing.T) {
		check(t, mustPlan(t, nil, map[string]Entry{"d": dir()}, nil, opts), []string{"MKDIR A d"})
	})
	t.Run("carpeta nueva en los dos", func(t *testing.T) {
		check(t, mustPlan(t, map[string]Entry{"d": dir()}, map[string]Entry{"d": dir()}, nil, opts), []string{"RECORD d"})
	})
	t.Run("borrada en B y vacía en A", func(t *testing.T) {
		check(t, mustPlan(t, map[string]Entry{"d": dir()}, nil, map[string]BaseEntry{"d": dirBase}, opts), []string{"DELETE A d"})
	})
	t.Run("borrada en B con contenido sin tocar en A", func(t *testing.T) {
		a := map[string]Entry{"d": dir(), "d/x": file(5, t0), "d/sub": dir(), "d/sub/y": file(5, t0)}
		base := map[string]BaseEntry{"d": dirBase, "d/x": synced(5, t0), "d/sub": dirBase, "d/sub/y": synced(5, t0)}
		check(t, mustPlan(t, a, nil, base, opts),
			[]string{"DELETE A d/sub/y", "DELETE A d/x", "DELETE A d/sub", "DELETE A d"})
	})
	t.Run("borrada en B pero A tiene algo nuevo dentro: no se borra", func(t *testing.T) {
		a := map[string]Entry{"d": dir(), "d/nuevo": file(5, t0)}
		base := map[string]BaseEntry{"d": dirBase}
		check(t, mustPlan(t, a, nil, base, opts), []string{"MKDIR B d", "COPY A→B d/nuevo"})
	})
	t.Run("borrada en A pero B modificó algo dentro: se recrea y se conserva", func(t *testing.T) {
		b := map[string]Entry{"d": dir(), "d/x": file(9, t2), "d/y": file(5, t0)}
		base := map[string]BaseEntry{"d": dirBase, "d/x": synced(5, t0), "d/y": synced(5, t0)}
		check(t, mustPlan(t, nil, b, base, opts), []string{"MKDIR A d", "COPY B→A d/x", "DELETE B d/y"})
	})
}

func TestMirrorDeletesExtraDirectoriesDeepestFirst(t *testing.T) {
	a := map[string]Entry{"keep": dir()}
	b := map[string]Entry{"keep": dir(), "old": dir(), "old/x": file(1, t0), "old/sub": dir(), "old/sub/y": file(1, t0)}

	check(t, mustPlan(t, a, b, nil, Options{Mode: Mirror, Now: t0}),
		[]string{"DELETE B old/sub/y", "DELETE B old/x", "DELETE B old/sub", "DELETE B old", "RECORD keep"})
	check(t, mustPlan(t, a, b, nil, Options{Mode: Copy, Now: t0}), []string{"RECORD keep"})
}

func TestTypeMismatchIsReportedAndItsContentSkipped(t *testing.T) {
	a := map[string]Entry{"x": file(5, t0)}
	b := map[string]Entry{"x": dir(), "x/child": file(1, t0)}

	for _, mode := range []Mode{Mirror, Copy, TwoWay} {
		check(t, mustPlan(t, a, b, nil, Options{Mode: mode, Now: t0}), []string{"CONFLICT x"})
	}
}

// ---------------------------------------------------------------- Mirror/Copy equivalen al motor v1

var skeleton = []struct {
	path string
	dir  bool
}{
	{"d1", true}, {"d1/d2", true}, {"d3", true},
	{"f1", false}, {"d1/f2", false}, {"d1/d2/f3", false}, {"d3/f4", false}, {"d3/f5", false},
}

func parentOf(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

func randTree(rng *rand.Rand) map[string]Entry {
	mtimes := []time.Time{t0, t0.Add(time.Second), t0.Add(5 * time.Second)}
	m := map[string]Entry{}
	for _, s := range skeleton {
		if rng.Intn(100) >= 65 {
			continue
		}
		if s.dir {
			m[s.path] = dir()
		} else {
			m[s.path] = file(int64(5+rng.Intn(2)), mtimes[rng.Intn(len(mtimes))])
		}
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	for _, k := range keys {
		for anc := parentOf(k); anc != ""; anc = parentOf(anc) {
			if _, ok := m[anc]; !ok {
				m[anc] = dir()
			}
		}
	}
	return m
}

func legacyForm(t *testing.T, acts []Action) []string {
	t.Helper()
	var out []string
	for _, a := range acts {
		switch a.Kind {
		case MakeDirB:
			out = append(out, "MKDIR "+a.Path)
		case CopyAToB:
			out = append(out, "COPY "+a.Path)
		case DeleteB:
			out = append(out, "DELETE "+a.Path)
		case Conflict:
			out = append(out, "CONFLICT "+a.Path)
		case RecordBase, ForgetBase:
			// solo anotaciones de la base: el motor v1 no las tiene
		default:
			t.Fatalf("en modo espejo/copiar no debería salir %v %s", a.Kind, a.Path)
		}
	}
	return out
}

func TestMirrorAndCopyMatchTheV1Planner(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 500; i++ {
		a, b := randTree(rng), randTree(rng)
		for _, del := range []bool{false, true} {
			mode := Copy
			if del {
				mode = Mirror
			}

			old, conflicts := mirror.Plan(a, b, del)
			if len(conflicts) != 0 {
				t.Fatalf("el generador no debería producir conflictos: %v", conflicts)
			}
			var want []string
			for _, act := range old {
				want = append(want, act.Kind.String()+" "+act.Path)
			}

			acts, err := Plan(a, b, nil, Options{Mode: mode, Now: t0})
			if err != nil {
				t.Fatal(err)
			}
			got := legacyForm(t, acts)
			if !equalStrings(sorted(got), sorted(want)) {
				t.Fatalf("iteración %d (borrar=%v) distinta del motor v1:\n  A: %s\n  B: %s\n  v1:    %q\n  nuevo: %q",
					i, del, dump(a), dump(b), sorted(want), sorted(got))
			}
			checkOrder(t, acts, fmt.Sprintf("iteración %d", i))
		}
	}
}

func TestTypeMismatchMatchesTheV1Planner(t *testing.T) {
	a := map[string]Entry{"x": file(5, t0), "ok": file(1, t0)}
	b := map[string]Entry{"x": dir()}

	old, conflicts := mirror.Plan(a, b, true)
	if !equalStrings(conflicts, []string{"x"}) || len(old) != 1 || old[0].Path != "ok" {
		t.Fatalf("el motor v1 ya no se comporta como se esperaba: %v %v", old, conflicts)
	}
	check(t, mustPlan(t, a, b, nil, Options{Mode: Mirror, Now: t0}), []string{"CONFLICT x", "COPY A→B ok"})
}

// ---------------------------------------------------------------- bidireccional: propiedades

var (
	skeletonDirs  = []string{"d1", "d1/d2", "d3"}
	skeletonFiles = []string{"f1", "d1/f2", "d1/d2/f3", "d3/f4", "d3/f5"}
	newFiles      = []string{"n1", "d1/n2", "d3/n3", "d1/d2/n4"}
)

func initialTree() map[string]Entry {
	m := map[string]Entry{}
	for _, p := range skeletonDirs {
		m[p] = dir()
	}
	for _, p := range skeletonFiles {
		m[p] = file(10, t0)
	}
	return m
}

func cloneTree(m map[string]Entry) map[string]Entry {
	out := make(map[string]Entry, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func removeSubtree(m map[string]Entry, root string) {
	delete(m, root)
	for k := range m {
		if strings.HasPrefix(k, root+"/") {
			delete(m, k)
		}
	}
}

func parentExists(m map[string]Entry, p string) bool {
	par := parentOf(p)
	if par == "" {
		return true
	}
	e, ok := m[par]
	return ok && e.IsDir
}

func randMinutes(rng *rand.Rand) time.Time {
	return t0.Add(time.Duration(1+rng.Intn(5)) * time.Minute)
}

// mutate simula lo que hace un usuario en un lado: borrar carpetas, borrar y
// modificar archivos, y crear archivos y carpetas nuevos.
func mutate(rng *rand.Rand, m map[string]Entry) {
	for _, d := range []string{"d1/d2", "d1", "d3"} {
		if rng.Intn(100) < 10 {
			removeSubtree(m, d)
		}
	}
	for _, p := range skeletonFiles {
		e, ok := m[p]
		if !ok || e.IsDir {
			continue
		}
		switch r := rng.Intn(100); {
		case r < 12:
			delete(m, p)
		case r < 35:
			m[p] = file(int64(11+rng.Intn(3)), randMinutes(rng))
		}
	}
	for _, p := range newFiles {
		if rng.Intn(100) < 25 && parentExists(m, p) {
			m[p] = file(int64(10+rng.Intn(3)), randMinutes(rng))
		}
	}
	if rng.Intn(100) < 15 {
		m["d4"] = dir()
		if rng.Intn(2) == 0 {
			m["d4/n5"] = file(int64(10+rng.Intn(3)), randMinutes(rng))
		}
	}
}

func ensureDir(m map[string]Entry, p string) {
	for _, anc := range append(ancestors(p), p) {
		if _, ok := m[anc]; !ok {
			m[anc] = dir()
		}
	}
}

func ancestors(p string) []string {
	var out []string
	for anc := parentOf(p); anc != ""; anc = parentOf(anc) {
		out = append([]string{anc}, out...)
	}
	return out
}

// applyAll ejecuta las acciones sobre dos árboles en memoria, como lo haría el
// motor, y falla si alguna acción no se puede ejecutar.
func applyAll(t *testing.T, a, b map[string]Entry, acts []Action, ctx string) {
	t.Helper()
	copyEntry := func(from, to map[string]Entry, p string) {
		e, ok := from[p]
		if !ok || e.IsDir {
			t.Fatalf("%s: se pide copiar %q pero no hay archivo en el origen", ctx, p)
		}
		for _, anc := range ancestors(p) {
			if _, ok := to[anc]; !ok {
				to[anc] = dir()
			}
		}
		to[p] = e
	}
	rename := func(m map[string]Entry, ac Action) {
		e, ok := m[ac.Path]
		if !ok {
			t.Fatalf("%s: se pide renombrar %q pero no existe", ctx, ac.Path)
		}
		if _, taken := m[ac.NewPath]; taken {
			t.Fatalf("%s: el nombre %q ya existe", ctx, ac.NewPath)
		}
		delete(m, ac.Path)
		m[ac.NewPath] = e
	}
	del := func(m map[string]Entry, p string) {
		if _, ok := m[p]; !ok {
			t.Fatalf("%s: se pide borrar %q pero no existe", ctx, p)
		}
		for k := range m {
			if strings.HasPrefix(k, p+"/") {
				t.Fatalf("%s: se pide borrar la carpeta %q pero no está vacía (%q)", ctx, p, k)
			}
		}
		delete(m, p)
	}

	for _, ac := range acts {
		switch ac.Kind {
		case MakeDirA:
			ensureDir(a, ac.Path)
		case MakeDirB:
			ensureDir(b, ac.Path)
		case CopyAToB:
			copyEntry(a, b, ac.Path)
		case CopyBToA:
			copyEntry(b, a, ac.Path)
		case RenameA:
			rename(a, ac)
		case RenameB:
			rename(b, ac)
		case DeleteA:
			del(a, ac.Path)
		case DeleteB:
			del(b, ac.Path)
		}
	}
}

// buildBase es la base que dejaría el motor tras una sincronización correcta: todo
// lo que quedó igual en los dos lados.
func buildBase(a, b map[string]Entry) map[string]BaseEntry {
	out := map[string]BaseEntry{}
	for p, ea := range a {
		eb, ok := b[p]
		if !ok || ea.IsDir != eb.IsDir {
			continue
		}
		if ea.IsDir {
			out[p] = BaseEntry{IsDir: true}
			continue
		}
		if ea.Size == eb.Size && ea.ModTime.Equal(eb.ModTime) {
			out[p] = BaseEntry{A: Side{Size: ea.Size, ModTime: ea.ModTime}, B: Side{Size: eb.Size, ModTime: eb.ModTime}}
		}
	}
	return out
}

func sameTrees(a, b map[string]Entry) bool {
	if len(a) != len(b) {
		return false
	}
	for p, ea := range a {
		eb, ok := b[p]
		if !ok || ea.IsDir != eb.IsDir || ea.Size != eb.Size || !ea.ModTime.Equal(eb.ModTime) {
			return false
		}
	}
	return true
}

func dump(m map[string]Entry) string {
	var lines []string
	for p, e := range m {
		if e.IsDir {
			lines = append(lines, p+"/")
		} else {
			lines = append(lines, fmt.Sprintf("%s(%d,+%dm)", p, e.Size, int(e.ModTime.Sub(t0)/time.Minute)))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, " ")
}

type ident struct {
	size  int64
	mtime int64
}

// freshContent son los contenidos que alguien ha escrito desde la última
// sincronización (archivos nuevos o modificados), identificados por tamaño y fecha.
func freshContent(a, b map[string]Entry, base map[string]BaseEntry) map[ident]string {
	out := map[ident]string{}
	add := func(side string, m map[string]Entry, pick func(BaseEntry) Side) {
		for p, e := range m {
			if e.IsDir {
				continue
			}
			if bs, ok := base[p]; ok && !bs.IsDir && !changed(e, pick(bs)) {
				continue
			}
			out[ident{e.Size, e.ModTime.UnixNano()}] = side + ":" + p
		}
	}
	add("A", a, func(b BaseEntry) Side { return b.A })
	add("B", b, func(b BaseEntry) Side { return b.B })
	return out
}

func destSide(k Kind) int {
	switch k {
	case CopyAToB, MakeDirB:
		return sideB
	case CopyBToA, MakeDirA:
		return sideA
	}
	return -1
}

// checkOrder comprueba que las acciones se pueden ejecutar seguidas: todo se copia
// antes de borrar, una carpeta se crea antes que su contenido y se borra después.
func checkOrder(t *testing.T, acts []Action, ctx string) {
	t.Helper()
	lastCopy, firstDelete := -1, len(acts)
	for i, ac := range acts {
		switch ac.Kind {
		case CopyAToB, CopyBToA:
			lastCopy = i
		case DeleteA, DeleteB:
			if i < firstDelete {
				firstDelete = i
			}
		}
	}
	if lastCopy > firstDelete {
		t.Fatalf("%s: se borra antes de terminar de copiar: %q", ctx, sigs(acts))
	}

	for i, ac := range acts {
		for j, other := range acts {
			if i == j || !strings.HasPrefix(other.Path, ac.Path+"/") {
				continue
			}
			switch {
			case (ac.Kind == MakeDirA || ac.Kind == MakeDirB) && destSide(other.Kind) == destSide(ac.Kind) && j < i:
				t.Fatalf("%s: %s %s va antes de crear su carpeta: %q", ctx, other.Kind, other.Path, sigs(acts))
			case (ac.Kind == DeleteA || ac.Kind == DeleteB) && other.Kind == ac.Kind && j > i:
				t.Fatalf("%s: se borra la carpeta %s antes que %s: %q", ctx, ac.Path, other.Path, sigs(acts))
			}
		}
	}
}

// Con cualquier política de conflictos, ejecutar el plan deja los dos lados
// iguales, y volver a planificar no encuentra nada más que hacer. Con «conservar
// ambas», además, ningún contenido escrito por un usuario se pierde.
func TestTwoWayConvergesAndKeepsEveryEdit(t *testing.T) {
	policies := []struct {
		name string
		p    ConflictPolicy
	}{{"KeepBoth", KeepBoth}, {"Newer", Newer}, {"PreferA", PreferA}, {"PreferB", PreferB}}

	for _, pol := range policies {
		t.Run(pol.name, func(t *testing.T) {
			rng := rand.New(rand.NewSource(42))
			for i := 0; i < 600; i++ {
				initial := initialTree()
				a, b := cloneTree(initial), cloneTree(initial)
				mutate(rng, a)
				mutate(rng, b)
				base := buildBase(initial, initial)
				opts := Options{Mode: TwoWay, Conflict: pol.p, Now: t0}

				startA, startB := dump(a), dump(b)
				fresh := freshContent(a, b, base)
				ctx := fmt.Sprintf("iteración %d\n  A: %s\n  B: %s", i, startA, startB)

				acts, err := Plan(a, b, base, opts)
				if err != nil {
					t.Fatal(err)
				}
				checkOrder(t, acts, ctx)
				applyAll(t, a, b, acts, ctx)

				if !sameTrees(a, b) {
					t.Fatalf("%s\n  acciones: %q\n  final A: %s\n  final B: %s", ctx, sigs(acts), dump(a), dump(b))
				}

				again, err := Plan(a, b, buildBase(a, b), opts)
				if err != nil {
					t.Fatal(err)
				}
				for _, ac := range again {
					if ac.Kind.IsIO() || ac.Kind == Conflict {
						t.Fatalf("%s\n  acciones: %q\n  la segunda pasada aún tiene trabajo: %q", ctx, sigs(acts), sigs(again))
					}
				}

				if pol.p == KeepBoth {
					present := map[ident]bool{}
					for _, m := range []map[string]Entry{a, b} {
						for _, e := range m {
							if !e.IsDir {
								present[ident{e.Size, e.ModTime.UnixNano()}] = true
							}
						}
					}
					for id, where := range fresh {
						if !present[id] {
							t.Fatalf("%s\n  acciones: %q\n  se perdió el contenido nuevo de %s", ctx, sigs(acts), where)
						}
					}
				}
			}
		})
	}
}
