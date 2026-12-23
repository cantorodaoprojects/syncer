// Package state guarda en una base de datos SQLite local lo que syncer necesita
// recordar entre ejecuciones:
//
//   - base: cómo estaba cada archivo de un par tras la última sincronización
//     correcta (la «base» de la comparación a tres bandas del modo bidireccional);
//   - pair_run: el resultado de la última pasada de cada par.
//
// Los pares se identifican por su ID estable (config.Pair.ID), no por su nombre,
// para que renombrar un par no haga perder su estado.
//
// El controlador es modernc.org/sqlite: SQLite escrito en Go, sin CGO, así que
// compila en Windows sin necesidad de un compilador de C.
package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registra el controlador "sqlite"
)

// ErrTooNew indica que la base de datos la creó una versión más nueva del programa.
var ErrTooNew = errors.New("la base de datos es de una versión más nueva que este programa")

// ErrCorrupt indica que la comprobación de integridad ha encontrado daños.
var ErrCorrupt = errors.New("la base de datos está dañada")

// maxCheckSize es el tamaño a partir del cual se omite la comprobación de
// integridad al abrir, para no retrasar el arranque con bases enormes.
const maxCheckSize = 256 << 20

// migrations son los pasos de esquema, en orden. La versión de la base de datos
// (PRAGMA user_version) es cuántos se han aplicado. Nunca se editan los que ya
// existen: los cambios son pasos nuevos al final.
var migrations = [][]string{
	{ // 1: estado por archivo y resultado de la última pasada de cada par
		`CREATE TABLE base (
			pair       TEXT    NOT NULL,
			path       TEXT    NOT NULL,
			is_dir     INTEGER NOT NULL,
			a_size     INTEGER NOT NULL DEFAULT 0,
			a_mtime_ns INTEGER NOT NULL DEFAULT 0,
			a_version  TEXT    NOT NULL DEFAULT '',
			a_hash     TEXT    NOT NULL DEFAULT '',
			b_size     INTEGER NOT NULL DEFAULT 0,
			b_mtime_ns INTEGER NOT NULL DEFAULT 0,
			b_version  TEXT    NOT NULL DEFAULT '',
			b_hash     TEXT    NOT NULL DEFAULT '',
			synced_at  INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (pair, path)
		) WITHOUT ROWID`,
		`CREATE TABLE pair_run (
			pair         TEXT    PRIMARY KEY,
			last_sync    INTEGER NOT NULL DEFAULT 0,
			last_actions INTEGER NOT NULL DEFAULT 0,
			last_error   TEXT    NOT NULL DEFAULT '',
			updated_at   INTEGER NOT NULL DEFAULT 0
		) WITHOUT ROWID`,
	},
	{ // 2: conflictos pendientes de resolver
		`CREATE TABLE conflict (
			pair        TEXT    NOT NULL,
			path        TEXT    NOT NULL,
			kind        TEXT    NOT NULL DEFAULT 'content',
			reason      TEXT    NOT NULL DEFAULT '',
			a_info      TEXT    NOT NULL DEFAULT '',
			b_info      TEXT    NOT NULL DEFAULT '',
			detected_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (pair, path)
		) WITHOUT ROWID`,
	},
}

// DB es la base de datos de estado. Es segura para usarla desde varias goroutines.
type DB struct {
	sql  *sql.DB
	path string
}

// DefaultPath es la ubicación estándar de la base de datos, propia de cada equipo:
// %LocalAppData%\syncer\state.db en Windows, ~/.local/state/syncer/state.db en Linux.
func DefaultPath() (string, error) {
	var dir string
	switch runtime.GOOS {
	case "windows":
		d, err := os.UserCacheDir() // %LocalAppData%
		if err != nil {
			return "", err
		}
		dir = d
	case "linux":
		if d := os.Getenv("XDG_STATE_HOME"); d != "" && filepath.IsAbs(d) {
			dir = d
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			dir = filepath.Join(home, ".local", "state")
		}
	default:
		d, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = d
	}
	return filepath.Join(dir, "syncer", "state.db"), nil
}

