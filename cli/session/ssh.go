package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"golang.org/x/crypto/ssh"
)

// The terminal the SSH shell asks for. The width keeps long config lines from
// wrapping in the echo.
const (
	ptyTerm   = "vt100"
	ptyWidth  = 512
	ptyHeight = 24
)

// dialTimeout bounds connecting to a host and opening its shell.
const dialTimeout = 30 * time.Second

// SSH says how to reach a host over SSH.
type SSH struct {
	// Addr is host:port.
	Addr string
	User string
	Auth []ssh.AuthMethod
	// HostKey verifies the host's key; it is required.
	HostKey ssh.HostKeyCallback
	// The algorithms offered; an empty list offers the x/crypto defaults.
	// Older firmware may need algorithms from ssh.InsecureAlgorithms.
	KeyExchanges      []string
	Ciphers           []string
	MACs              []string
	HostKeyAlgorithms []string
}

// DialSSH opens a shell on target and returns it as a stream for New.
func DialSSH(ctx context.Context, target SSH) (io.ReadWriteCloser, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	client, err := dial(ctx, target)
	if err != nil {
		return nil, err
	}
	conn := &shell{client: client}
	stop := context.AfterFunc(ctx, func() { client.Close() })
	err = conn.open()
	if !stop() {
		err = errors.Join(ctx.Err(), err)
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("ssh %s: %w", target.Addr, err)
	}
	return conn, nil
}

// Auth offers key, where not nil, for public-key authentication, then
// password, where not empty, as PasswordAuth does.
func Auth(key ssh.Signer, password string) []ssh.AuthMethod {
	var out []ssh.AuthMethod
	if key != nil {
		out = append(out, ssh.PublicKeys(key))
	}
	if password != "" {
		out = append(out, PasswordAuth(password)...)
	}
	return out
}

// PasswordAuth offers password for password and keyboard-interactive
// authentication, answering every keyboard-interactive question with it.
func PasswordAuth(password string) []ssh.AuthMethod {
	return []ssh.AuthMethod{
		ssh.Password(password),
		ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = password
			}
			return answers, nil
		}),
	}
}

func dial(ctx context.Context, target SSH) (*ssh.Client, error) {
	if target.HostKey == nil {
		return nil, fmt.Errorf("ssh %s: no host key check", target.Addr)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", target.Addr)
	if err != nil {
		return nil, fmt.Errorf("ssh %s: %w", target.Addr, err)
	}
	cfg := &ssh.ClientConfig{
		Config: ssh.Config{
			KeyExchanges: target.KeyExchanges,
			Ciphers:      target.Ciphers,
			MACs:         target.MACs,
		},
		User:              target.User,
		Auth:              target.Auth,
		HostKeyCallback:   target.HostKey,
		HostKeyAlgorithms: target.HostKeyAlgorithms,
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, target.Addr, cfg)
	if !stop() {
		err = errors.Join(ctx.Err(), err)
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("ssh %s: %w", target.Addr, err)
	}
	return ssh.NewClient(c, chans, reqs), nil
}

// shell is an interactive shell on an SSH connection.
type shell struct {
	client  *ssh.Client
	session *ssh.Session
	stdin   io.WriteCloser
	stdout  io.Reader
}

func (c *shell) open() error {
	var err error
	if c.session, err = c.client.NewSession(); err != nil {
		return err
	}
	if c.stdin, err = c.session.StdinPipe(); err != nil {
		return err
	}
	if c.stdout, err = c.session.StdoutPipe(); err != nil {
		return err
	}
	if err := c.session.RequestPty(ptyTerm, ptyHeight, ptyWidth, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		return fmt.Errorf("pty: %w", err)
	}
	if err := c.session.Shell(); err != nil {
		return fmt.Errorf("shell: %w", err)
	}
	return nil
}

func (c *shell) Read(p []byte) (int, error)  { return c.stdout.Read(p) }
func (c *shell) Write(p []byte) (int, error) { return c.stdin.Write(p) }

func (c *shell) Close() error {
	if c.session != nil {
		c.session.Close()
	}
	c.client.Close()
	return nil
}
