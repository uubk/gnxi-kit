package auth

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"reflect"

	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/store"
	"github.com/uubk/gnxi-kit/v2/testkit"
)

// Secrets of the tests; none may appear in an error or a log.
const (
	tokenRead    = "tok-read-4f1b9a"
	tokenWrite   = "tok-write-77c2d0"
	tokenHashed  = "tok-hashed-a81e55"
	tokenExpired = "tok-expired-09bb31"
	passAlice    = "alice-pw-5d2e"
)

var testSecrets = []string{tokenRead, tokenWrite, tokenHashed, tokenExpired, passAlice}

var clock = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// writeValue is the credentials file of writeFile.
func writeValue(t *testing.T, text string) store.Value {
	t.Helper()
	return store.File(writeFile(t, text))
}

func writeFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func hashed(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hashPrefix + hex.EncodeToString(sum[:])
}

func credentialsText() string {
	return strings.Join([]string{
		"# comment",
		"",
		"token telegraf read-only " + tokenRead,
		"token  ansible\tread-write " + tokenWrite + "  ",
		"token hashed read-only " + hashed(tokenHashed),
		"token old read-write " + tokenExpired + " expires=2026-11-28T11:59:59Z",
		"token future read-only tok-future expires=2026-11-28T12:00:01Z",
		"password alice read-write " + passAlice,
		"password bob read-only " + hashed("bob-pw"),
		"cert ops.example.org read-write",
		"cert spiffe://example.org/telegraf read-only",
		"cert retired read-write expires=2020-01-01T00:00:00Z",
	}, "\n") + "\n"
}

func testStore(t *testing.T, log *slog.Logger) *Store {
	t.Helper()
	s, err := Load(t.Context(), writeValue(t, credentialsText()), log, func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLoad(t *testing.T) {
	s := testStore(t, slog.New(slog.DiscardHandler))
	if got, want := s.Count(), (Count{Tokens: 5, Passwords: 2, Certificates: 3}); got != want {
		t.Errorf("Count %+v; want %+v", got, want)
	}
}

// A line in error is refused with its number, and without any of its fields:
// a secret may stand in the wrong one.
func TestLoadErrors(t *testing.T) {
	const secret = "s3cr3t-in-the-wrong-place"
	cases := []struct{ text, err string }{
		{"bearer x read-only " + secret, "line 1: the first field is not"},
		{"token x " + secret + " read-only", "line 1: the third field is no role"},
		{"token x read-only", "line 1: a token line has 4 fields"},
		{"token x read-only " + secret + " extra", "line 1: a token line has 4 fields"},
		{"token " + secret, "line 1: a token line has 4 fields"},
		{"cert x read-only " + secret, "line 1: a cert line has 3 fields"},
		{"token x read-only " + secret + " expires=tomorrow", "line 1: expires= is not followed by a time"},
		{"token x read-only sha256:abcd", "line 1: sha256: is not followed by 64 hex digits"},
		{"token x read-only a\ntoken x read-write " + secret, "line 2: line 1 names the same token"},
		{"token x read-only " + secret + "\n\ntoken y read-write " + secret, "line 3: line 1 holds the same token"},
		{"token x read-only " + secret + "\ntoken y read-write " + hashed(secret), "line 2: line 1 holds the same token"},
		{"password x read-only a\npassword x read-only b", "line 2: line 1 names the same password"},
		{"cert x read-only\n# c\ncert x read-write", "line 3: line 1 names the same cert"},
		{"token x read-only " + secret + " targets=", "line 1: targets= is not followed by patterns"},
		{"token x read-only " + secret + " targets=a,,b", "line 1: targets= is not followed by patterns"},
		{"token x read-only " + secret + " targets=core-*-a", "line 1: the pattern core-*-a of targets= has a * not at its start or end"},
		{"token x read-only " + secret + " targets=**", "line 1: the pattern ** of targets= has a * not at its start or end"},
		{"token x read-only " + secret + " targets=a targets=b", "line 1: a token line has 4 fields"},
		{"token x admin targets=core-*", "line 1: the fourth field, the secret, is missing"},
		{"password x admin expires=2027-01-31T00:00:00Z", "line 1: the fourth field, the secret, is missing"},
		{"token x read-only " + secret + " expires=2027-01-01T00:00:00Z expires=2028-01-01T00:00:00Z", "line 1: a token line has 4 fields"},
	}
	for _, c := range cases {
		_, err := Load(t.Context(), writeValue(t, c.text), slog.New(slog.DiscardHandler), time.Now)
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%q: %v; want %q", c.text, err, c.err)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%q: the error holds the secret: %v", c.text, err)
		}
	}
	if _, err := Load(t.Context(), store.File(filepath.Join(t.TempDir(), "none")), slog.New(slog.DiscardHandler), time.Now); err == nil {
		t.Error("a file that is not there is taken")
	}
	// The same name in two kinds is two callers.
	if _, err := Load(t.Context(), writeValue(t, "token x read-only a\npassword x read-only b\ncert x read-only\n"), slog.New(slog.DiscardHandler), time.Now); err != nil {
		t.Error(err)
	}
}

