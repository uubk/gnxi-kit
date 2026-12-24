package session

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrUnknownOutput reports output a show command is not known to print.
var ErrUnknownOutput = errors.New("output not recognised")

// StartupConfig returns the saved configuration from its first line after
// the header. It ends at the prompt, not at the last line of a
// configuration: a switch that never saved may print none.
func (s *Session) StartupConfig(ctx context.Context) (string, error) {
	text, err := s.Exec(ctx, s.d.ShowStartup)
	if err == nil {
		err = s.unbroken(s.d.ShowStartup, text)
	}
	return s.configBody(text), err
}

// configBody is a configuration listing without the header lines, and the
// "!" and blank lines around them, before its first line, and without the
// blank lines after its last.
func (s *Session) configBody(text string) string {
	lines := strings.SplitAfter(text, "\n")
	start := 0
	for ; start < len(lines); start++ {
		l := strings.TrimRight(lines[start], " \n")
		if l != "" && l != "!" && !s.d.ConfigHeader(l) {
			break
		}
	}
	body := strings.TrimRight(strings.Join(lines[start:], ""), "\n")
	if body == "" {
		return ""
	}
	return body + "\n"
}

// Version is what the switch says of its hardware and software, and how
// long it has run (ParseUptime). An error of ErrUnknownOutput tells that
// the output holds no uptime.
func (s *Session) Version(ctx context.Context) (text string, uptime time.Duration, err error) {
	text, err = s.Exec(ctx, s.d.ShowVersion)
	if err != nil {
		return text, 0, err
	}
	d, ok := ParseUptime(text)
	if !ok {
		return text, 0, fmt.Errorf("%q: %w: no uptime", s.d.ShowVersion, ErrUnknownOutput)
	}
	return text, d, nil
}

// Reload is a reload the switch tells of.
type Reload struct {
	// Scheduled tells that a reload is scheduled, In from now.
	Scheduled bool
	In        time.Duration
}

// ShowReload reads the scheduled reload.
func (s *Session) ShowReload(ctx context.Context) (Reload, error) {
	out, err := s.Exec(ctx, s.d.ShowReload)
	if err != nil {
		return Reload{}, err
	}
	r, ok := ParseReload(out)
	if !ok {
		return Reload{}, fmt.Errorf("%q: %w: %q", s.d.ShowReload, ErrUnknownOutput, strings.TrimSpace(out))
	}
	return r, nil
}

var (
	// uptimeRE finds an uptime in "show version": FastIron 08.0.30 prints
	// "STACKID 1 system uptime is 2 minute(s) 35 second(s)" for each unit
	// (command reference p.1527), IOS 15.2(7)E9 "sw uptime is 1 week, 2
	// days, 3 hours, 4 minutes".
	uptimeRE = regexp.MustCompile(`(?im)\buptime is (.*)$`)
	// spanRE is a number of a unit of time, as "2 minute(s)" or "3 days".
	spanRE = regexp.MustCompile(`(?i)\b([0-9]+) ?(year|week|day|hour|minute|min|second|sec)s?\b`)
	// noReloadRE is the answer of "show reload" with none scheduled.
	noReloadRE = regexp.MustCompile(`(?i)\bno (scheduled )?reload\b|\bnot scheduled\b`)
	reloadRE   = regexp.MustCompile(`(?i)\breload\b`)
)

const day = 24 * time.Hour

var spanUnits = map[string]time.Duration{
	"year": 365 * day, "week": 7 * day, "day": day, "hour": time.Hour, "minute": time.Minute, "min": time.Minute, "second": time.Second, "sec": time.Second,
}

// ParseUptime reads the uptime "show version" prints. A stack prints one per
// unit; the longest is the stack's.
func ParseUptime(text string) (time.Duration, bool) {
	var longest time.Duration
	found := false
	for _, m := range uptimeRE.FindAllStringSubmatch(text, -1) {
		if d, ok := span(m[1]); ok {
			longest, found = max(longest, d), true
		}
	}
	return longest, found
}

// ParseReload reads what "show reload" prints. An ICX6430 on 08.0.30u
// prints "No scheduled reload" and "Reload will start 0 days 0 hours 29
// minutes 56 seconds from now"; a 3560-CX on IOS 15.2(7)E9 "No reload is
// scheduled." and "Reload scheduled for 16:46:12 UTC Wed Dec 23 2026 (in 10
// minutes) by infra on vty0 (192.0.2.1)". Beyond these, a text that says
// "no reload" or "not scheduled" is taken for none, and one that names a
// reload and a time for one that runs after that time.
func ParseReload(text string) (Reload, bool) {
	switch d, ok := span(text); {
	case noReloadRE.MatchString(text):
		return Reload{}, true
	case ok && reloadRE.MatchString(text):
		return Reload{Scheduled: true, In: d}, true
	}
	return Reload{}, false
}

// span adds up the spans of time in text.
func span(text string) (time.Duration, bool) {
	ms := spanRE.FindAllStringSubmatch(text, -1)
	var d time.Duration
	for _, m := range ms {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return 0, false
		}
		d += time.Duration(n) * spanUnits[strings.ToLower(m[2])]
	}
	return d, len(ms) > 0
}