// Open abre (o crea) la base de datos y aplica las migraciones pendientes.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// Una sola conexión: los PRAGMA valen por conexión y las escrituras se
	// serializan sin errores de «database is locked».
	sqlDB.SetMaxOpenConns(1)

	ctx := context.Background()
	for _, p := range []string{"busy_timeout = 5000", "journal_mode = WAL", "synchronous = NORMAL"} {
		if err := pragma(ctx, sqlDB, p); err != nil {
			sqlDB.Close()
			return nil, fmt.Errorf("PRAGMA %s: %w", p, err)
		}
	}
	if err := migrate(ctx, sqlDB, migrations); err != nil {
		sqlDB.Close()
		return nil, err
	}
	if info, err := os.Stat(path); err == nil && info.Size() < maxCheckSize {
		if err := quickCheck(ctx, sqlDB); err != nil {
			sqlDB.Close()
			return nil, err
		}
	}
	return &DB{sql: sqlDB, path: path}, nil
}

// quickCheck recorre la estructura de la base de datos en busca de páginas
// dañadas (PRAGMA quick_check). Es rápida con bases pequeñas.
func quickCheck(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check(5)")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	defer rows.Close()

	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		if line != "ok" {
			problems = append(problems, line)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", ErrCorrupt, strings.Join(problems, "; "))
	}
	return nil
}

// OpenOrRecover es como Open, pero si el fichero está dañado lo aparta (con la
// extensión «.corrupta-FECHA») y crea uno nuevo: perder el estado solo obliga a
// volver a comparar las carpetas, y es mejor que no poder arrancar. Si la base
// es de una versión más nueva NO se toca (devuelve ErrTooNew). El segundo valor
// es la ruta a la que se apartó el fichero dañado, o "" si no hizo falta.
func OpenOrRecover(path string) (*DB, string, error) {
	db, err := Open(path)
	if err == nil {
		return db, "", nil
	}
	if errors.Is(err, ErrTooNew) {
		return nil, "", err
	}
	if _, statErr := os.Stat(path); statErr != nil {
		return nil, "", err // no hay fichero que apartar: el fallo es otro
	}

	aside := fmt.Sprintf("%s.corrupta-%s", path, time.Now().Format("20060102-150405"))
	if mvErr := os.Rename(path, aside); mvErr != nil {
		return nil, "", fmt.Errorf("%w (y no se pudo apartar el fichero: %v)", err, mvErr)
	}
	os.Remove(path + "-wal")
	os.Remove(path + "-shm")

	db, err2 := Open(path)
	if err2 != nil {
		return nil, "", err2
	}
	return db, aside, nil
}

// Close cierra la base de datos.
func (d *DB) Close() error { return d.sql.Close() }

// Path devuelve la ruta del fichero.
func (d *DB) Path() string { return d.path }

// pragma ejecuta un PRAGMA, devuelva o no una fila.
func pragma(ctx context.Context, db *sql.DB, stmt string) error {
	rows, err := db.QueryContext(ctx, "PRAGMA "+stmt)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

// migrate aplica los pasos que falten, cada uno en su propia transacción: si uno
// falla, no queda nada a medias.
func migrate(ctx context.Context, db *sql.DB, steps [][]string) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(steps) {
		return fmt.Errorf("%w (base: v%d, programa: v%d)", ErrTooNew, version, len(steps))
	}
	for i := version; i < len(steps); i++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, stmt := range steps[i] {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				tx.Rollback()
				return fmt.Errorf("migración %d: %w", i+1, err)
			}
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migración %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migración %d: %w", i+1, err)
		}
	}
	return nil
}

func (d *DB) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ---------------------------------------------------------------- base

// Side es cómo estaba un archivo en uno de los dos lados de un par.
type Side struct {
	Size    int64
	MTime   time.Time
	Version string // ETag u otro identificador de versión (almacenes remotos)
	Hash    string // huella del contenido, si se calculó
}

// Record es cómo estaba un archivo o carpeta en los dos lados tras la última
// sincronización correcta. A es el lado «origen» del par y B el «destino».
type Record struct {
	Path     string
	IsDir    bool
	A, B     Side
	SyncedAt time.Time
}

