// Package session drives the CLI of a switch over a byte stream: an SSH
// shell (DialSSH) or a serial console. What the CLI of one kind of switch
// types and prints is its Dialect.
//
// The switch echoes what is typed and shows a prompt when it waits for input.
// The session types one line at a time, takes the echo off the front of what
// comes back and reads until the prompt. A console prints notices and log
// messages for nobody in particular: there the log messages are taken out
// of what is read, and the echo is the first whole line that echoes the
// typed one. After login it knows the prompt
// exactly (session prefix and hostname), so a "#" or ">" in output is not
// taken for one; only a line equal to the full prompt at the end of a read is.
// A prompt of another host name, as after others renamed the switch, is
// taken once the switch is silent after it and shows it again for an empty
// line.
//
// The switch is silent once it has sent nothing for Settle; a stream that
// can tell when the switch waits for input (a fake switch in the same
// process, a recording played back) tells it instead, and a switch that
// waits without having answered then fails a command at once, rather than
// after Timeout.
package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// enter ends a typed line, as a terminal's Return key does.
	enter = "\r"

	defaultTimeout = 30 * time.Second
	defaultSettle  = 500 * time.Millisecond
	readSize       = 4096
)

var (
	// ErrRejected is returned when the switch answers a command with an error.
	ErrRejected = errors.New("switch rejected the command")
	// ErrMode is returned when the CLI is in, or a command leaves it in, a
	// mode other than the one required.
	ErrMode = errors.New("CLI in an unexpected mode")

	errSync = errors.New("reply does not follow the command")
)

// secretLabel names a line that holds a secret in logs and errors.
const secretLabel = "(a line that holds a secret)"

// secretMask stands for a secret in the output of a line that holds one.
const secretMask = "(secret)"

// secretKeeper is a stream that keeps secrets out of what it records. It is
// told each secret the session types, the enable password and every secret
// value a line holds, before the secret is written.
type secretKeeper interface{ Secret(text string) }

// mask is text with each of secrets replaced by secretMask.
func mask(text string, secrets []string) string {
	for _, v := range secrets {
		text = strings.ReplaceAll(text, v, secretMask)
	}
	return text
}

// Options tune a Session; all but Dialect may be left out.
type Options struct {
	// Dialect is the CLI the switch speaks.
	Dialect *Dialect
	// EnablePassword answers the password question of "enable".
	EnablePassword string
	// Enable, when set, supplies the password for this login and whether
	// the switch must challenge for it, even from a privileged login.
	Enable func(context.Context) (password string, challenge bool)
	// Timeout bounds each command, from typing it to the next prompt.
	// Settle is how long the switch must stay silent after a prompt at login
	// before the session takes it for the prompt, so that a banner which looks
	// like one is not. A stream that tells when the switch waits for input
	// needs neither.
	Timeout time.Duration
	Settle  time.Duration
	Logger  *slog.Logger
	// OnTyped, when set, is called for each line the session types.
	OnTyped func()
	// Console tells that the stream is a serial console, and how to log in
	// on one that asks.
	Console *Console
}

// Session is a CLI session in privileged EXEC or config mode. It is not safe
// for concurrent use; cancel a call's context to stop it. After a failed read
// or write, or a reply the session cannot follow, every call fails.
type Session struct {
	rw      io.ReadWriteCloser
	quiet   quieter
	opts    Options
	d       *Dialect
	log     *slog.Logger
	chunks  chan []byte
	readErr error
	stop    chan struct{}
	wg      sync.WaitGroup

	closeOnce sync.Once
	closeErr  error

	// host is the prompt up to its mode: session prefix and hostname.
	host   string
	mode   Mode
	broken error
	// strays is how many empty lines typed at login may still be answered
	// with stray, a line end and the prompt of the login, before the echo
	// of the first line typed after it.
	strays int
	stray  string
	// held is output that came while the session wrote, for the next read.
	held []byte
	// left tells that a console needs no logout at Close.
	left bool
}

