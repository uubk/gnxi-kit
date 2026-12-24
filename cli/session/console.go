package session

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A serial console differs from a shell over the network. Nothing logs the
// session in before the CLI: the console may ask for a user name and a
// password itself. Its CLI session outlives the program: it is in the state
// the last user left it in, and stays in the state this session leaves it
// in. And the switch prints there what it prints for nobody in particular:
// its boot messages, and its log messages with "logging console".
//
// So a console session first gets the attention of the CLI (attention),
// takes what the console printed between two commands (idle) and between
// a typed line and its echo (unasked) for unsolicited, takes the log
// messages out of what it reads (unlogged), drops the notices they repeat
// (solicited, unnoticed), and logs out before the stream closes (leave).

// Console says that the stream of a Session is a serial console.
type Console struct {
	// User and Password answer the login questions of a console that asks
	// ("enable aaa console"); empty where it does not.
	User     string
	Password string
}

// Keys of the line editor.
const (
	// keyKill deletes the line typed so far (Ctrl+U).
	keyKill = "\x15"
	// keyBreak ends a display and a question, and shows a fresh prompt
	// (Ctrl+C).
	keyBreak = "\x03"
	// keyQuit and keyPage end a paged display and show its next page.
	keyQuit = "q"
	keyPage = " "
)

const (
	// maxLogins is how often the session answers the login questions.
	maxLogins = 2
	// maxSteps bounds the keys typed to get a prompt on a stream that tells
	// silence; another stream is bounded by Timeout.
	maxSteps = 40
	// leaveTimeout bounds the logout at Close; maxExits the lines it types.
	leaveTimeout = 15 * time.Second
	maxExits     = 4
	// maxQuestions is how many questions of one command are answered.
	maxQuestions = 3
)

var (
	// ErrLogin reports a console that asks for a login the session cannot
	// give, or refuses the one it gave.
	ErrLogin = errors.New("console login")

	errReloading = errors.New("the switch reloads")
)

func (c *ConsoleDialect) nameQuestion(line string) bool {
	line = strings.ToLower(line)
	for _, q := range c.NameQuestions {
		if strings.HasSuffix(line, q) {
			return true
		}
	}
	return false
}