const upsertBase = `
INSERT INTO base (pair, path, is_dir, a_size, a_mtime_ns, a_version, a_hash,
                  b_size, b_mtime_ns, b_version, b_hash, synced_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (pair, path) DO UPDATE SET
  is_dir = excluded.is_dir,
  a_size = excluded.a_size, a_mtime_ns = excluded.a_mtime_ns,
  a_version = excluded.a_version, a_hash = excluded.a_hash,
  b_size = excluded.b_size, b_mtime_ns = excluded.b_mtime_ns,
  b_version = excluded.b_version, b_hash = excluded.b_hash,
  synced_at = excluded.synced_at`

// PutBase guarda (o actualiza) registros de la base de un par, todos o ninguno.
func (d *DB) PutBase(ctx context.Context, pair string, recs []Record) error {
	if len(recs) == 0 {
		return nil
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, upsertBase)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range recs {
			if _, err := stmt.ExecContext(ctx, pair, r.Path, boolInt(r.IsDir),
				r.A.Size, nanos(r.A.MTime), r.A.Version, r.A.Hash,
				r.B.Size, nanos(r.B.MTime), r.B.Version, r.B.Hash,
				nanos(r.SyncedAt)); err != nil {
				return fmt.Errorf("guardando %q: %w", r.Path, err)
			}
		}
		return nil
	})
}

// DeleteBase quita registros de la base de un par.
func (d *DB) DeleteBase(ctx context.Context, pair string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, "DELETE FROM base WHERE pair = ? AND path = ?")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, p := range paths {
			if _, err := stmt.ExecContext(ctx, pair, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClearBase vacía la base de un par.
func (d *DB) ClearBase(ctx context.Context, pair string) error {
	_, err := d.sql.ExecContext(ctx, "DELETE FROM base WHERE pair = ?", pair)
	return err
}

// ListBase devuelve la base completa de un par, indexada por ruta.
func (d *DB) ListBase(ctx context.Context, pair string) (map[string]Record, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT path, is_dir, a_size, a_mtime_ns, a_version, a_hash,
		       b_size, b_mtime_ns, b_version, b_hash, synced_at
		FROM base WHERE pair = ?`, pair)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]Record)
	for rows.Next() {
		var r Record
		var isDir int
		var aM, bM, synced int64
		if err := rows.Scan(&r.Path, &isDir,
			&r.A.Size, &aM, &r.A.Version, &r.A.Hash,
			&r.B.Size, &bM, &r.B.Version, &r.B.Hash, &synced); err != nil {
			return nil, err
		}
		r.IsDir = isDir != 0
		r.A.MTime, r.B.MTime, r.SyncedAt = fromNanos(aM), fromNanos(bM), fromNanos(synced)
		out[r.Path] = r
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- resultado de la última pasada

// Run es el resultado de la última pasada de sincronización de un par.
type Run struct {
	LastSync    time.Time // última comprobación correcta; cero = nunca
	LastActions int       // acciones realizadas en la última pasada
	LastError   string    // error de la última pasada; vacío si fue bien
}

// PutRun guarda el resultado de la última pasada de un par.
func (d *DB) PutRun(ctx context.Context, pair string, r Run) error {
	var lastSync int64
	if !r.LastSync.IsZero() {
		lastSync = r.LastSync.Unix()
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO pair_run (pair, last_sync, last_actions, last_error, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (pair) DO UPDATE SET
		  last_sync = excluded.last_sync, last_actions = excluded.last_actions,
		  last_error = excluded.last_error, updated_at = excluded.updated_at`,
		pair, lastSync, r.LastActions, r.LastError, time.Now().Unix())
	return err
}

// GetRun devuelve el resultado guardado de un par; el booleano dice si existía.
func (d *DB) GetRun(ctx context.Context, pair string) (Run, bool, error) {
	var r Run
	var lastSync int64
	err := d.sql.QueryRowContext(ctx,
		"SELECT last_sync, last_actions, last_error FROM pair_run WHERE pair = ?", pair).
		Scan(&lastSync, &r.LastActions, &r.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, nil
	}
	if err != nil {
		return Run{}, false, err
	}
	r.LastSync = fromUnix(lastSync)
	return r, true, nil
}

// ListRuns devuelve los resultados guardados de todos los pares, por ID.
func (d *DB) ListRuns(ctx context.Context) (map[string]Run, error) {
	rows, err := d.sql.QueryContext(ctx, "SELECT pair, last_sync, last_actions, last_error FROM pair_run")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]Run)
	for rows.Next() {
		var id string
		var r Run
		var lastSync int64
		if err := rows.Scan(&id, &lastSync, &r.LastActions, &r.LastError); err != nil {
			return nil, err
		}
		r.LastSync = fromUnix(lastSync)
		out[id] = r
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- mantenimiento

// PrunePairs borra todo el estado (base y resultados) de los pares que no estén
// en keep, y devuelve cuántas filas se borraron. Con keep vacío, borra todo.
func (d *DB) PrunePairs(ctx context.Context, keep []string) (int, error) {
	where := ""
	var args []any
	if len(keep) > 0 {
		where = " WHERE pair NOT IN (" + strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",") + ")"
		for _, k := range keep {
			args = append(args, k)
		}
	}

	total := 0
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{"base", "pair_run", "conflict"} {
			res, err := tx.ExecContext(ctx, "DELETE FROM "+table+where, args...)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			total += int(n)
		}
		return nil
	})
	return total, err
}