// New logs in on rw, which must be at the CLI after authentication, enters
// privileged EXEC and turns paging off. The Session owns rw from then on;
// on error New closes it.
func New(ctx context.Context, rw io.ReadWriteCloser, opts Options) (*Session, error) {
	if err := opts.Dialect.check(opts.Console != nil); err != nil {
		return nil, errors.Join(err, rw.Close())
	}
	opts.Timeout = cmp.Or(opts.Timeout, defaultTimeout)
	opts.Settle = cmp.Or(opts.Settle, defaultSettle)
	s := &Session{
		rw:     rw,
		opts:   opts,
		d:      opts.Dialect,
		log:    cmp.Or(opts.Logger, slog.New(slog.DiscardHandler)),
		chunks: make(chan []byte),
		stop:   make(chan struct{}),
	}
	if q, ok := rw.(quieter); ok && q.Quiet() != nil {
		s.quiet = q
	}
	s.wg.Add(1)
	go s.readLoop()
	if err := s.login(ctx); err != nil {
		s.Close()
		return nil, fmt.Errorf("login: %w", err)
	}
	return s, nil
}

// Mode is the mode the last prompt showed.
func (s *Session) Mode() Mode { return s.mode }

// Close closes the stream and waits for the session's goroutines. It logs
// a console out first.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.leave()
		close(s.stop)
		s.closeErr = s.rw.Close()
		s.wg.Wait()
	})
	return s.closeErr
}

func (s *Session) login(ctx context.Context) error {
	await := s.awaitPrompt
	if s.opts.Console != nil {
		await = s.attention
	}
	if err := await(ctx); err != nil {
		return err
	}
	s.log.Debug("prompt", "host", s.host, "mode", s.mode)
	password, challenge := s.opts.EnablePassword, false
	if s.opts.Enable != nil {
		password, challenge = s.opts.Enable(ctx)
	}
	switch {
	case isConfig(s.mode):
		if err := s.ExitConfig(ctx); err != nil {
			return err
		}
	}
	if challenge && s.mode == ModePrivileged {
		if _, err := s.command(ctx, cmp.Or(s.d.Disable, s.d.Exit), nil); err != nil {
			return err
		}
		if s.mode != ModeUser {
			return fmt.Errorf("cannot enter user EXEC to verify the enable password: %w", ErrMode)
		}
	}
	if s.mode == ModeUser {
		if err := s.enable(ctx, password, challenge); err != nil {
			return err
		}
	}
	for _, command := range s.d.Setup {
		if _, err := s.Exec(ctx, command); err != nil {
			return err
		}
	}
	return nil
}

// awaitPrompt waits for the switch to stop talking with a prompt on the last
// line and learns the prompt from it. A console shows a prompt only after a
// line is typed, so silence without one gets an empty line. A greeting that
// is only late gets the empty line all the same: the switch answers it with
// a line end and the prompt again, which may come after the session took
// the first prompt; the first command reads past it (strays). A dialect
// that nudges gets the empty line after the first prompt too, and the
// prompt is the one that answers it.
func (s *Session) awaitPrompt(ctx context.Context) error {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	var text strings.Builder
	quiet := s.silence()
	defer quiet.stop()
	nudges := 0
	for {
		select {
		case c, ok := <-s.chunks:
			if !ok {
				return s.fail(s.closed())
			}
			text.WriteString(normalize(c))
			quiet.reset()
		case <-quiet.C:
			prompt := lastLine(text.String())
			if host, mode, ok := parsePrompt(prompt); ok && (!s.d.Nudge || nudges > 0) {
				s.host, s.mode = host, mode
				s.strays, s.stray = nudges, "\n"+prompt
				return nil
			}
			if quiet.exact() && nudges > 0 {
				return s.fail(fmt.Errorf("no prompt after an empty line: %w", ErrSilent))
			}
			if err := s.write(ctx, enter); err != nil {
				return s.fail(err)
			}
			text.WriteString(normalize(s.takeHeld()))
			nudges++
			quiet.reset()
		case <-ctx.Done():
			return s.fail(fmt.Errorf("waiting for a prompt: %w", ctx.Err()))
		}
	}
}

// enable moves from user EXEC to privileged EXEC.
func (s *Session) enable(ctx context.Context, password string, challenge bool) error {
	lines, err := s.send(ctx, s.d.Enable, true, nil, func(text string) bool {
		return s.prompted(text) || passwordPrompt(lastLine(text))
	})
	if err != nil {
		return err
	}
	if passwordPrompt(lines[len(lines)-1]) {
		if password == "" {
			return s.fail(fmt.Errorf("%s: the switch asks for a password and none is set", s.d.Enable))
		}
		if lines, err = s.send(ctx, password, false, []string{password}, nil); err != nil {
			return err
		}
	} else if challenge {
		return errors.New("enable did not ask for a password")
	}
	out := s.reply(lines)
	if s.mode != ModePrivileged {
		return fmt.Errorf("%s: %w: %s: %s", s.d.Enable, ErrMode, s.mode, strings.Join(out, " "))
	}
	return nil
}

