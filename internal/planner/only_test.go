package planner

import "testing"

func TestOnlyLimitsThePlanToOnePath(t *testing.T) {
	a := map[string]Entry{"x.txt": file(6, t1), "y.txt": file(6, t1), "x (conflicto 2026-12-16 origen).txt": file(1, t0)}
	b := map[string]Entry{"x.txt": file(7, t2), "y.txt": file(9, t2)}
	opts := Options{Mode: TwoWay, Conflict: KeepBoth, Now: t0, LabelA: "origen", LabelB: "destino", Only: "x.txt"}

	got := mustPlan(t, a, b, nil, opts)

	// Solo x.txt (y.txt, que también difiere, no aparece) y el nombre de la copia
	// evita el que ya existe.
	want := []string{
		"RENAME A x.txt → x (conflicto 2026-12-16 origen 2).txt",
		"COPY A→B x (conflicto 2026-12-16 origen 2).txt",
		"COPY B→A x.txt",
	}
	check(t, got, want)
}
