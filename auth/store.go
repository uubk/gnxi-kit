package auth

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/uubk/gnxi-kit/v2/store"
)

// Kinds of lines of a credentials file.
const (
	kindToken    = "token"
	kindPassword = "password"
	kindCert     = "cert"
)

const (
	// hashPrefix starts a secret given as the SHA-256 of its text, in hex.
	hashPrefix = "sha256:"
	// expiresPrefix starts the option that ends a line's validity.
	expiresPrefix = "expires="
	// targetsPrefix starts the option that limits a line to targets.
	targetsPrefix = "targets="
	comment       = "#"
)

// entry is a line of a credentials file.
type entry struct {
	kind, name string
	role       Role
	// digest is the SHA-256 of the secret of a token or password.
	digest [sha256.Size]byte
	// expires is when the line stops to count; zero for never.
	expires time.Time
	// targets are the patterns of the targets the line reaches; nil for
	// all.
	targets []string
	line    int
}

// Store is a credentials file, read again when it changes. Each line is
//
//	token    <name> <role> <secret> [expires=<RFC 3339 time>] [targets=<patterns>]
//	password <name> <role> <secret> [expires=<RFC 3339 time>] [targets=<patterns>]
//	cert     <name> <role> [expires=<RFC 3339 time>] [targets=<patterns>]
//
// in fields separated by blanks; an empty line and one that starts with #
// are skipped. A token line is a bearer token, a password line a user of
// that name, a cert line a client certificate that holds the name as its
// common name or as a DNS, e-mail or URI name. The role is read-only,
// read-write or admin, and holds on the targets that one of the patterns,
// separated by commas, matches: a name, or one that starts or ends in *,
// as the principals of an authorization policy. A secret holds no blank, and is given as its text or as
// "sha256:" and the SHA-256 of its text in hex. Names are unique within a
// kind, and tokens among themselves.
//
// Secrets are kept and compared as SHA-256 digests, in constant time, and
// appear in no error or log.
type Store struct {
	file store.Value
	log  *slog.Logger
	now  func() time.Time

	entries atomic.Pointer[[]entry]
	rotated atomic.Pointer[map[string]Password]
	// seen is the SHA-256 of the file as last read; owned by Watch.
	seen [sha256.Size]byte
}

// Load reads the credentials file. now gives the time expiry is told
// against.
func Load(ctx context.Context, file store.Value, log *slog.Logger, now func() time.Time) (*Store, error) {
	s := &Store{file: file, log: log, now: now}
	raw, err := file.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	}
	if err := s.read(raw); err != nil {
		return nil, err
	}
	if shared, err := file.Store.Shared(ctx, file.Name); err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	} else if shared {
		s.log.Warn("the credentials file can be read by others than its owner", "file", file.String())
	}
	return s, nil
}

// read replaces the entries with those of raw.
func (s *Store) read(raw []byte) error {
	var entries []entry
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, comment) {
			continue
		}
		e, err := parseEntry(strings.Fields(line))
		if err == nil {
			err = unique(entries, e)
		}
		if err != nil {
			return fmt.Errorf("credentials: %s, line %d: %w", s.file, n, err)
		}
		e.line = n
		entries = append(entries, e)
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("credentials: %s: %w", s.file, err)
	}
	s.entries.Store(&entries)
	s.seen = sha256.Sum256(raw)
	return nil
}

// parseEntry reads the fields of a line. Its errors hold no field: a
// secret may stand in the wrong one.
func parseEntry(fields []string) (entry, error) {
	e := entry{kind: fields[0]}
	secret := true
	switch e.kind {
	case kindToken, kindPassword:
	case kindCert:
		secret = false
	default:
		return e, fmt.Errorf("the first field is not %s, %s or %s", kindToken, kindPassword, kindCert)
	}
	want := 3
	if secret {
		want = 4
	}
	for n := len(fields); n > want; n = len(fields) {
		last := fields[n-1]
		if at, ok := strings.CutPrefix(last, expiresPrefix); ok && e.expires.IsZero() {
			t, err := time.Parse(time.RFC3339, at)
			if err != nil {
				return e, fmt.Errorf("%s is not followed by a time like 2027-01-31T00:00:00Z", expiresPrefix)
			}
			e.expires = t
		} else if list, ok := strings.CutPrefix(last, targetsPrefix); ok && e.targets == nil {
			e.targets = strings.Split(list, ",")
			if slices.Contains(e.targets, "") {
				return e, fmt.Errorf("%s is not followed by patterns separated by commas", targetsPrefix)
			}
			for _, p := range e.targets {
				// match would take any other as a name.
				if n := strings.Count(p, "*"); n > 1 || n == 1 && p != "*" && !strings.HasPrefix(p, "*") && !strings.HasSuffix(p, "*") {
					return e, fmt.Errorf("the pattern %s of %s has a * not at its start or end", p, targetsPrefix)
				}
			}
		} else {
			break
		}
		fields = fields[:n-1]
	}
	if len(fields) != want {
		return e, fmt.Errorf("a %s line has %d fields, and may end in %s<time> and %s<patterns>", e.kind, want, expiresPrefix, targetsPrefix)
	}
	e.name = fields[1]
	var err error
	if e.role, err = ParseRole(fields[2]); err != nil {
		return e, fmt.Errorf("the third field is no role: %w", err)
	}
	if !secret {
		return e, nil
	}
	// With the secret missing a trailing option must not become a credential.
	if strings.HasPrefix(fields[3], expiresPrefix) || strings.HasPrefix(fields[3], targetsPrefix) {
		return e, fmt.Errorf("the fourth field, the secret, is missing")
	}
	if hexed, ok := strings.CutPrefix(fields[3], hashPrefix); ok {
		sum, err := hex.DecodeString(hexed)
		if err != nil || len(sum) != sha256.Size {
			return e, fmt.Errorf("%s is not followed by %d hex digits", hashPrefix, 2*sha256.Size)
		}
		copy(e.digest[:], sum)
		return e, nil
	}
	e.digest = sha256.Sum256([]byte(fields[3]))
	return e, nil
}