// attention brings a console in any state to a prompt and learns the prompt
// from it. It listens until the console is silent, deletes a line left
// half typed and types an empty one, then acts on the last line shown: a
// prompt ends it, a paged display is ended, a login question answered.
// Anything else gets another empty line once the console is silent again,
// where the console is up: it answered a line before (answers). Where it
// did not, it may boot, and keeps what is typed for its login: the next
// empty line waits for the console to go online (OnlineMark), or for
// BootQuiet without output, which no boot has.
// Log messages are no part of what is shown (unlogged); a notice after the
// last line gets the empty line.
// It types Ctrl+C at a paged display only: what the boot code makes of a
// key is not known.
func (s *Session) attention(ctx context.Context) error {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	c := s.d.Console
	typed := ""
	logins, pagers, silent := 0, 0, 0
	// unanswered counts what was typed and not answered before the console
	// went silent: it may be answered after the prompt is taken.
	unanswered := 0
	// up tells that the console answered a line; pending that a switch
	// that boots may keep one typed; due is when the next one is typed
	// without an answer, and online that the console went online since
	// the last.
	up, pending, online := false, false, false
	var due time.Time
	for step := 0; ; step++ {
		text, err := s.exchange(ctx, typed)
		if err != nil {
			return s.fail(fmt.Errorf("waiting for a prompt: %w", err))
		}
		shown := strings.TrimSpace(text) != ""
		if typed != "" {
			unanswered++
			pending, online, due = true, false, time.Now().Add(c.BootQuiet)
		}
		if unanswered > 0 && shown {
			unanswered--
		}
		if c.answers(text) {
			up = true
		}
		if up || strings.Contains(text, c.KernelMark) {
			pending = false
		}
		last := lastLine(text)
		host, mode, prompt := parsePrompt(last)
		switch {
		case s.quiet != nil && step >= maxSteps:
			return s.fail(fmt.Errorf("no prompt: the console shows %q", last))
		case step == 0, typed == keyBreak, typed == keyQuit:
			// What stands there is not a line of its own yet.
			typed = keyKill + enter
			continue
		case strings.Contains(last, c.PagerMark):
			// Ctrl+C or Q cancels the display, Space shows its next page.
			pagers++
			typed = map[int]string{1: keyBreak, 2: keyQuit}[pagers]
			if typed == "" {
				typed = keyPage
			}
			continue
		case strings.TrimSpace(last) == c.BootMonitorPrompt:
			return s.fail(fmt.Errorf("%w: the switch stands at its boot monitor (%q), which the session does not boot; boot it by hand", ErrMode, last))
		case prompt:
			s.host, s.mode = host, mode
			// The prompt may stand behind what erased a line.
			s.strays, s.stray = unanswered, "\n"+strings.TrimLeft(last, " ")
			return nil
		case c.nameQuestion(last):
			if s.opts.Console.User == "" {
				return s.fail(fmt.Errorf("%w: the console asks for a user name (%q) and none is set", ErrLogin, last))
			}
			if logins++; logins > maxLogins {
				return s.fail(fmt.Errorf("%w: the console asks for the user name again: it refuses the login", ErrLogin))
			}
			typed = s.opts.Console.User + enter
			continue
		case passwordPrompt(last):
			if s.opts.Console.Password == "" {
				return s.fail(fmt.Errorf("%w: the console asks for a password (%q) and none is set", ErrLogin, last))
			}
			if s.opts.Console.User == "" {
				if logins++; logins > maxLogins {
					return s.fail(fmt.Errorf("%w: the console asks for the password again: it refuses the login", ErrLogin))
				}
			}
			s.keep(s.opts.Console.Password)
			typed = s.opts.Console.Password + enter
			continue
		}
		typed = enter
		if s.quiet != nil {
			if shown {
				silent = 0
				continue
			}
			// Nothing came for the empty line.
			if silent++; silent > 1 {
				return s.fail(fmt.Errorf("no prompt after an empty line: %w", ErrSilent))
			}
			continue
		}
		switch {
		case strings.Contains(text, c.OnlineMark):
			if !pending {
				continue
			}
			// The switch acts on the line it kept.
			online, due = true, time.Now().Add(c.KeptWait)
		case up && shown:
			continue
		case shown && !online:
			due = time.Now().Add(c.BootQuiet)
		}
		select {
		case c, ok := <-s.chunks:
			// The console prints: it is read before a line is typed.
			if ok {
				s.held = append(s.held, c...)
			}
			typed = ""
		case <-time.After(time.Until(due)):
		case <-ctx.Done():
			return s.fail(fmt.Errorf("waiting for a prompt: %w: the console shows %q", ctx.Err(), last))
		}
	}
}

// answers reports whether text holds what a console that is up shows for
// an empty line: a prompt, a login question, a paged display, or a line
// that asks for Enter, as "Press Enter key to login" does. The messages of
// a boot and a notice are none.
func (c *ConsoleDialect) answers(text string) bool {
	for l := range strings.SplitSeq(text, "\n") {
		l = strings.TrimSpace(l)
		if _, _, prompt := parsePrompt(l); prompt || c.nameQuestion(l) || passwordPrompt(l) ||
			strings.Contains(l, c.PagerMark) || c.PressEnter.MatchString(l) {
			return true
		}
	}
	return false
}

// keep tells a stream that keeps secrets of one.
func (s *Session) keep(secret string) {
	if k, ok := s.rw.(secretKeeper); ok {
		k.Secret(secret)
	}
}

