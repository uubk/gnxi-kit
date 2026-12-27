package session

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Status is how the switch answered a config line.
type Status int

const (
	StatusOK Status = iota
	StatusWarning
	StatusError
)

func (s Status) String() string {
	switch s {
	case StatusOK:
		return "ok"
	case StatusWarning:
		return "warning"
	default:
		return "error"
	}
}

// Move is what a config line must do to the CLI mode.
type Move int

const (
	// MoveAny accepts the mode as it is after the line.
	MoveAny Move = iota
	// MoveStay requires the mode the CLI was in before the line.
	MoveStay
	// MoveChange requires another mode than before the line, for a line
	// that enters or leaves a mode whose name is not known.
	MoveChange
)

// Line is a config line to type.
type Line struct {
	Text string
	// Mode is the mode the line must leave the CLI in; empty accepts any
	// config mode.
	Mode Mode
	// Move is checked as well as Mode.
	Move Move
	// Notes match the lines of output, besides warnings, that the line may
	// print when it succeeds.
	Notes []*regexp.Regexp
	// Continuation is the lines typed after Text without a prompt between:
	// the switch answers Text by asking for them, and shows the prompt
	// after the last.
	Continuation []string
	// Secrets are the secret values the lines hold. Logs, results and
	// errors name a line that holds one by a label and show its output
	// with them masked; a stream that keeps secrets is told each.
	Secrets []string
	// Asks tells that the switch asks before it runs the line: the
	// question is answered so that it does. A question of a line without
	// it is answered so that the line ends, and the line fails.
	Asks bool
	// Renames tells that the line changes the host name in the prompt, to
	// Host, or to a name the switch picks when Host is empty.
	Renames bool
	Host    string
}

// label is how logs, results and errors name the line.
func (l Line) label() string { return label(l.Text, l.Secrets) }

// Result is the switch's answer to a config line.
type Result struct {
	Line   string
	Output string
	// Mode is the mode of the prompt after the line.
	Mode   Mode
	Status Status
}

// LineError reports the config line Configure stopped at.
type LineError struct {
	// Index is the position of the line in the lines given to Configure.
	Index int
	// Line is the line, or a placeholder for one that holds a secret.
	Line string
	// Err is ErrRejected, ErrMode, or why the session failed.
	Err error
}

func (e *LineError) Error() string {
	return fmt.Sprintf("config line %d %q: %v", e.Index, e.Line, e.Err)
}

func (e *LineError) Unwrap() error { return e.Err }

// Exec runs an EXEC command in privileged EXEC and returns its output, one
// "\n"-terminated line per line, without echo and prompt.
func (s *Session) Exec(ctx context.Context, command string) (string, error) {
	return s.exec(ctx, command, nil)
}

// ExecWithin is Exec bounded by timeout in place of Options.Timeout, for a
// command that works for long, as one that hashes a file.
func (s *Session) ExecWithin(ctx context.Context, command string, timeout time.Duration) (string, error) {
	defer func(t time.Duration) { s.opts.Timeout = t }(s.opts.Timeout)
	s.opts.Timeout = timeout
	return s.Exec(ctx, command)
}

// RunningConfig returns the running configuration from its first line
// after the header to its last line. The session waits for the prompt
// after the last line of a configuration, and the blank line the switch
// prints after it, so a banner that holds the prompt does not end the
// configuration early.
func (s *Session) RunningConfig(ctx context.Context) (string, error) {
	text, err := s.exec(ctx, s.d.ShowRunning, func(text string) bool {
		if !s.prompted(text) {
			return false
		}
		body := strings.TrimRight(text[:strings.LastIndexByte(text, '\n')], " \r\n")
		return lastLine(body) == s.d.ConfigEnd
	})
	if err == nil {
		err = s.unbroken(s.d.ShowRunning, text)
	}
	return s.configBody(text), err
}

// unbroken fails a configuration read on a console that holds the mark of
// a log message: one the session could not take out whole, so that the
// line it stands in is not the switch's.
func (s *Session) unbroken(command, text string) error {
	if s.opts.Console == nil || !strings.Contains(text, s.d.Console.LogMark) {
		return nil
	}
	return fmt.Errorf("%q: %w: a log message of the console stands in the configuration", command, errSync)
}