// ---------------------------------------------------------------- conversiones

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func fromNanos(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

func fromUnix(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return time.Unix(s, 0).UTC()
}

// ---------------------------------------------------------------- conflictos

// Tipos de conflicto.
const (
	ConflictContent = "content" // los dos lados han cambiado el mismo archivo
	ConflictType    = "type"    // es un archivo en un lado y una carpeta en el otro
)

// Conflict es un conflicto pendiente de resolver.
type Conflict struct {
	Path         string
	Kind         string // ConflictContent o ConflictType
	Reason       string
	AInfo, BInfo string // descripción legible de cada versión (tamaño y fecha)
	DetectedAt   time.Time
}

// SetConflicts deja como conflictos pendientes de un par exactamente los de la
// lista: añade los nuevos, actualiza los que siguen (conservando cuándo se
// detectaron) y borra los que ya no están.
func (d *DB) SetConflicts(ctx context.Context, pair string, list []Conflict) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if len(list) == 0 {
			_, err := tx.ExecContext(ctx, "DELETE FROM conflict WHERE pair = ?", pair)
			return err
		}
		args := []any{pair}
		for _, c := range list {
			args = append(args, c.Path)
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(list)), ",")
		if _, err := tx.ExecContext(ctx, "DELETE FROM conflict WHERE pair = ? AND path NOT IN ("+marks+")", args...); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO conflict (pair, path, kind, reason, a_info, b_info, detected_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (pair, path) DO UPDATE SET
			  kind = excluded.kind, reason = excluded.reason,
			  a_info = excluded.a_info, b_info = excluded.b_info`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		now := time.Now().Unix()
		for _, c := range list {
			if _, err := stmt.ExecContext(ctx, pair, c.Path, c.Kind, c.Reason, c.AInfo, c.BInfo, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListConflicts devuelve los conflictos pendientes de un par, ordenados por ruta.
func (d *DB) ListConflicts(ctx context.Context, pair string) ([]Conflict, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT path, kind, reason, a_info, b_info, detected_at
		FROM conflict WHERE pair = ? ORDER BY path`, pair)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Conflict
	for rows.Next() {
		var c Conflict
		var at int64
		if err := rows.Scan(&c.Path, &c.Kind, &c.Reason, &c.AInfo, &c.BInfo, &at); err != nil {
			return nil, err
		}
		c.DetectedAt = fromUnix(at)
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteConflict quita un conflicto (ya resuelto).
func (d *DB) DeleteConflict(ctx context.Context, pair, path string) error {
	_, err := d.sql.ExecContext(ctx, "DELETE FROM conflict WHERE pair = ? AND path = ?", pair, path)
	return err
}
