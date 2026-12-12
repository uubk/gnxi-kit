// Package store keeps named values a gateway changes at run time: the
// files of a directory, or the keys of a Kubernetes ConfigMap or Secret
// that the gateway reads and writes through the API server of its cluster.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// Store keeps named values. A value is replaced whole.
type Store interface {
	// Load returns the value of the name, an error that is fs.ErrNotExist
	// when there is none.
	Load(ctx context.Context, name string) ([]byte, error)
	// Save writes the values by their names together, and removes those
	// whose value is nil: those of a Kubernetes object in one change of
	// it; files each whole, renamed into place one after another once all
	// are written.
	Save(ctx context.Context, values map[string][]byte) error
	// Shared tells whether others than the gateway's owner can read the
	// value of the name.
	Shared(ctx context.Context, name string) (bool, error)
}

// Prefixes of a location that names a Kubernetes object.
const (
	ConfigMapPrefix = "configmap:"
	SecretPrefix    = "secret:"
)

// Usage describes a location for the help of a flag: local, as "a
// directory" or "a file", or an object of the cluster.
func Usage(local string) string {
	return local + ", or " + ConfigMapPrefix + "[<namespace>/]<name> or " + SecretPrefix + "[<namespace>/]<name> " +
		"for an object of the gateway's Kubernetes cluster, which the gateway creates when missing and reads and changes " +
		"through the API server as the service account of its pod; without a namespace it is the pod's own"
}

// Open opens the store at location: a ConfigMap or a Secret by the prefix
// of its name, else a directory, created when missing. secrets refuses a
// ConfigMap, which any reader of the namespace's ConfigMaps reads.
func Open(location string, secrets bool) (Store, error) {
	return open(location, secrets, newDir)
}

// OpenExisting is like Open but requires a local directory to exist.
// Kubernetes objects are still looked up on use.
func OpenExisting(location string, secrets bool) (Store, error) {
	return open(location, secrets, existingDir)
}

func open(location string, secrets bool, openDir func(string) (Dir, error)) (Store, error) {
	if s, ok, err := object(location, secrets); ok {
		return s, err
	}
	if location == "" {
		return nil, errors.New("no directory")
	}
	return openDir(location)
}

// Secret reads the value of the name as a secret of one line: its last
// line break is not part of it, and an empty one is refused.
func Secret(ctx context.Context, s Store, name string) (string, error) {
	raw, err := s.Load(ctx, name)
	if err != nil {
		return "", fmt.Errorf("the secret %s: %w", name, err)
	}
	v := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if v == "" {
		return "", fmt.Errorf("the secret %s is empty", name)
	}
	return v, nil
}

// Value is the value of one name of a store.
type Value struct {
	Store Store
	Name  string
}

func (v Value) Load(ctx context.Context) ([]byte, error) { return v.Store.Load(ctx, v.Name) }

func (v Value) Save(ctx context.Context, value []byte) error {
	return v.Store.Save(ctx, map[string][]byte{v.Name: value})
}

// OpenFile opens one value at location: a file, whose directory is the
// store and whose name the value's, or a ConfigMap or a Secret, whose key
// key holds it.
func OpenFile(location, key string, secrets bool) (Value, error) {
	if s, ok, err := object(location, secrets); ok {
		return Value{s, key}, err
	}
	if location == "" {
		return Value{}, errors.New("no file")
	}
	return File(location), nil
}

// File is the value of the file at path.
func File(path string) Value { return Value{Dir(filepath.Dir(path)), filepath.Base(path)} }

func (v Value) String() string {
	if d, ok := v.Store.(Dir); ok {
		return d.path(v.Name)
	}
	return fmt.Sprintf("%v, key %s", v.Store, v.Name)
}

// object opens the Kubernetes object location names, and tells whether it
// names one.
func object(location string, holdsSecrets bool) (Store, bool, error) {
	var r resource
	switch {
	case strings.HasPrefix(location, ConfigMapPrefix):
		if holdsSecrets {
			return nil, true, fmt.Errorf("%s holds secrets, which a ConfigMap does not keep: name a Secret, %s<name>", location, SecretPrefix)
		}
		r = configMaps
	case strings.HasPrefix(location, SecretPrefix):
		r = secretObjects
	default:
		return nil, false, nil
	}
	s, err := inCluster(r, strings.TrimPrefix(location, r.prefix))
	if err != nil {
		return nil, true, fmt.Errorf("%s: %w", location, err)
	}
	return s, true, nil
}

// LoadJSON reads the value of the name into v, and tells whether it
// exists.
func LoadJSON(ctx context.Context, s Store, name string, v any) (bool, error) {
	raw, err := s.Load(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, fmt.Errorf("%s: %w", name, err)
	}
	return true, nil
}

// SaveJSON writes v as the value of the name.
func SaveJSON(ctx context.Context, s Store, name string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return s.Save(ctx, map[string][]byte{name: append(raw, '\n')})
}