func (s *Session) exec(ctx context.Context, command string, done func(text string) bool) (string, error) {
	if err := s.needPrivileged(); err != nil {
		return "", fmt.Errorf("%q: %w", command, err)
	}
	out, err := s.command(ctx, command, done)
	if err != nil {
		return "", err
	}
	text := joinLines(out)
	if s.mode != ModePrivileged {
		return text, fmt.Errorf("%q: %w: %s", command, ErrMode, s.mode)
	}
	if msg, ok := s.d.Rejected(out); ok {
		return text, fmt.Errorf("%q: %w: %s", command, ErrRejected, msg)
	}
	return text, nil
}

// EnterConfig moves from privileged EXEC to config mode.
func (s *Session) EnterConfig(ctx context.Context) error {
	_, err := s.Enter(ctx, s.d.Configure)
	return err
}

// Enter moves from privileged EXEC to config mode with command, a form of
// the dialect's Configure, and returns what the switch prints for it.
func (s *Session) Enter(ctx context.Context, command string) (string, error) {
	if err := s.needPrivileged(); err != nil {
		return "", fmt.Errorf("%q: %w", command, err)
	}
	out, err := s.command(ctx, command, nil)
	if err != nil {
		return "", err
	}
	text := joinLines(out)
	if s.mode != ModeConfig {
		return text, fmt.Errorf("%q: %w: %s: %s", command, ErrMode, s.mode, strings.Join(out, " "))
	}
	return text, nil
}

// ExitConfig returns from any config mode to privileged EXEC.
func (s *Session) ExitConfig(ctx context.Context) error {
	if !isConfig(s.mode) {
		return fmt.Errorf("%q: %w: %s", s.d.End, ErrMode, s.mode)
	}
	out, err := s.command(ctx, s.d.End, nil)
	if err != nil {
		return err
	}
	if s.mode != ModePrivileged {
		return fmt.Errorf("%q: %w: %s: %s", s.d.End, ErrMode, s.mode, strings.Join(out, " "))
	}
	return nil
}

// Configure types lines one at a time in config mode. It stops at the first
// line the switch answers with an error, or that leaves the CLI in a mode
// other than the line's Mode and Move ask for, or outside config mode: a rejected
// mode-entering command leaves the CLI in the outer mode, where the next lines
// would run. The results cover the lines typed, the failing one included.
func (s *Session) Configure(ctx context.Context, lines []Line) ([]Result, error) {
	if !isConfig(s.mode) {
		return nil, fmt.Errorf("configure: %w: %s", ErrMode, s.mode)
	}
	results := make([]Result, 0, len(lines))
	for i, l := range lines {
		before := s.mode
		var out []string
		var err error
		switch {
		case l.Renames:
			out, err = s.commandRenaming(ctx, l)
		case len(l.Continuation) > 0:
			out, err = s.continued(ctx, l)
		default:
			out, err = s.asking(ctx, l)
		}
		if err != nil {
			return results, &LineError{Index: i, Line: l.label(), Err: err}
		}
		if s.opts.Console != nil {
			out = s.unnoticed(ctx, out, l.Notes)
		}
		r := Result{Line: l.label(), Output: mask(joinLines(out), l.Secrets), Mode: s.mode, Status: s.d.Classify(out, l.Notes)}
		results = append(results, r)
		switch {
		case r.Status == StatusError:
			return results, &LineError{Index: i, Line: l.label(), Err: fmt.Errorf("%w: %s", ErrRejected, strings.TrimSpace(r.Output))}
		case !isConfig(r.Mode), l.Mode != "" && !l.Mode.Matches(r.Mode):
			return results, &LineError{Index: i, Line: l.label(), Err: fmt.Errorf("%w: %s, want %s", ErrMode, r.Mode, l.Mode)}
		case l.Move == MoveStay && r.Mode != before:
			return results, &LineError{Index: i, Line: l.label(), Err: fmt.Errorf("%w: %s, want it to stay %s", ErrMode, r.Mode, before)}
		case l.Move == MoveChange && r.Mode == before:
			return results, &LineError{Index: i, Line: l.label(), Err: fmt.Errorf("%w: still %s", ErrMode, r.Mode)}
		case l.Renames && l.Host != "" && s.host != s.prefix()+l.Host:
			return results, &LineError{Index: i, Line: l.label(), Err: fmt.Errorf("%w: the prompt shows %q, want %q", ErrMode, s.host, s.prefix()+l.Host)}
		}
	}
	return results, nil
}

