package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"maps"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Password is a salted verifier bound to a bootstrap password line. Changing
// the bootstrap secret invalidates the rotation; roles and expiry always come from the line.
type Password struct {
	Salt              [16]byte
	Binding, Verifier [32]byte
}

func (p Password) binding(e entry) [32]byte  { return sha256.Sum256(append(p.Salt[:], e.digest[:]...)) }
func (p Password) matchesEntry(e entry) bool { return p.Binding == p.binding(e) }
func (p Password) derive(secret string) []byte {
	key, err := pbkdf2.Key(sha256.New, secret, p.Salt[:], 600000, 32)
	if err != nil {
		panic(err)
	}
	return key
}
func (p Password) check(secret string) bool {
	return subtle.ConstantTimeCompare(p.Verifier[:], p.derive(secret)) == 1
}

// PreparePassword builds a verifier for an existing password account without changing it.
func (s *Store) PreparePassword(name, secret string) (Password, error) {
	var p Password
	for _, e := range *s.entries.Load() {
		if e.kind == kindPassword && e.name == name {
			rand.Read(p.Salt[:])
			p.Binding = p.binding(e)
			copy(p.Verifier[:], p.derive(secret))
			return p, nil
		}
	}
	return p, status.Error(codes.NotFound, "no such gateway password account")
}

// SetPasswords installs a snapshot of the rotated verifiers.
func (s *Store) SetPasswords(passwords map[string]Password) {
	snap := maps.Clone(passwords)
	s.rotated.Store(&snap)
}
