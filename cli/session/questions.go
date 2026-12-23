package session

import (
	"context"
	"fmt"
	"strings"
)

// promptedOrAsked reports whether text ends in this session's prompt or in
// a question of the dialect.
func (s *Session) promptedOrAsked(text string) bool {
	if s.prompted(text) {
		return true
	}
	_, asked := s.d.question(text)
	return asked
}

// Ask runs an EXEC command that may ask questions before it runs, in
// privileged EXEC, and returns its output, the questions included. Each
// question is answered so that the command goes on; one about a
// configuration that is not saved so that it ends, and Ask fails, unless
// discard says that what is not saved may be lost.
func (s *Session) Ask(ctx context.Context, command string, discard bool) (string, error) {
	if err := s.needPrivileged(); err != nil {
		return "", fmt.Errorf("%q: %w", command, err)
	}
	lines, err := s.send(ctx, command, true, nil, s.promptedOrAsked)
	if err != nil {
		return "", err
	}
	var out []string
	for asked := 0; ; asked++ {
		text := strings.Join(lines, "\n")
		if s.prompted(text) {
			break
		}
		q, _ := s.d.question(text)
		question := strings.TrimSpace(strings.Join(lines, " "))
		out = append(out, lines...)
		if asked == maxQuestions {
			return joinLines(out), s.fail(fmt.Errorf("%q: the switch asks more than %d questions: %q", command, maxQuestions, question))
		}
		refuse := q.Unsaved && !discard
		keys := q.Proceed
		if refuse {
			keys = q.Abort
		}
		if lines, err = s.answer(ctx, command, keys); err != nil {
			return joinLines(out), err
		}
		if refuse {
			if !s.prompted(strings.Join(lines, "\n")) {
				return joinLines(out), s.fail(fmt.Errorf("%q: no prompt after a question answered so that the command ends", command))
			}
			s.reply(lines)
			return joinLines(out), fmt.Errorf("%q: %w: the switch asks %q, which was answered so that the command ends", command, ErrRejected, question)
		}
	}
	out = append(out, s.reply(lines)...)
	text := joinLines(out)
	if s.mode != ModePrivileged {
		return text, fmt.Errorf("%q: %w: %s", command, ErrMode, s.mode)
	}
	if msg, ok := s.d.Rejected(out); ok {
		return text, fmt.Errorf("%q: %w: %s", command, ErrRejected, msg)
	}
	return text, nil
}

// answer types keys, the answer to a question of command, and reads until
// the prompt or the next question. It returns the lines after the echo of
// the answer, where the switch echoes it.
func (s *Session) answer(ctx context.Context, command, keys string) ([]string, error) {
	ctx, cancel := s.bound(ctx)
	defer cancel()
	if err := s.write(ctx, keys); err != nil {
		return nil, s.fail(fmt.Errorf("%q: answering a question: %w", command, err))
	}
	if s.opts.OnTyped != nil {
		s.opts.OnTyped()
	}
	text, _, err := s.read(ctx, s.promptedOrAsked, func() bool { return false })
	if err != nil {
		return nil, s.fail(fmt.Errorf("%q: after the answer to a question: %w", command, err))
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 1 && strings.TrimSpace(lines[0]) == strings.TrimRight(keys, enter) {
		lines = lines[1:]
	}
	return lines, nil
}