// passwordPrompt reports whether line asks for a password. IOS 15.2 prints
// a blank after the question, "Password: ".
func passwordPrompt(line string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimRight(line, " ")), "password:")
}

// command types line and returns the output between
// echo and prompt.
func (s *Session) command(ctx context.Context, line string, done func(text string) bool) ([]string, error) {
	lines, err := s.send(ctx, line, true, nil, done)
	if err != nil {
		return nil, err
	}
	return s.reply(lines), nil
}

// reply takes the prompt off the end of lines, records its mode and returns
// the output before it.
func (s *Session) reply(lines []string) []string {
	if mode, ok := s.modeOf(lines[len(lines)-1]); ok {
		s.mode = mode
	}
	return lines[:len(lines)-1]
}

// label is how logs and errors name line, which holds secrets.
func label(line string, secrets []string) string {
	if len(secrets) > 0 {
		return secretLabel
	}
	return line
}

// send types line, which holds secrets, and reads until done accepts the
// text that comes back, by default until the prompt. It returns the lines
// after the echo; the last is the one the switch waits on. echo is false
// for input the switch does not show, such as a password. The stream is
// told each secret first; logs and errors name the line by its label and
// show what comes back with the secrets masked.
func (s *Session) send(ctx context.Context, line string, echo bool, secrets []string, done func(text string) bool) ([]string, error) {
	name := label(line, secrets)
	if s.broken != nil {
		return nil, fmt.Errorf("session failed before: %w", s.broken)
	}
	// The line editor acts on control characters: Ctrl+U erases the line.
	if strings.ContainsFunc(line, unicode.IsControl) {
		return nil, fmt.Errorf("%q: control character in a command", name)
	}
	if k, ok := s.rw.(secretKeeper); ok {
		for _, v := range secrets {
			k.Secret(v)
		}
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
	if s.opts.Console != nil {
		s.idle(ctx)
	}
	s.log.Debug("send", "line", name)
	if err := s.write(ctx, line+enter); err != nil {
		return nil, s.fail(fmt.Errorf("%q: %w", name, err))
	}
	if s.opts.OnTyped != nil {
		s.opts.OnTyped()
	}
	if done == nil {
		done = s.prompted
	}
	// start is where the echo starts in the text. unechoed tells that the
	// text ends as the answer does and holds no echo: the echo is still to
	// come after what a console printed unasked, or it never comes whole.
	start, unechoed := 0, false
	text, logs, err := s.read(ctx, func(text string) bool {
		text = s.unstray(text)
		if echo {
			// A prompt comes after the echo.
			if start = s.echoStart(text, line); start < 0 {
				// done is for a text that holds a line.
				unechoed = s.opts.Console != nil && (strings.Contains(text, "\n") && done(text) || s.prompted(text))
				return false
			}
		}
		unechoed = false
		return done(text[start:])
	}, func() bool { return unechoed })
	for _, l := range logs {
		s.log.Warn("the console printed a log message during a command", "text", l)
	}
	text = s.unstray(text)
	s.strays = 0
	if unechoed && errors.Is(err, ErrSilent) {
		err = fmt.Errorf("echo %q: %w", mask(firstLine(text), secrets), errSync)
	}
	if err != nil {
		s.log.Debug("no prompt", "received", mask(text, secrets))
		return nil, s.fail(fmt.Errorf("%q: %w", name, err))
	}
	if echo {
		start = max(s.echoStart(text, line), 0)
	}
	lines := strings.Split(text[start:], "\n")
	if echo {
		// Blanks at the end of a line need not come back.
		if got := strings.TrimRight(lines[0], " "); !s.echoes(got, strings.TrimRight(line, " ")) {
			return nil, s.fail(fmt.Errorf("%q: echo %q: %w", name, mask(got, secrets), errSync))
		}
		lines = lines[1:]
	}
	if s.opts.Console != nil {
		s.unasked(text[:start])
		lines = s.solicited(lines, logs)
	}
	s.log.Debug("received", "lines", len(lines)-1, "prompt", mask(lines[len(lines)-1], secrets))
	return lines, nil
}

// prompted reports whether text ends in this session's prompt.
func (s *Session) prompted(text string) bool {
	_, ok := s.modeOf(lastLine(text))
	return ok
}

// modeOf reads line as this session's prompt.
func (s *Session) modeOf(line string) (Mode, bool) {
	suffix, ok := strings.CutPrefix(line, s.host)
	if !ok {
		return "", false
	}
	return promptMode(suffix)
}

// read collects what the switch sends, without carriage returns and, on a
// console, without the log messages in it (unlogged), which it returns
// too, until done accepts it, and on an error returns what came so far.
// When the switch goes silent after a last line shaped like this session's
// prompt with another host name, the switch may have been renamed by
// others: renamed checks that and may end the read. While doubt holds, the
// text may be all the switch sends without done accepting it, and silence
// ends the read with ErrSilent: silence of the line, log messages
// included, since the switch prints what it owes only after them.
func (s *Session) read(ctx context.Context, done func(text string) bool, doubt func() bool) (string, []string, error) {
	var raw strings.Builder
	var text string
	var logs []string
	quiet := s.silence()
	defer quiet.stop()
	if !quiet.exact() {
		quiet.disarm()
	}
	// heard takes output in and reports whether done accepts the text.
	heard := func(c []byte) bool {
		raw.WriteString(normalize(c))
		text = raw.String()
		if s.opts.Console != nil {
			text, logs = unlogged(text, s.d.Console.LogMark)
		}
		if done(text) {
			return true
		}
		if doubt() || s.otherHost(text) || quiet.exact() {
			quiet.reset()
		} else {
			quiet.disarm()
		}
		return false
	}
	if held := s.takeHeld(); len(held) > 0 && heard(held) {
		return text, logs, nil
	}
	for {
		select {
		case c, ok := <-s.chunks:
			if !ok {
				return text, logs, s.closed()
			}
			if heard(c) {
				return text, logs, nil
			}
		case <-quiet.C:
			if doubt() || !s.otherHost(text) {
				return text, logs, ErrSilent
			}
			text, err := s.renamed(ctx, text, done)
			return text, logs, err
		case <-ctx.Done():
			return text, logs, ctx.Err()
		}
	}
}

func normalize(b []byte) string {
	return strings.ReplaceAll(string(b), "\r", "")
}

// write sends data unless ctx ends first, and holds what the switch sends
// meanwhile for the next read: a switch whose writes wait for the reader
// may be in the middle of one, and take what is typed only after it. A
// write left behind ends when Close closes the stream; the session is
// failed by then.
func (s *Session) write(ctx context.Context, data string) error {
	written := s.startWrite(data)
	chunks := s.chunks
	for {
		select {
		case err := <-written:
			return err
		case c, ok := <-chunks:
			if !ok {
				// The next read finds the end.
				chunks = nil
				continue
			}
			s.held = append(s.held, c...)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// takeHeld returns the output held while the session wrote.
func (s *Session) takeHeld() []byte {
	held := s.held
	s.held = nil
	return held
}

// startWrite sends data in the background and tells how that went on the
// channel it returns.
func (s *Session) startWrite(data string) <-chan error {
	written := make(chan error, 1)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if _, err := io.WriteString(s.rw, data); err != nil {
			written <- fmt.Errorf("write: %w", err)
			return
		}
		written <- nil
	}()
	return written
}

func (s *Session) readLoop() {
	defer s.wg.Done()
	defer close(s.chunks)
	buf := make([]byte, readSize)
	for {
		n, err := s.rw.Read(buf)
		if n > 0 {
			select {
			case s.chunks <- slices.Clone(buf[:n]):
			case <-s.stop:
				return
			}
		}
		if err != nil {
			s.readErr = err
			return
		}
	}
}

func (s *Session) closed() error {
	return fmt.Errorf("connection closed: %w", cmp.Or(s.readErr, io.EOF))
}

// fail marks the session unusable: after err, what the switch sends next
// cannot be matched to a command.
func (s *Session) fail(err error) error {
	s.broken = err
	return err
}
