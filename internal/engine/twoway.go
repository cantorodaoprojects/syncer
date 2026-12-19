package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"syncer/internal/config"
	"syncer/internal/mirror"
	"syncer/internal/planner"
	"syncer/internal/state"
	"syncer/internal/store"
)

func modeOf(p config.Pair) planner.Mode {
	switch p.EffectiveMode() {
	case config.ModeTwoWay:
		return planner.TwoWay
	case config.ModeMirror:
		return planner.Mirror
	}
	return planner.Copy
}

func conflictPolicy(s string) planner.ConflictPolicy {
	switch s {
	case config.ConflictAsk:
		return planner.Ask
	case config.ConflictNewer:
		return planner.Newer
	case config.ConflictPreferA:
		return planner.PreferA
	case config.ConflictPreferB:
		return planner.PreferB
	}
	return planner.KeepBoth
}

// syncTwoWay hace una pasada bidireccional: compara los dos lados con la base de la
// última vez, ejecuta el plan del planificador y actualiza la base.
//
// Seguridad: si una de las carpetas desaparece (un disco desconectado, por ejemplo)
// NO se recrea ni se actúa: parecería que se ha borrado todo y se borraría el otro lado.
func (j Job) syncTwoWay(ctx context.Context, dryRun bool, logf Logf) (int, error) {
	if j.db == nil || j.ID == "" {
		return 0, errors.New("el modo bidireccional necesita la base de datos de estado, y no está disponible")
	}
	old, err := j.db.ListBase(ctx, j.ID)
	if err != nil {
		return 0, fmt.Errorf("leyendo el estado guardado: %w", err)
	}

	if len(old) == 0 && !dryRun { // primera sincronización: se crea el destino si falta
		if err := j.dstStore.EnsureRoot(ctx); err != nil {
			return 0, err
		}
	}
	a, err := j.srcStore.List(ctx, j.ignore.Match)
	if err != nil {
		return 0, fmt.Errorf("escaneando el origen: %w", err)
	}
	b, err := j.dstStore.List(ctx, j.ignore.Match)
	if err != nil {
		if !(dryRun && len(old) == 0 && errors.Is(err, fs.ErrNotExist)) {
			return 0, fmt.Errorf("escaneando el destino: %w", err)
		}
		b = map[string]store.Entry{}
	}

	acts, err := planner.Plan(a, b, plannerBase(old), planner.Options{
		Mode:        planner.TwoWay,
		Conflict:    j.conflict,
		Now:         time.Now(),
		LabelA:      "origen",
		LabelB:      "destino",
		SameContent: func(p string) (bool, error) { return sameContent(ctx, j.srcStore, j.dstStore, p) },
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, ac := range acts {
		if ac.Kind.IsIO() {
			n++
		}
	}

	if dryRun {
		for _, ac := range acts {
			if ac.Kind != planner.RecordBase && ac.Kind != planner.ForgetBase {
				logf("%s %s", ac.Kind, ac.Path)
			}
		}
		return n, nil
	}
	if len(acts) == 0 {
		return 0, nil
	}
	defer j.maybePurge(ctx, logf)

	failed := map[string]bool{}
	var errs []error
	opts := mirror.Options{Trash: j.trashOn}
	apply := func(src, dst store.Store, kind mirror.Kind, path, tag string) {
		res := mirror.Apply(ctx, src, dst, []mirror.Action{{Kind: kind, Path: path}}, opts,
			func(format string, args ...any) { logf("[%s] "+format, append([]any{tag}, args...)...) })
		if len(res.Errors) > 0 {
			errs = append(errs, res.Errors...)
			failed[path] = true
		}
	}
	rename := func(s store.Store, ac planner.Action, tag string) {
		if err := s.Move(ctx, ac.Path, ac.NewPath); err != nil {
			logf("ERROR [%s] RENAME %s: %v", tag, ac.Path, err)
			errs = append(errs, fmt.Errorf("RENAME %s: %w", ac.Path, err))
			failed[ac.Path], failed[ac.NewPath] = true, true
			return
		}
		logf("[%s] RENAME %s → %s", tag, ac.Path, ac.NewPath)
	}

	for _, ac := range acts {
		if ctx.Err() != nil {
			break
		}
		switch ac.Kind {
		case planner.MakeDirA:
			apply(j.dstStore, j.srcStore, mirror.MakeDir, ac.Path, "origen")
		case planner.MakeDirB:
			apply(j.srcStore, j.dstStore, mirror.MakeDir, ac.Path, "destino")
		case planner.CopyAToB:
			apply(j.srcStore, j.dstStore, mirror.CopyFile, ac.Path, "origen→destino")
		case planner.CopyBToA:
			apply(j.dstStore, j.srcStore, mirror.CopyFile, ac.Path, "destino→origen")
		case planner.DeleteA:
			apply(j.dstStore, j.srcStore, mirror.Delete, ac.Path, "origen")
		case planner.DeleteB:
			apply(j.srcStore, j.dstStore, mirror.Delete, ac.Path, "destino")
		case planner.RenameA:
			rename(j.srcStore, ac, "origen")
		case planner.RenameB:
			rename(j.dstStore, ac, "destino")
		case planner.Conflict:
			logf("CONFLICTO %s: %s", ac.Path, ac.Reason)
			failed[ac.Path] = true
		}
	}

	if err := ctx.Err(); err != nil {
		logf("Sincronización interrumpida")
		return n, err // sin tocar la base: la próxima pasada lo resuelve igual
	}
	if err := j.updateBase(ctx, old, failed); err != nil {
		errs = append(errs, fmt.Errorf("guardando el estado: %w", err))
	}
	logf("Hecho: %d acciones, %d errores", n, len(errs))
	if len(errs) > 0 {
		return n, fmt.Errorf("%d acciones han fallado", len(errs))
	}
	return n, nil
}

// updateBase vuelve a mirar los dos lados y anota en la base lo que ha quedado
// igual en ambos (salvo lo que ha fallado o está en conflicto), y quita lo que ya
// no existe en ninguno.
func (j Job) updateBase(ctx context.Context, old map[string]state.Record, failed map[string]bool) error {
	a, err := j.srcStore.List(ctx, j.ignore.Match)
	if err != nil {
		return err
	}
	b, err := j.dstStore.List(ctx, j.ignore.Match)
	if err != nil {
		return err
	}

	now := time.Now()
	var puts []state.Record
	for p, ea := range a {
		eb, ok := b[p]
		if !ok || failed[p] || ea.IsDir != eb.IsDir {
			continue
		}
		if !ea.IsDir && !(ea.Size == eb.Size && absDuration(ea.ModTime.Sub(eb.ModTime)) <= 2*time.Second) {
			continue
		}
		rec := state.Record{Path: p, IsDir: ea.IsDir, A: sideOf(ea), B: sideOf(eb), SyncedAt: now}
		if prev, ok := old[p]; ok && sameRecord(prev, rec) {
			continue
		}
		puts = append(puts, rec)
	}
	var dels []string
	for p := range old {
		_, inA := a[p]
		_, inB := b[p]
		if !inA && !inB && !failed[p] {
			dels = append(dels, p)
		}
	}
	if err := j.db.PutBase(ctx, j.ID, puts); err != nil {
		return err
	}
	return j.db.DeleteBase(ctx, j.ID, dels)
}

func plannerBase(old map[string]state.Record) map[string]planner.BaseEntry {
	out := make(map[string]planner.BaseEntry, len(old))
	for p, r := range old {
		out[p] = planner.BaseEntry{
			IsDir: r.IsDir,
			A:     planner.Side{Size: r.A.Size, ModTime: r.A.MTime, Version: r.A.Version},
			B:     planner.Side{Size: r.B.Size, ModTime: r.B.MTime, Version: r.B.Version},
		}
	}
	return out
}

func sideOf(e store.Entry) state.Side {
	if e.IsDir {
		return state.Side{}
	}
	return state.Side{Size: e.Size, MTime: e.ModTime, Version: e.Version}
}

func sameRecord(a, b state.Record) bool {
	side := func(x, y state.Side) bool {
		return x.Size == y.Size && x.MTime.Equal(y.MTime) && x.Version == y.Version
	}
	return a.IsDir == b.IsDir && side(a.A, b.A) && side(a.B, b.B)
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// sameContent compara el contenido de un archivo en los dos almacenes por su SHA-256.
func sameContent(ctx context.Context, a, b store.Store, p string) (bool, error) {
	ha, err := contentHash(ctx, a, p)
	if err != nil {
		return false, err
	}
	hb, err := contentHash(ctx, b, p)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ha, hb), nil
}

func contentHash(ctx context.Context, s store.Store, p string) ([]byte, error) {
	rc, _, err := s.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
