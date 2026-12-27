package session

import (
	"errors"
	"regexp"
	"time"
)

// Dialect is what the CLI of one kind of switch types and prints: its
// commands, the lines it answers with, and the questions it asks.
type Dialect struct {
	// Enable enters privileged EXEC from user EXEC, Exit leaves a mode,
	// Configure enters config mode and End returns from any config mode
	// to privileged EXEC.
	Enable, Exit, Configure, End string
	// Disable leaves privileged EXEC for user EXEC on a switch where Exit
	// does not: IOS 15.2 ends the session at "exit" in privileged EXEC.
	// Empty where Exit does.
	Disable string
	// Setup is typed in privileged EXEC after login: what turns paging
	// off.
	Setup []string
	// The commands that print the running and the saved configuration,
	// the hardware and software, and the scheduled reload.
	ShowRunning, ShowStartup, ShowVersion, ShowReload string
	// WriteMemory saves the running configuration. SaveDone, where set, is
	// the line the switch prints when the save has ended, for a switch
	// that prints its prompt before it: where the switch prints nothing
	// before its prompt, WriteMemory waits for that line and the prompt
	// after it.
	WriteMemory, SaveDone string
	// Reload reloads at once, CancelReload cancels a scheduled reload,
	// and ScheduleReload is the command that reloads after minutes,
	// booting image where the CLI lets a reload name one.
	Reload, CancelReload string
	ScheduleReload       func(minutes int, image string) string
	// MaxReload is the longest time ScheduleReload takes.
	MaxReload time.Duration

	// Prefixes are what a prompt holds before the host name, as "SSH@";
	// a prompt may hold none.
	Prefixes []string
	// Nudge makes the login take the prompt from the answer to an empty
	// line: a banner without a line end stands before the first prompt.
	Nudge bool

	// ErrorLine and WarningLine report whether a line of output, without
	// blanks around it, is one the CLI prints for an error or a warning.
	ErrorLine, WarningLine func(line string) bool

	// ConfigHeader reports whether a line, without blanks at its end, is
	// one the CLI prints before a configuration; ConfigEnd is the last
	// line of a configuration.
	ConfigHeader func(line string) bool
	ConfigEnd    string

	// Questions are the questions the CLI asks before it runs a command;
	// the first that matches is the one asked.
	Questions []Question

	// Interrupt is the key that ends a probe.
	Interrupt string

	// Timed is the rollback the switch runs by itself; nil where its CLI
	// has none.
	Timed *Timed

	// KeyExchanges and HostKeyAlgorithms are the SSH algorithms offered to
	// a switch whose target names none; empty for the defaults of
	// x/crypto.
	KeyExchanges, HostKeyAlgorithms []string

	// Console is the dialect of a serial console; nil where the session
	// takes none.
	Console *ConsoleDialect
}

// Timed is a rollback the switch runs by itself: it keeps the configuration
// it holds when config mode is entered and returns to it, unless what was
// typed since is confirmed in time.
type Timed struct {
	// Configure enters config mode under a rollback that runs after
	// minutes, Confirm ends it and Revert runs it at once.
	Configure       func(minutes int) string
	Confirm, Revert string
	// Max is the longest time Configure takes.
	Max time.Duration
	// Kept reads from what Configure prints where the switch keeps the
	// configuration it returns to, and Restore is the command that returns
	// to what is kept there.
	Kept    func(output string) string
	Restore func(kept string) string
	// Delete is the command that deletes what is kept at kept, which the
	// switch leaves behind once the change is confirmed or rolled back.
	Delete func(kept string) string
	// None reports whether output tells that no rollback is pending, as
	// Confirm and Revert print it then.
	None func(output string) bool
	// Failed reports whether what Revert or Restore printed tells that the
	// switch is not back where it was.
	Failed func(output string) bool
}

// Question is a question the CLI asks in place of a prompt.
type Question struct {
	// Match matches the end of the line the CLI waits on, and About,
	// where set, the text of the question.
	Match, About *regexp.Regexp
	// Proceed are the keys that let the command go on, Abort those that
	// end it, each with the line end where the CLI takes one.
	Proceed, Abort string
	// Unsaved tells that the question is about a configuration that is
	// not saved, which Proceed loses.
	Unsaved bool
}

// ConsoleDialect is what a serial console prints for nobody in particular
// and asks before the CLI.
type ConsoleDialect struct {
	// NameQuestions end the line that asks for a user name, in lower
	// case.
	NameQuestions []string
	// PressEnter matches a line that asks for an empty line.
	PressEnter *regexp.Regexp
	// PagerMark is in the line a paged display stops at.
	PagerMark string
	// BootMonitorPrompt is the prompt of the boot monitor.
	BootMonitorPrompt string
	// LogMark starts a log message printed on the console, and LogSystem
	// stands between the host name and the text of one that repeats a
	// notice.
	LogMark, LogSystem string
	// OnlineMark is in the last line of a boot, after which the console
	// takes a line as any console that is up; KernelMark is in the line
	// that ends the boot code, before which what is typed goes nowhere.
	OnlineMark, KernelMark string
	// BootQuiet is how long a console that did not answer an empty line
	// must print nothing before it is typed another, and KeptWait how
	// long the switch may take, once online, to act on a line it kept.
	BootQuiet, KeptWait time.Duration
}

var errNoDialect = errors.New("no dialect")

// check reports what a session cannot do without.
func (d *Dialect) check(console bool) error {
	switch {
	case d == nil:
		return errNoDialect
	case d.Enable == "" || d.Exit == "" || d.Configure == "" || d.End == "" || d.ShowRunning == "" || d.ConfigEnd == "":
		return errors.New("dialect: a command is missing")
	case d.ErrorLine == nil || d.WarningLine == nil || d.ConfigHeader == nil:
		return errors.New("dialect: the kinds of lines are missing")
	case d.Timed != nil && (d.Timed.Configure == nil || d.Timed.Confirm == "" || d.Timed.Revert == "" || d.Timed.Kept == nil ||
		d.Timed.Restore == nil || d.Timed.Delete == nil || d.Timed.None == nil || d.Timed.Failed == nil):
		return errors.New("dialect: a part of the timed rollback is missing")
	case console && d.Console == nil:
		return errors.New("dialect: no serial console")
	}
	return nil
}

// question is the question text ends with, if any: text is what the CLI
// printed since the command or the last answer.
func (d *Dialect) question(text string) (Question, bool) {
	last := lastLine(text)
	for _, q := range d.Questions {
		if q.Match.MatchString(last) && (q.About == nil || q.About.MatchString(text)) {
			return q, true
		}
	}
	return Question{}, false
}