// exchange types keys, if any, and returns what the console sends until it
// is silent, without the log messages in it.
func (s *Session) exchange(ctx context.Context, keys string) (string, error) {
	if keys != "" {
		if err := s.write(ctx, keys); err != nil {
			return "", err
		}
	}
	var raw strings.Builder
	raw.WriteString(normalize(s.takeHeld()))
	mark := ""
	if s.d.Console != nil {
		mark = s.d.Console.LogMark
	}
	text := func() string {
		if mark == "" {
			return raw.String()
		}
		text, _ := unlogged(raw.String(), mark)
		return text
	}
	quiet := s.silence()
	defer quiet.stop()
	for {
		select {
		case c, ok := <-s.chunks:
			if !ok {
				return text(), s.closed()
			}
			raw.WriteString(normalize(c))
			quiet.reset()
		case <-quiet.C:
			return text(), nil
		case <-ctx.Done():
			return text(), ctx.Err()
		}
	}
}

// idle takes what the console printed since the last prompt, before a line
// is typed: nothing asked for it, so it is no part of the answer to come.
// Where the stream cannot tell silence, only output that is there already
// makes the session wait for the rest of it.
func (s *Session) idle(ctx context.Context) {
	text := normalize(s.takeHeld())
	if s.quiet == nil {
		select {
		case c, ok := <-s.chunks:
			if !ok {
				// The next read finds the end.
				return
			}
			text += normalize(c)
		default:
			if text == "" {
				return
			}
		}
	}
	s.overheard(ctx, text)
}

// overheard reads on after text until the console is silent, and returns
// and logs what it printed: no command waits for an answer.
func (s *Session) overheard(ctx context.Context, text string) string {
	quiet := s.silence()
	defer quiet.stop()
	for heard := true; heard; {
		select {
		case c, ok := <-s.chunks:
			if heard = ok; ok {
				text += normalize(c)
				quiet.reset()
			}
		case <-quiet.C:
			heard = false
		case <-ctx.Done():
			heard = false
		}
	}
	if shown := strings.TrimSpace(text); shown != "" {
		s.log.Warn("the console printed while no command ran", "text", shown)
	}
	return text
}

// unasked logs the lines the console printed between a typed line and its
// echo.
func (s *Session) unasked(text string) {
	for l := range strings.SplitSeq(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			s.log.Warn("the console printed before the echo of a command", "text", l)
		}
	}
}

// solicited is the lines of an answer without the notices that logs, the
// log messages the console printed with it, repeat (repeated).
func (s *Session) solicited(lines, logs []string) []string {
	if len(logs) == 0 {
		return lines
	}
	out := lines[:0:0]
	for i, l := range lines {
		if i < len(lines)-1 && s.repeated(l, logs) {
			s.log.Warn("the console printed a notice during a command", "text", l)
			continue
		}
		out = append(out, l)
	}
	return out
}

// unnoticed is the output of a config line without the notices whose log
// message came after the prompt. It listens for those until the console
// is silent, and only where a line of out is of no known kind, which
// fails the config line.
func (s *Session) unnoticed(ctx context.Context, out []string, notes []*regexp.Regexp) []string {
	unknown := func(l string) bool { return s.d.unknownLine(strings.TrimSpace(l), notes) }
	if !slices.ContainsFunc(out, unknown) {
		return out
	}
	_, logs := unlogged(s.overheard(ctx, normalize(s.takeHeld())), s.d.Console.LogMark)
	kept := out[:0:0]
	for _, l := range out {
		if unknown(l) && s.repeated(l, logs) {
			s.log.Warn("the console printed a notice during a command", "text", l)
			continue
		}
		kept = append(kept, l)
	}
	return kept
}

