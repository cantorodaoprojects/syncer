package ignore

import (
	"runtime"
	"testing"
)

func TestMatch(t *testing.T) {
	m, err := New([]string{"*.tmp", "~$*", "node_modules/", "/build", "docs/*.bak", "Thumbs.db"})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{"a.tmp", false, true},
		{"sub/deep/a.tmp", false, true},
		{"a.txt", false, false},
		{"~$informe.docx", false, true},
		{"sub/~$informe.docx", false, true},
		{"node_modules", true, true},
		{"node_modules", false, false}, // un archivo con ese nombre no cuenta
		{"x/node_modules", true, true},
		{"build", true, true},
		{"x/build", true, false}, // "/build" solo vale en la raíz
		{"docs/a.bak", false, true},
		{"otra/docs/a.bak", false, false},
		{"Thumbs.db", false, true},
		{"fotos/Thumbs.db", false, true},
	}
	for _, c := range cases {
		if got := m.Match(c.rel, c.isDir); got != c.want {
			t.Errorf("Match(%q, dir=%v) = %v, quería %v", c.rel, c.isDir, got, c.want)
		}
	}

	if runtime.GOOS == "windows" {
		if !m.Match("THUMBS.DB", false) {
			t.Error("en Windows debería ignorar mayúsculas y minúsculas")
		}
	}
}

func TestNilMatcherIgnoresNothing(t *testing.T) {
	var m *Matcher
	if m.Match("cualquier/cosa", false) {
		t.Error("un Matcher nil no debe ignorar nada")
	}
}

func TestValidate(t *testing.T) {
	if err := Validate(nil); err != nil {
		t.Errorf("lista vacía debería ser válida: %v", err)
	}
	if err := Validate([]string{"*.tmp", "docs/"}); err != nil {
		t.Errorf("patrones correctos rechazados: %v", err)
	}
	for _, bad := range []string{"[", "", "   ", "/", `docs\*.bak`} {
		if err := Validate([]string{bad}); err == nil {
			t.Errorf("el patrón %q debería rechazarse", bad)
		}
	}
}
