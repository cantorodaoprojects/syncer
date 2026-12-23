package state

import (
	"testing"
	"time"
)

func TestConflictsRoundTripReplaceAndDelete(t *testing.T) {
	db, _ := openTemp(t)

	if v := version(t, db.sql); v != len(migrations) || len(migrations) < 2 {
		t.Fatalf("versión del esquema = %d, migraciones = %d", v, len(migrations))
	}

	first := []Conflict{
		{Path: "b.txt", Kind: ConflictContent, Reason: "los dos lados han cambiado", AInfo: "5 B", BInfo: "7 B"},
		{Path: "a.txt", Kind: ConflictType, Reason: "archivo y carpeta"},
	}
	if err := db.SetConflicts(bg, "p1", first); err != nil {
		t.Fatal(err)
	}
	got, err := db.ListConflicts(bg, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Path != "a.txt" || got[1].Path != "b.txt" || got[1].AInfo != "5 B" || got[0].Kind != ConflictType {
		t.Fatalf("lista inesperada: %+v", got)
	}
	if got[0].DetectedAt.IsZero() || time.Since(got[0].DetectedAt) > time.Minute {
		t.Errorf("la fecha de detección debería ser reciente: %v", got[0].DetectedAt)
	}

	// Sustituir: b.txt sigue (con datos nuevos y su fecha original), a.txt desaparece, c.txt es nuevo.
	if _, err := db.sql.Exec("UPDATE conflict SET detected_at = 1000 WHERE path = 'b.txt'"); err != nil {
		t.Fatal(err)
	}
	second := []Conflict{
		{Path: "b.txt", Kind: ConflictContent, Reason: "otra vez", BInfo: "9 B"},
		{Path: "c.txt", Kind: ConflictContent},
	}
	if err := db.SetConflicts(bg, "p1", second); err != nil {
		t.Fatal(err)
	}
	got, _ = db.ListConflicts(bg, "p1")
	if len(got) != 2 || got[0].Path != "b.txt" || got[1].Path != "c.txt" {
		t.Fatalf("tras sustituir: %+v", got)
	}
	if got[0].BInfo != "9 B" || got[0].DetectedAt.Unix() != 1000 {
		t.Errorf("b.txt debería actualizarse conservando cuándo se detectó: %+v", got[0])
	}

	// Otro par no se mezcla.
	if err := db.SetConflicts(bg, "p2", []Conflict{{Path: "x"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteConflict(bg, "p1", "c.txt"); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ListConflicts(bg, "p1"); len(got) != 1 {
		t.Errorf("p1 debería tener 1 conflicto: %+v", got)
	}
	if got, _ := db.ListConflicts(bg, "p2"); len(got) != 1 {
		t.Errorf("p2 no debería haber cambiado: %+v", got)
	}

	// Lista vacía: se borran todos los del par.
	if err := db.SetConflicts(bg, "p1", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ListConflicts(bg, "p1"); len(got) != 0 {
		t.Errorf("p1 debería quedar vacío: %+v", got)
	}

	// PrunePairs también limpia los conflictos.
	if _, err := db.PrunePairs(bg, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ListConflicts(bg, "p2"); len(got) != 0 {
		t.Errorf("tras PrunePairs no debería quedar nada: %+v", got)
	}
}