func TestLoadWarnsOfMode(t *testing.T) {
	path := writeFile(t, "token x read-only "+tokenRead+"\n")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	var log testkit.Buffer
	if _, err := Load(t.Context(), store.File(path), slog.New(slog.NewTextHandler(&log, nil)), time.Now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "can be read by others") || strings.Contains(log.String(), tokenRead) {
		t.Errorf("log %q", log.String())
	}
}

// certificate is a context of a call over a connection whose client
// certificate was verified.
func certificate(ctx context.Context, cn string, sans ...string) context.Context {
	cert := &x509.Certificate{Subject: pkix.Name{CommonName: cn}}
	for _, s := range sans {
		if u, err := url.Parse(s); err == nil && u.Scheme != "" {
			cert.URIs = append(cert.URIs, u)
		} else {
			cert.DNSNames = append(cert.DNSNames, s)
		}
	}
	return peer.NewContext(ctx, &peer.Peer{AuthInfo: credentials.TLSInfo{
		State: tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}},
	}})
}

func bearer(ctx context.Context, token string) context.Context {
	return metadata.NewIncomingContext(ctx, metadata.Pairs(mdAuthorization, "Bearer "+token))
}

func userPass(ctx context.Context, user, password string) context.Context {
	return metadata.NewIncomingContext(ctx, metadata.Pairs(mdUsername, user, mdPassword, password))
}

const (
	methodRead    = "/test.Service/Read"
	methodWrite   = "/test.Service/Write"
	methodUnnamed = "/gnoi.system.System/Reboot"
)

var testRoles = map[string]Role{methodRead: ReadOnly, methodWrite: ReadWrite}

