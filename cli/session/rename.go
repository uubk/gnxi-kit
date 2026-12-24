package session

import (
	"context"
	"fmt"
	"strings"
)

// prefix is what the prompt holds before the host name.
func (s *Session) prefix() string {
	for _, p := range s.d.Prefixes {
		if strings.HasPrefix(s.host, p) {
			return p
		}
	}
	return ""
}

// commandRenaming types a line that changes the host name in the prompt and
// returns the output between echo and prompt. The prompt may show l.Host,
// the name before (after a line the switch rejects), or, when l.Host is
// empty, any name: then the switch must stay silent for Settle after it, so
// that output which looks like a prompt is not taken for one.
func (s *Session) commandRenaming(ctx context.Context, l Line) ([]string, error) {
	prefix := s.prefix()
	prompt := func(line string) (string, Mode, bool) {
		host, mode, ok := parsePrompt(strings.TrimRight(line, " "))
		switch {
		case !ok:
		case host == s.host, l.Host != "" && host == prefix+l.Host, l.Host == "" && strings.HasPrefix(host, prefix):
			return host, mode, true
		}
		return "", "", false
	}
	prompted := func(text string) bool {
		_, _, ok := prompt(lastLine(text))
		return ok
	}
	lines, err := s.send(ctx, l.Text, true, l.Secrets, prompted)
	if err != nil {
		return nil, err
	}
	if l.Host == "" {
		if lines, err = s.settle(ctx, l.label(), strings.Join(lines, "\n"), prompted); err != nil {
			return nil, err
		}
	}
	host, mode, _ := prompt(lines[len(lines)-1])
	s.log.Debug("prompt", "host", host, "mode", mode)
	s.host, s.mode = host, mode
	return lines[:len(lines)-1], nil
}

// otherHost reports whether the last line of text reads as a prompt with
// this session's prefix and another host name.
func (s *Session) otherHost(text string) bool {
	host, _, ok := parsePrompt(lastLine(text))
	return ok && host != s.host && strings.HasPrefix(host, s.prefix())
}

// renamed ends a read that went silent at a line shaped like the prompt of
// another host name, as after others renamed the switch. Output can end that
// way for a moment too, so the session types an empty line: a switch at its
// prompt shows the prompt again, one still busy with the command first
// prints the rest of its output and its prompt. The prompt after the empty
// line names the host, and the text before that reply is what done must
// accept.
func (s *Session) renamed(ctx context.Context, text string, done func(text string) bool) (string, error) {
	// A switch still busy may take the line only after its output, which
	// is read meanwhile.
	written := s.startWrite(enter)
	full := text
	// Silence counts from when the line is written.
	quiet := s.silence()
	quiet.disarm()
	defer quiet.stop()
	for {
		select {
		case err := <-written:
			if err != nil {
				return "", err
			}
			written = nil
			quiet.reset()
		case c, ok := <-s.chunks:
			if !ok {
				return "", s.closed()
			}
			full += normalize(c)
			if written == nil {
				quiet.reset()
			}
		case <-quiet.C:
			cut := strings.LastIndexByte(full, '\n')
			host, _, ok := parsePrompt(lastLine(full))
			if cut < len(text) || !ok {
				if quiet.exact() {
					return "", fmt.Errorf("%w: silence after %q, and no prompt after an empty line", ErrSilent, lastLine(text))
				}
				quiet.reset()
				continue
			}
			old := s.host
			s.host = host
			if before := full[:cut]; done(before) {
				if host != old {
					s.log.Warn("the prompt shows another host name: the switch was renamed", "was", old, "now", host)
				}
				return before, nil
			}
			s.host = old
			return "", fmt.Errorf("%w: silence after %q, and %q after an empty line", errSync, lastLine(text), lastLine(full))
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// settle reads on after text until the switch has been silent for Settle
// with a prompt on the last line, and returns all lines.
func (s *Session) settle(ctx context.Context, label, text string, prompted func(text string) bool) ([]string, error) {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	quiet := s.silence()
	defer quiet.stop()
	for {
		select {
		case c, ok := <-s.chunks:
			if !ok {
				return nil, s.fail(fmt.Errorf("%q: %w", label, s.closed()))
			}
			text += normalize(c)
			quiet.reset()
		case <-quiet.C:
			if prompted(text) {
				return strings.Split(text, "\n"), nil
			}
			if quiet.exact() {
				return nil, s.fail(fmt.Errorf("%q: %w", label, ErrSilent))
			}
			quiet.reset()
		case <-ctx.Done():
			return nil, s.fail(fmt.Errorf("%q: waiting for a prompt: %w", label, ctx.Err()))
		}
	}
}