// WriteMemory saves the running configuration, from privileged EXEC.
func (s *Session) WriteMemory(ctx context.Context) error {
	var done func(text string) bool
	if s.d.SaveDone != "" {
		// The save goes on after the prompt only where the switch printed
		// nothing before it; an answer before it, as a refusal, ends there.
		done = func(text string) bool {
			if !s.prompted(text) {
				return false
			}
			lines := strings.Split(text, "\n")
			return slices.ContainsFunc(lines[:len(lines)-1], func(l string) bool {
				l = strings.TrimSpace(l)
				return l == s.d.SaveDone || l != "" && l != s.d.WriteMemory
			})
		}
	}
	_, err := s.exec(ctx, s.d.WriteMemory, done)
	return err
}

// ScheduleReload makes the switch reload from its saved configuration after
// d, rounded up to whole minutes, from privileged EXEC. It returns the time
// asked for.
func (s *Session) ScheduleReload(ctx context.Context, d time.Duration) (time.Duration, error) {
	return s.ScheduleReloadFrom(ctx, d, "")
}

// ScheduleReloadFrom is ScheduleReload with the image to boot, as the
// dialect names one. An empty image leaves the choice to the switch. What
// the running configuration holds unsaved is lost with the reload.
func (s *Session) ScheduleReloadFrom(ctx context.Context, d time.Duration, image string) (time.Duration, error) {
	if d <= 0 || d > s.d.MaxReload {
		return 0, fmt.Errorf("reload: %v is not between a minute and %v", d, s.d.MaxReload)
	}
	m := int((d + time.Minute - 1) / time.Minute)
	_, err := s.Ask(ctx, s.d.ScheduleReload(m, image), true)
	return time.Duration(m) * time.Minute, err
}

// CancelReload cancels a scheduled reload, from privileged EXEC.
func (s *Session) CancelReload(ctx context.Context) error {
	_, err := s.Exec(ctx, s.d.CancelReload)
	return err
}

func (s *Session) needPrivileged() error {
	if s.mode != ModePrivileged {
		return fmt.Errorf("%w: %s, need %s", ErrMode, s.mode, ModePrivileged)
	}
	return nil
}

// Classify judges the output of a config line. A config command that succeeds
// prints nothing, a warning, or a note given for it, so output of any other
// kind is an error. A line that reads as an error is one unless a note
// matches it.
func (d *Dialect) Classify(out []string, notes []*regexp.Regexp) Status {
	status := StatusOK
	for _, l := range out {
		l = strings.TrimSpace(l)
		switch {
		case l == "", noted(l, notes):
			// A note may look like an error: the ICX6430 prints "Error :UDP
			// Port 67 is not programmed" for a DHCP server it stops.
		case d.ErrorLine(l), d.unknownLine(l, notes):
			return StatusError
		default:
			status = StatusWarning
		}
	}
	return status
}

func noted(l string, notes []*regexp.Regexp) bool {
	return slices.ContainsFunc(notes, func(n *regexp.Regexp) bool { return n.MatchString(l) })
}

// unknownLine reports whether a line of config output, without blanks
// around it, is of no kind a config command prints: an error only because
// a command that succeeds prints no such line.
func (d *Dialect) unknownLine(l string, notes []*regexp.Regexp) bool {
	return l != "" && !noted(l, notes) && !d.ErrorLine(l) && !d.WarningLine(l)
}

// Rejected finds an error line in the output of an EXEC command. Unlike a
// config command, an EXEC command prints text when it succeeds, so only a
// line known as an error counts.
func (d *Dialect) Rejected(out []string) (string, bool) {
	for _, l := range out {
		if l = strings.TrimSpace(l); d.ErrorLine(l) {
			return l, true
		}
	}
	return "", false
}

func joinLines(lines []string) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}
