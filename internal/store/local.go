package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"syncer/internal/filecopy"
	"syncer/internal/scan"
)

// Local es un Store sobre una carpeta del sistema de archivos.
type Local struct {
	root string
}

var _ Store = (*Local)(nil)

// NewLocal crea un almacén local cuya raíz es la carpeta root.
func NewLocal(root string) *Local {
	return &Local{root: root}
}

func (l *Local) Name() string { return l.root }

func (l *Local) Capabilities() Capabilities {
	return Capabilities{PreservesModTime: true, AtomicPut: true}
}

func (l *Local) EnsureRoot(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.MkdirAll(l.root, 0o755)
}

func (l *Local) List(ctx context.Context, ignore IgnoreFunc) (map[string]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return scan.DirWithIgnore(l.root, ignore)
}

func (l *Local) Open(ctx context.Context, p string) (io.ReadCloser, Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, Entry{}, err
	}
	abs, err := l.abs(p)
	if err != nil {
		return nil, Entry{}, err
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, Entry{}, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, Entry{}, err
	}
	if info.IsDir() {
		f.Close()
		return nil, Entry{}, fmt.Errorf("%q es una carpeta, no un archivo", p)
	}
	return f, entryFromInfo(info), nil
}

func (l *Local) Put(ctx context.Context, p string, r io.Reader, meta Entry) (Entry, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	abs, err := l.abs(p)
	if err != nil {
		return Entry{}, err
	}
	if err := filecopy.WriteAtomic(abs, &ctxReader{ctx: ctx, r: r}, meta.ModTime, meta.Mode); err != nil {
		return Entry{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Entry{}, err
	}
	return entryFromInfo(info), nil
}

func (l *Local) Mkdir(ctx context.Context, p string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	abs, err := l.abs(p)
	if err != nil {
		return err
	}
	return os.MkdirAll(abs, 0o755)
}

func (l *Local) Delete(ctx context.Context, p string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	abs, err := l.abs(p)
	if err != nil {
		return err
	}
	if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// abs convierte una ruta relativa del almacén en una ruta del sistema,
// rechazando cualquiera que pueda salirse de la raíz.
func (l *Local) abs(p string) (string, error) {
	winBad := filepath.Separator == '\\' && strings.ContainsAny(p, `\:`)
	if p == "." || !fs.ValidPath(p) || winBad {
		return "", fmt.Errorf("ruta no válida en el almacén: %q", p)
	}
	return filepath.Join(l.root, filepath.FromSlash(p)), nil
}

func entryFromInfo(info fs.FileInfo) Entry {
	return Entry{
		Size:    info.Size(),
		ModTime: info.ModTime(),
		IsDir:   info.IsDir(),
		Mode:    info.Mode().Perm(),
	}
}

// ctxReader hace que una lectura larga se interrumpa al cancelarse el contexto.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