func TestAdmit(t *testing.T) {
	var log testkit.Buffer
	logger := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	store := testStore(t, logger)
	none := New(Options{Roles: testRoles, Log: logger})
	tokens := New(Options{Credentials: store, Roles: testRoles, Log: logger})
	certs := New(Options{Certificates: true, CertificateRole: ReadOnly, Roles: testRoles, Log: logger})
	named := New(Options{Certificates: true, Credentials: store, Roles: testRoles, Log: logger})
	both := New(Options{Certificates: true, CertificateRole: ReadOnly, Credentials: store, Roles: testRoles, Log: logger})
	var decisions []Call
	for _, gate := range []*Gate{none, tokens, certs, named, both} {
		gate.o.Account = func(_ context.Context, c Call) { decisions = append(decisions, c) }
	}

	bg := context.Background()
	cases := []struct {
		name   string
		gate   *Gate
		ctx    context.Context
		method string
		code   codes.Code
		// who and how are the caller of a call that is let in, or the name
		// and method a refusal is logged with.
		who, how string
	}{
		{"no authentication reads", none, bg, methodRead, codes.OK, "", MethodNone},
		{"no authentication writes", none, bg, methodWrite, codes.OK, "", MethodNone},
		{"no authentication ignores a token", none, bearer(bg, "whatever"), methodWrite, codes.OK, "", MethodNone},
		{"no authentication, a method without a role", none, bg, methodUnnamed, codes.PermissionDenied, "", MethodNone},

		{"no token", tokens, bg, methodRead, codes.Unauthenticated, "", MethodNone},
		{"a certificate where none counts", tokens, certificate(bg, "ops.example.org"), methodRead, codes.Unauthenticated, "", MethodNone},
		{"read token reads", tokens, bearer(bg, tokenRead), methodRead, codes.OK, "telegraf", MethodToken},
		{"read token writes", tokens, bearer(bg, tokenRead), methodWrite, codes.PermissionDenied, "telegraf", MethodToken},
		{"write token writes", tokens, bearer(bg, tokenWrite), methodWrite, codes.OK, "ansible", MethodToken},
		{"write token, a method without a role", tokens, bearer(bg, tokenWrite), methodUnnamed, codes.PermissionDenied, "ansible", MethodToken},
		{"hashed token", tokens, bearer(bg, tokenHashed), methodRead, codes.OK, "hashed", MethodToken},
		{"the hash is no token", tokens, bearer(bg, hashed(tokenHashed)), methodRead, codes.Unauthenticated, "", MethodToken},
		{"unknown token", tokens, bearer(bg, "tok-unknown"), methodRead, codes.Unauthenticated, "", MethodToken},
		{"expired token", tokens, bearer(bg, tokenExpired), methodRead, codes.Unauthenticated, "old", MethodToken},
		{"token not yet expired", tokens, bearer(bg, "tok-future"), methodRead, codes.OK, "future", MethodToken},
		{"a password is no token", tokens, bearer(bg, passAlice), methodRead, codes.Unauthenticated, "", MethodToken},
		{"lower-case scheme", tokens, metadata.NewIncomingContext(bg, metadata.Pairs(mdAuthorization, "bearer  "+tokenRead)), methodRead, codes.OK, "telegraf", MethodToken},
		{"basic scheme", tokens, metadata.NewIncomingContext(bg, metadata.Pairs(mdAuthorization, "Basic "+tokenRead)), methodRead, codes.Unauthenticated, "", MethodToken},
		{"token without scheme", tokens, metadata.NewIncomingContext(bg, metadata.Pairs(mdAuthorization, tokenRead)), methodRead, codes.Unauthenticated, "", MethodToken},
		{"two tokens", tokens, metadata.NewIncomingContext(bg, metadata.Pairs(mdAuthorization, "Bearer "+tokenRead, mdAuthorization, "Bearer "+tokenWrite)), methodRead, codes.Unauthenticated, "", MethodToken},

		{"password writes", tokens, userPass(bg, "alice", passAlice), methodWrite, codes.OK, "alice", MethodPassword},
		{"hashed password reads", tokens, userPass(bg, "bob", "bob-pw"), methodRead, codes.OK, "bob", MethodPassword},
		{"read password writes", tokens, userPass(bg, "bob", "bob-pw"), methodWrite, codes.PermissionDenied, "bob", MethodPassword},
		{"wrong password", tokens, userPass(bg, "alice", "bob-pw"), methodRead, codes.Unauthenticated, "", MethodPassword},
		{"unknown user", tokens, userPass(bg, "carol", passAlice), methodRead, codes.Unauthenticated, "", MethodPassword},
		{"a token is no password", tokens, userPass(bg, "telegraf", tokenRead), methodRead, codes.Unauthenticated, "", MethodPassword},
		{"user without password", tokens, metadata.NewIncomingContext(bg, metadata.Pairs(mdUsername, "alice")), methodRead, codes.Unauthenticated, "", MethodPassword},

		{"certificate reads by the default role", certs, certificate(bg, "anyone"), methodRead, codes.OK, "anyone", MethodCertificate},
		{"certificate writes by the default role", certs, certificate(bg, "anyone"), methodWrite, codes.PermissionDenied, "anyone", MethodCertificate},
		{"no certificate", certs, bg, methodRead, codes.Unauthenticated, "", MethodNone},
		{"certificates alone ignore a token", certs, bearer(certificate(bg, "anyone"), "whatever"), methodRead, codes.OK, "anyone", MethodCertificate},
		{"certificate named by a SAN", certs, certificate(bg, "", "host.example.org"), methodRead, codes.OK, "host.example.org", MethodCertificate},

		{"named certificate writes", named, certificate(bg, "ops.example.org"), methodWrite, codes.OK, "ops.example.org", MethodCertificate},
		{"certificate named by its URI", named, certificate(bg, "telegraf-7", "spiffe://example.org/telegraf"), methodRead, codes.OK, "spiffe://example.org/telegraf", MethodCertificate},
		{"certificate named by its URI writes", named, certificate(bg, "telegraf-7", "spiffe://example.org/telegraf"), methodWrite, codes.PermissionDenied, "spiffe://example.org/telegraf", MethodCertificate},
		{"certificate no line names", named, certificate(bg, "stranger"), methodRead, codes.PermissionDenied, "stranger", MethodCertificate},
		{"certificate whose line expired", named, certificate(bg, "retired"), methodRead, codes.Unauthenticated, "retired", MethodCertificate},

		{"both: certificate alone", both, certificate(bg, "anyone"), methodRead, codes.OK, "anyone", MethodCertificate},
		{"both: token alone", both, bearer(bg, tokenWrite), methodWrite, codes.OK, "ansible", MethodToken},
		{"both: the token names the caller", both, bearer(certificate(bg, "anyone"), tokenWrite), methodWrite, codes.OK, "ansible", MethodToken},
		{"both: a bad token beside a certificate", both, bearer(certificate(bg, "ops.example.org"), "tok-unknown"), methodRead, codes.Unauthenticated, "", MethodToken},
		{"both: neither", both, bg, methodRead, codes.Unauthenticated, "", MethodNone},
	}
	for _, c := range cases {
		for _, kind := range []string{"unary", "stream"} {
			decisions = nil
			var got Identity
			var ran, authenticated bool
			var err error
			if kind == "unary" {
				_, err = c.gate.Unary()(c.ctx, nil, &grpc.UnaryServerInfo{FullMethod: c.method}, func(ctx context.Context, _ any) (any, error) {
					ran = true
					got, authenticated = FromContext(ctx)
					return nil, nil
				})
			} else {
				err = c.gate.Stream()(nil, fakeStream{ctx: c.ctx}, &grpc.StreamServerInfo{FullMethod: c.method}, func(_ any, ss grpc.ServerStream) error {
					ran = true
					got, authenticated = FromContext(ss.Context())
					return nil
				})
			}
			if status.Code(err) != c.code {
				t.Errorf("%s (%s): %v; want %v", c.name, kind, err, c.code)
				continue
			}
			if ran != (c.code == codes.OK) {
				t.Errorf("%s (%s): the handler ran: %t", c.name, kind, ran)
			}
			if len(decisions) != 1 || status.Code(decisions[0].Err) != c.code || decisions[0].Identity.Method != c.how {
				t.Errorf("%s (%s): accounted %+v", c.name, kind, decisions)
			}
			if c.code == codes.OK && (got.Name != c.who || got.Method != c.how || authenticated != (c.how != MethodNone)) {
				t.Errorf("%s (%s): caller %+v, authenticated %t; want %s by %s", c.name, kind, got, authenticated, c.who, c.how)
			}
			for _, s := range testSecrets {
				if err != nil && strings.Contains(err.Error(), s) {
					t.Errorf("%s (%s): the error holds a secret: %v", c.name, kind, err)
				}
			}
		}
		if c.code != codes.OK && c.who != "" && !strings.Contains(log.String(), "by="+c.who) {
			t.Errorf("%s: the log does not name %s", c.name, c.who)
		}
	}
	if !strings.Contains(log.String(), "call refused") {
		t.Error("no refusal is logged")
	}
	for _, s := range append(testSecrets, "tok-unknown", "tok-future", "whatever", "bob-pw") {
		if strings.Contains(log.String(), s) {
			t.Errorf("the log holds the secret %q", s)
		}
	}
}

type fakeStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (f fakeStream) Context() context.Context { return f.ctx }

func TestFromContext(t *testing.T) {
	if id, ok := FromContext(context.Background()); ok || !reflect.DeepEqual(id, Identity{}) {
		t.Errorf("a context without a caller gives %+v, %t", id, ok)
	}
}

func TestRoles(t *testing.T) {
	for _, r := range []Role{ReadOnly, ReadWrite, Admin} {
		if got, err := ParseRole(r.String()); err != nil || got != r {
			t.Errorf("ParseRole(%q) = %v, %v", r.String(), got, err)
		}
	}
	for _, s := range []string{"", "none", "root", "READ-ONLY"} {
		if _, err := ParseRole(s); err == nil {
			t.Errorf("ParseRole(%q) is taken", s)
		}
	}
	if ReadOnly >= ReadWrite || ReadWrite >= Admin {
		t.Error("a role does not include the one below it")
	}
}

// A file that changes is read again; one in error leaves the credentials.
func TestWatch(t *testing.T) {
	path := writeFile(t, "token a read-only "+tokenRead+"\n")
	var log testkit.Buffer
	s, err := Load(t.Context(), store.File(path), slog.New(slog.NewTextHandler(&log, nil)), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Watch(ctx, 5*time.Millisecond)
	}()
	defer func() {
		cancel()
		<-done
	}()
	known := func(token string) bool {
		_, err := s.identify(Identity{}, kindToken, "", token)
		return err == nil
	}
	if !known(tokenRead) || known(tokenWrite) {
		t.Fatal("the file is not as written")
	}
	replace := func(text string) {
		t.Helper()
		tmp := path + ".new"
		if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
	}
	replace("token b read-write " + tokenWrite + "\n")
	testkit.Eventually(t, "the new token", func() bool { return known(tokenWrite) })
	if known(tokenRead) {
		t.Error("the token taken out of the file is still known")
	}
	replace("token b read-write " + tokenWrite + "\nnonsense " + tokenHashed + "\n")
	testkit.Eventually(t, "the log of the line in error", func() bool { return strings.Contains(log.String(), "is not taken") })
	if !known(tokenWrite) {
		t.Error("a file in error took the credentials away")
	}
	replace("token c read-only " + tokenHashed + " \n")
	testkit.Eventually(t, "the file read after the error", func() bool { return known(tokenHashed) })
	for _, secret := range testSecrets {
		if strings.Contains(log.String(), secret) {
			t.Errorf("the log holds the secret %q:\n%s", secret, log.String())
		}
	}
}
