package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Dir keeps each value in a file of the directory, readable by its owner
// alone unless the file was readable by others before. A file is written
// whole and renamed into place, so that a crash leaves the old or the new
// one; a file named by a link is written where the link points.
type Dir string

func newDir(dir string) (Dir, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return Dir(dir), nil
}

func existingDir(dir string) (Dir, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return Dir(dir), nil
}

func (d Dir) path(name string) string { return filepath.Join(string(d), name) }

func (d Dir) Load(_ context.Context, name string) ([]byte, error) {
	return os.ReadFile(d.path(name))
}

func (d Dir) Shared(_ context.Context, name string) (bool, error) {
	info, err := os.Stat(d.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().Perm()&0o077 != 0, nil
}

// Save writes every file before it renames the first into place, which
// narrows the time in which a crash leaves some of them old.
func (d Dir) Save(_ context.Context, values map[string][]byte) error {
	type written struct{ tmp, path string }
	var ready []written
	defer func() {
		for _, w := range ready {
			os.Remove(w.tmp)
		}
	}()
	var removed []string
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if values[name] == nil {
			removed = append(removed, d.path(name))
			continue
		}
		path, tmp, err := d.write(name, values[name])
		if err != nil {
			return err
		}
		ready = append(ready, written{tmp, path})
	}
	dirs := map[string]bool{}
	for _, path := range removed {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		dirs[filepath.Dir(path)] = true
	}
	for _, w := range ready {
		if err := os.Rename(w.tmp, w.path); err != nil {
			return err
		}
		dirs[filepath.Dir(w.path)] = true
	}
	// A rename lasts once its directory is on disk.
	for dir := range dirs {
		f, err := os.Open(dir)
		if err != nil {
			return err
		}
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
	}
	return nil
}

// write writes value to a new file beside the file of the name, with the
// mode of that file, and returns the path of each.
func (d Dir) write(name string, value []byte) (path, tmp string, err error) {
	path = d.path(name)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", "", err
	}
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return "", "", err
	}
	_, err = f.Write(value)
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		os.Remove(f.Name())
		return "", "", fmt.Errorf("%s: %w", path, err)
	}
	return path, f.Name(), nil
}
