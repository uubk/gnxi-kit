package fake

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Errors answering a client are dropped here: they mean the client is gone,
// and the next read ends the handler.

const (
	channelSession = "session"
	requestPty     = "pty-req"
	requestShell   = "shell"
	requestExec    = "exec"
	requestStatus  = "exit-status"
)

// ErrBadLogin refuses a login.
var ErrBadLogin = errors.New("wrong user or password")

// Options configure a Server.
type Options struct {
	// Login checks a login by password or keyboard-interactive
	// authentication, PublicKey one by a public key; ErrBadLogin refuses
	// it. A nil one offers no such authentication.
	Login     func(user, password string) error
	PublicKey func(user string, key ssh.PublicKey) error
	// Shell runs the CLI on a shell until the session ends; its error only
	// ends the session.
	Shell func(rw io.ReadWriteCloser) error
	// Exec, when set, returns what runs the command of an exec request, as
	// the sink of an SCP copy, nil for a command the switch does not know.
	// It returns the exit status, or drop to close the connection without
	// one.
	Exec func(command string) func(rw io.ReadWriter) (status uint32, drop bool)
	// IdleTimeout, when set, closes a connection that sends nothing for
	// that long.
	IdleTimeout time.Duration
	// HostKey is the host key; without it the server makes an Ed25519 key.
	HostKey ssh.Signer
	// KeyExchanges, when set, are the key exchanges the server offers, as
	// a switch that offers old ones alone.
	KeyExchanges []string
}

// Server serves a fake switch over SSH on a local port.
type Server struct {
	opts    Options
	ln      net.Listener
	config  *ssh.ServerConfig
	hostKey ssh.PublicKey
	wg      sync.WaitGroup

	mu    sync.Mutex
	conns map[io.Closer]struct{}
}

// Listen serves SSH on a free port of 127.0.0.1. Close stops it.
func Listen(opts Options) (*Server, error) {
	signer := opts.HostKey
	if signer == nil {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("host key: %w", err)
		}
		if signer, err = ssh.NewSignerFromKey(key); err != nil {
			return nil, fmt.Errorf("host key: %w", err)
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	srv := &Server{opts: opts, ln: ln, hostKey: signer.PublicKey(), conns: map[io.Closer]struct{}{}}
	srv.config = &ssh.ServerConfig{}
	if opts.Login != nil {
		srv.config.PasswordCallback = func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			return nil, opts.Login(meta.User(), string(password))
		}
		srv.config.KeyboardInteractiveCallback = func(meta ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := challenge(meta.User(), "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(answers) != 1 {
				return nil, ErrBadLogin
			}
			return nil, opts.Login(meta.User(), answers[0])
		}
	}
	if opts.PublicKey != nil {
		srv.config.PublicKeyCallback = func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			return nil, opts.PublicKey(meta.User(), key)
		}
	}
	srv.config.KeyExchanges = opts.KeyExchanges
	srv.config.AddHostKey(signer)
	srv.wg.Add(1)
	go srv.accept()
	return srv, nil
}

// Addr is the host:port the server listens on.
func (srv *Server) Addr() string { return srv.ln.Addr().String() }

// HostKey is the server's host key.
func (srv *Server) HostKey() ssh.PublicKey { return srv.hostKey }

// Close stops listening, closes every connection and waits for them to end.
func (srv *Server) Close() error {
	err := srv.ln.Close()
	srv.mu.Lock()
	for c := range srv.conns {
		c.Close()
	}
	srv.conns = nil
	srv.mu.Unlock()
	srv.wg.Wait()
	return err
}

// track registers c to be closed by Close; it reports false once the server
// is closed, and closes c then.
func (srv *Server) track(c io.Closer) bool {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.conns == nil {
		c.Close()
		return false
	}
	srv.conns[c] = struct{}{}
	return true
}

func (srv *Server) untrack(c io.Closer) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	delete(srv.conns, c)
}

func (srv *Server) accept() {
	defer srv.wg.Done()
	for {
		nc, err := srv.ln.Accept()
		if err != nil {
			return
		}
		if !srv.track(nc) {
			continue
		}
		srv.wg.Add(1)
		go func() {
			defer srv.wg.Done()
			defer srv.untrack(nc)
			defer nc.Close()
			srv.handle(nc)
		}()
	}
}

func (srv *Server) handle(nc net.Conn) {
	if srv.opts.IdleTimeout > 0 {
		nc = idleConn{Conn: nc, idle: srv.opts.IdleTimeout}
	}
	conn, chans, reqs, err := ssh.NewServerConn(nc, srv.config)
	if err != nil {
		return
	}
	defer conn.Close()
	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		ssh.DiscardRequests(reqs)
	}()
	for nch := range chans {
		switch {
		case nch.ChannelType() == channelSession:
			srv.goChannel(nch, func(ch ssh.Channel, reqs <-chan *ssh.Request) { srv.session(conn, ch, reqs) })
		default:
			_ = nch.Reject(ssh.UnknownChannelType, nch.ChannelType())
		}
	}
}

// idleConn fails a read that waits longer than idle.
type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.idle)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

// goChannel accepts nch and runs serve on it in a goroutine.
func (srv *Server) goChannel(nch ssh.NewChannel, serve func(ssh.Channel, <-chan *ssh.Request)) {
	ch, reqs, err := nch.Accept()
	if err != nil {
		return
	}
	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		defer ch.Close()
		serve(ch, reqs)
	}()
}

// session answers pty requests, runs the CLI on the shell and the command
// of an exec request.
func (srv *Server) session(conn io.Closer, ch ssh.Channel, reqs <-chan *ssh.Request) {
	for req := range reqs {
		switch req.Type {
		case requestPty:
			_ = req.Reply(true, nil)
		case requestShell:
			_ = req.Reply(true, nil)
			srv.wg.Add(1)
			go func() {
				defer srv.wg.Done()
				ssh.DiscardRequests(reqs)
			}()
			_ = srv.opts.Shell(ch)
			return
		case requestExec:
			var msg struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &msg)
			var run func(io.ReadWriter) (uint32, bool)
			if srv.opts.Exec != nil {
				run = srv.opts.Exec(msg.Command)
			}
			_ = req.Reply(run != nil, nil)
			if run == nil {
				continue
			}
			status, drop := run(ch)
			if drop {
				conn.Close()
				return
			}
			_, _ = ch.SendRequest(requestStatus, false, ssh.Marshal(struct{ Status uint32 }{status}))
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}