// unique refuses a line whose name, or whose token, an earlier one holds.
func unique(entries []entry, e entry) error {
	for _, o := range entries {
		if o.kind != e.kind {
			continue
		}
		if o.name == e.name {
			return fmt.Errorf("line %d names the same %s", o.line, e.kind)
		}
		if e.kind == kindToken && o.digest == e.digest {
			return fmt.Errorf("line %d holds the same token", o.line)
		}
	}
	return nil
}

// Count is how many lines of each kind the file holds.
type Count struct{ Tokens, Passwords, Certificates int }

// Count counts the lines of the file as last read.
func (s *Store) Count() Count {
	var c Count
	for _, e := range *s.entries.Load() {
		switch e.kind {
		case kindToken:
			c.Tokens++
		case kindPassword:
			c.Passwords++
		default:
			c.Certificates++
		}
	}
	return c
}

// Watch reads the file again when what it holds changes, checked every
// interval until ctx is done. A file that cannot be read or
// has a line in error leaves the credentials as they are.
func (s *Store) Watch(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	failed := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		raw, err := s.file.Load(ctx)
		if err == nil && sha256.Sum256(raw) == s.seen {
			continue
		}
		if err == nil {
			err = s.read(raw)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if err.Error() != failed {
				failed = err.Error()
				s.log.Warn("the credentials file is not taken; the credentials read before stay", "error", err)
			}
			continue
		}
		failed = ""
		c := s.Count()
		s.log.Info("credentials read again", "file", s.file.String(), "tokens", c.Tokens, "passwords", c.Passwords, "certificates", c.Certificates)
	}
}

// identify finds the line of a kind that holds the secret, and for a
// password also the name, and completes id from it. Every line is compared,
// each in constant time.
func (s *Store) identify(id Identity, kind, name, secret string) (Identity, error) {
	digest := sha256.Sum256([]byte(secret))
	var found *entry
	for _, e := range *s.entries.Load() {
		if e.kind != kind || kind == kindPassword && e.name != name {
			continue
		}
		if kind == kindPassword {
			if rotated := s.rotated.Load(); rotated != nil {
				if p, ok := (*rotated)[name]; ok && p.matchesEntry(e) {
					if p.check(secret) {
						found = &e
					}
					continue
				}
			}
		}
		if subtle.ConstantTimeCompare(e.digest[:], digest[:]) == 1 {
			found = &e
		}
	}
	if found == nil {
		return id, errUnknown
	}
	return s.take(id, *found)
}

// Role is the role of the line of the name, of any kind, 0 for none or
// one that has expired.
func (s *Store) Role(name string) Role {
	e := s.active(name)
	return e.role
}

func (s *Store) active(name string) entry {
	for _, e := range *s.entries.Load() {
		if e.name == name && (e.expires.IsZero() || s.now().Before(e.expires)) {
			return e
		}
	}
	return entry{}
}

// named is the certificate line of a name.
func (s *Store) named(name string) (entry, bool) {
	for _, e := range *s.entries.Load() {
		if e.kind == kindCert && e.name == name {
			return e, true
		}
	}
	return entry{}, false
}

// take completes id from a line, unless the line has expired.
func (s *Store) take(id Identity, e entry) (Identity, error) {
	id.Name = e.name
	if !e.expires.IsZero() && !s.now().Before(e.expires) {
		return id, errExpired
	}
	id.Role, id.Targets = e.role, e.targets
	return id, nil
}
