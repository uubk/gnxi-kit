package session

import "strings"

// echoStart is where the echo of the typed line starts in text, what came
// back for it so far, or -1 while text holds no whole line that echoes it.
// The echo is the first line; on a console it is the first line that
// echoes the typed one, after whole lines the console printed unasked.
func (s *Session) echoStart(text, line string) int {
	if s.opts.Console == nil {
		if strings.Contains(text, "\n") {
			return 0
		}
		return -1
	}
	want := strings.TrimRight(line, " ")
	for at := 0; ; {
		n := strings.IndexByte(text[at:], '\n')
		if n < 0 {
			return -1
		}
		if s.echoes(strings.TrimRight(text[at:at+n], " "), want) {
			return at
		}
		at += n + 1
	}
}

// echoes reports whether got is the echo of want: the same text, on a
// console also behind this session's prompt, which the switch may show
// again after what it printed unasked.
func (s *Session) echoes(got, want string) bool {
	if got == want {
		return true
	}
	if s.opts.Console == nil {
		return false
	}
	prompt, ok := strings.CutSuffix(got, want)
	if !ok {
		return false
	}
	_, ok = s.modeOf(prompt)
	return ok
}

// unstray takes the answers to the empty lines of the login that came after
// it off the front of text.
func (s *Session) unstray(text string) string {
	for range s.strays {
		rest, ok := strings.CutPrefix(text, s.stray)
		if !ok {
			break
		}
		text = rest
	}
	return text
}