// repeated reports whether line is a notice of the switch and no output
// of a command: one of logs, the log messages printed with it, ends with
// the same text after the host name, or after LogSystem behind that. A
// line that reads as an error is never one.
func (s *Session) repeated(line string, logs []string) bool {
	line = strings.TrimSpace(line)
	if line == "" || s.d.ErrorLine(line) {
		return false
	}
	return slices.ContainsFunc(logs, func(m string) bool {
		before, ok := strings.CutSuffix(strings.TrimSpace(m), line)
		before = strings.TrimSuffix(before, s.d.Console.LogSystem)
		return ok && strings.HasSuffix(before, s.host+" ")
	})
}

// leave logs the console out before the stream closes, so that the next one
// at the cable finds no privileged session: out of config mode with "end",
// then "exit" until one was typed in user EXEC or no prompt answers, which
// is taken for logged out. A session that failed first ends what the
// console is in the middle of with Ctrl+C. It types nothing where the
// session never saw a prompt, as on a switch that boots, or after a reload.
func (s *Session) leave() {
	if s.opts.Console == nil || s.host == "" || s.left {
		return
	}
	s.left = true
	ctx, cancel := context.WithTimeout(context.Background(), min(s.opts.Timeout, leaveTimeout))
	defer cancel()
	mode, prompt := s.mode, s.broken == nil
	typed := func(keys string) bool {
		text, err := s.exchange(ctx, keys)
		// A console that showed a prompt echoes a line: silence without the
		// echo is an answer still to come, not a console logged out.
		for err == nil && s.quiet == nil && strings.HasSuffix(keys, enter) && keys != keyKill+enter && strings.TrimSpace(text) == "" {
			text, err = s.exchange(ctx, "")
		}
		if err != nil {
			s.log.Warn("the console may be left logged in", "error", err)
			return false
		}
		_, mode, prompt = parsePrompt(lastLine(text))
		return true
	}
	if !prompt && (!typed(keyBreak) || !typed(keyKill+enter)) {
		return
	}
	for range maxExits {
		if !prompt {
			return
		}
		keys, last := s.d.Exit, mode == ModeUser
		if isConfig(mode) {
			keys = s.d.End
		}
		if !typed(keys+enter) || last {
			return
		}
	}
	s.log.Warn("the console is left logged in: it still shows a prompt", "mode", mode)
}

// Reload reloads the switch at once, from privileged EXEC, into its saved
// configuration. It answers each question the switch asks so that the
// reload goes on; one about a configuration that is not saved so that it
// ends, and fails, unless discard says that what is not saved may be lost.
// The session ends with the reload: a console goes on with the messages of
// the boot, which a new session waits out.
func (s *Session) Reload(ctx context.Context, discard bool) error {
	if err := s.needPrivileged(); err != nil {
		return fmt.Errorf("%q: %w", s.d.Reload, err)
	}
	lines, err := s.send(ctx, s.d.Reload, true, nil, s.promptedOrAsked)
	if err != nil {
		return err
	}
	text := strings.Join(lines, "\n")
	if s.prompted(text) {
		out := s.reply(lines)
		return fmt.Errorf("%q: %w: the switch asks nothing: %s", s.d.Reload, ErrRejected, strings.TrimSpace(joinLines(out)))
	}
	question := strings.TrimSpace(strings.Join(lines, " "))
	for range maxQuestions {
		q, asked := s.d.question(text)
		if !asked {
			break
		}
		// What follows the answer is the reload, the end of the stream, or
		// another question.
		settle, cancel := context.WithTimeout(ctx, 2*s.opts.Settle)
		if q.Unsaved && !discard {
			_, _ = s.exchange(settle, q.Abort)
			cancel()
			_ = s.fail(fmt.Errorf("%q: answered a question so that the reload ends", s.d.Reload))
			return fmt.Errorf("%q: %w: the switch asks %q, which was answered so that the reload ends", s.d.Reload, ErrRejected, question)
		}
		text, _ = s.exchange(settle, q.Proceed)
		cancel()
		question = strings.TrimSpace(text)
	}
	s.left = true
	_ = s.fail(errReloading)
	return nil
}
