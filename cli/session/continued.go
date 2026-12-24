package session

import (
	"context"
	"fmt"
	"strings"
)

// errNotAsked reports a line the switch answered with a prompt where it was
// to ask for the lines that follow it.
var errNotAsked = fmt.Errorf("%w: the switch shows a prompt instead of asking for the lines that follow", ErrRejected)

// continued types a line with continuation lines and returns the output
// between the first echo and the prompt. The switch answers the line with
// output that asks for the rest, then takes each line without a prompt,
// so the session reads only its echo; the prompt follows the last line.
func (s *Session) continued(ctx context.Context, l Line) ([]string, error) {
	lines, err := s.send(ctx, l.Text, true, l.Secrets, func(text string) bool {
		return s.prompted(text) || asked(text)
	})
	if err != nil {
		return nil, err
	}
	if s.prompted(strings.Join(lines, "\n")) {
		out := s.reply(lines)
		return out, fmt.Errorf("%w: %s", errNotAsked, mask(strings.TrimSpace(joinLines(out)), l.Secrets))
	}
	out := lines[:len(lines)-1]
	for i, line := range l.Continuation {
		var done func(string) bool
		if i < len(l.Continuation)-1 {
			done = func(string) bool { return true }
		}
		if lines, err = s.send(ctx, line, true, l.Secrets, done); err != nil {
			return nil, err
		}
		if done != nil {
			out = append(out, lines[:len(lines)-1]...)
		}
	}
	return append(out, s.reply(lines)...), nil
}

// asked reports whether text, after the echo, holds a whole line that is
// not blank: the switch's question.
func asked(text string) bool {
	lines := strings.Split(text, "\n")
	for _, l := range lines[1 : len(lines)-1] {
		if strings.TrimSpace(l) != "" {
			return true
		}
	}
	return false
}
