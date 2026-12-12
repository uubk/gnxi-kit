package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
)

// Keys of a Secret of the type kubernetes.io/tls, and the names of the
// files of a directory that holds the same.
const (
	TLSCertKey = "tls.crt"
	TLSKeyKey  = "tls.key"
	CAKey      = "ca.crt"
)

// tlsType is the type of a Secret that holds a certificate and its key.
const tlsType = "kubernetes.io/tls"

// TLS is where a gateway's TLS is kept: its certificate chain, the key of
// the certificate, and the CAs that verify client certificates, each PEM.
type TLS struct {
	Cert, Key, ClientCA Value
}

// OpenTLS opens the TLS at location: a directory, created when missing, or
// a Secret, created as one of the type kubernetes.io/tls.
func OpenTLS(location string) (TLS, error) {
	return tlsAt(Open(location, true))
}

// OpenExistingTLS is like OpenTLS but requires a local directory to exist.
func OpenExistingTLS(location string) (TLS, error) {
	return tlsAt(OpenExisting(location, true))
}

func tlsAt(s Store, err error) (TLS, error) {
	if err != nil {
		return TLS{}, err
	}
	if k, ok := s.(*kubernetes); ok {
		k.secretType = tlsType
	}
	return TLS{Cert: Value{s, TLSCertKey}, Key: Value{s, TLSKeyKey}, ClientCA: Value{s, CAKey}}, nil
}

// Load reads what the location holds: the certificate and its key, nil
// both where neither is there, and the client CAs, nil where they are not.
func (t TLS) Load(ctx context.Context) (cert, key, clientCA []byte, err error) {
	load := func(v Value) ([]byte, error) {
		raw, err := v.Load(ctx)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return raw, err
	}
	if cert, err = load(t.Cert); err != nil {
		return nil, nil, nil, err
	}
	if key, err = load(t.Key); err != nil {
		return nil, nil, nil, err
	}
	if (cert == nil) != (key == nil) {
		return nil, nil, nil, fmt.Errorf("%s and %s go together: %v holds one of them", TLSCertKey, TLSKeyKey, t.Cert.Store)
	}
	if clientCA, err = load(t.ClientCA); err != nil {
		return nil, nil, nil, err
	}
	return cert, key, clientCA, nil
}

// Save writes the values given, nil for one left as it is, in one Save.
func (t TLS) Save(ctx context.Context, cert, key, clientCA []byte) error {
	values := map[string][]byte{}
	for _, x := range []struct {
		v     Value
		value []byte
	}{{t.Cert, cert}, {t.Key, key}, {t.ClientCA, clientCA}} {
		if x.value != nil {
			values[x.v.Name] = x.value
		}
	}
	if len(values) == 0 {
		return nil
	}
	return t.Cert.Store.Save(ctx, values)
}
