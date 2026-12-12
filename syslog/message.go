// Package syslog parses RFC 3164 and RFC 5424 messages and reads RFC 6587 streams.
package syslog

import (
	"strconv"
	"strings"
	"time"
)

// MaxSize is the most bytes of a datagram that are read, and of a message
// of a stream.
const MaxSize = 8192

const (
	maxPriority   = 191 // facility 23, severity 7
	severities    = 8
	replacement   = "\ufffd"
	byteOrderMark = "\ufeff"
	nilValue      = "-"               // an RFC 5424 field without a value
	version5424   = "1 "              // what follows the priority of RFC 5424
	stamp3164     = "Jan _2 15:04:05" // as long as the timestamps it reads
	maxTag        = 32
)

// Message is a syslog message. What it lacks is empty, zero, or -1.
type Message struct {
	Facility   int       // 0 to 23; -1 without a priority
	Severity   int       // 0 to 7; -1 without a priority
	Time       time.Time // zero without a timestamp
	Host       string
	App        string
	ProcID     string
	MsgID      string
	Structured string // the structured data of RFC 5424 as sent; "" for none
	Text       string // valid UTF-8, without a line break or NUL at its end
	Raw        bool   // no priority: Text is the whole datagram
}

// Parse reads a datagram as RFC 5424, else as RFC 3164, else as text.
// now gives a timestamp of RFC 3164 its year and its zone.
func Parse(data []byte, now time.Time) Message {
	s := strings.TrimRight(strings.ToValidUTF8(string(data), replacement), "\r\n\x00")
	pri, rest, ok := priority(s)
	if !ok {
		return Message{Facility: -1, Severity: -1, Text: s, Raw: true}
	}
	m := Message{Facility: pri / severities, Severity: pri % severities}
	if full, ok := rfc5424(m, rest); ok {
		return full
	}
	if full, ok := rfc3164(m, rest, now); ok {
		return full
	}
	m.Text = rest
	return m
}

// priority reads "<n>" at the start of s, with n of one to three digits.
func priority(s string) (pri int, rest string, ok bool) {
	if !strings.HasPrefix(s, "<") {
		return 0, "", false
	}
	end := strings.IndexByte(s, '>')
	if end < 2 || end > 4 {
		return 0, "", false
	}
	for _, c := range []byte(s[1:end]) {
		if c < '0' || c > '9' {
			return 0, "", false
		}
	}
	pri, _ = strconv.Atoi(s[1:end])
	if pri > maxPriority {
		return 0, "", false
	}
	return pri, s[end+1:], true
}

// rfc5424 reads what follows the priority as RFC 5424 into m.
func rfc5424(m Message, rest string) (Message, bool) {
	rest, ok := strings.CutPrefix(rest, version5424)
	if !ok {
		return m, false
	}
	// TIMESTAMP, HOSTNAME, APP-NAME, PROCID and MSGID.
	var fields [5]string
	for i := range fields {
		var found bool
		if fields[i], rest, found = strings.Cut(rest, " "); !found || fields[i] == "" {
			return m, false
		}
		if fields[i] == nilValue {
			fields[i] = ""
		}
	}
	if fields[0] != "" {
		at, err := time.Parse(time.RFC3339Nano, fields[0])
		if err != nil {
			return m, false
		}
		m.Time = at
	}
	sd, text, ok := structured(rest)
	if !ok {
		return m, false
	}
	m.Host, m.App, m.ProcID, m.MsgID = fields[1], fields[2], fields[3], fields[4]
	m.Structured, m.Text = sd, strings.TrimPrefix(text, byteOrderMark)
	return m, true
}

// structured splits s into the structured data it starts with, "" for the
// nil value, and the text after it.
func structured(s string) (sd, text string, ok bool) {
	end := 0
	if strings.HasPrefix(s, nilValue) {
		end = len(nilValue)
	} else {
		for end < len(s) && s[end] == '[' {
			n := element(s[end:])
			if n == 0 {
				return "", "", false
			}
			end += n
		}
		if end == 0 {
			return "", "", false
		}
		sd = s[:end]
	}
	switch {
	case end == len(s):
		return sd, "", true
	case s[end] == ' ':
		return sd, s[end+1:], true
	}
	return "", "", false
}

// element is the length of the element of structured data that s starts
// with, 0 for one that does not end. A "]" in a quoted value, or after a
// backslash there, does not end it.
func element(s string) int {
	quoted := false
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case !quoted && c == ']':
			return i + 1
		}
	}
	return 0
}

// rfc3164 reads what follows the priority as RFC 3164 into m: a timestamp,
// a host, and a text that may start with a tag.
func rfc3164(m Message, rest string, now time.Time) (Message, bool) {
	n := len(stamp3164)
	if len(rest) < n || (len(rest) > n && rest[n] != ' ') {
		return m, false
	}
	at, err := time.Parse(stamp3164, rest[:n])
	if err != nil {
		return m, false
	}
	year := now.Year()
	stamp := func() (time.Time, bool) {
		t := time.Date(year, at.Month(), at.Day(), at.Hour(), at.Minute(), at.Second(), 0, now.Location())
		return t, t.Month() == at.Month() && t.Day() == at.Day()
	}
	// A timestamp has no year. One that would lie more than a day ahead is
	// of the year before. One that would lie all but a day of a year back
	// is of the year after: the clock it is of is ahead, past the new year.
	guess, valid := stamp()
	switch {
	case guess.After(now.AddDate(0, 0, 1)):
		year--
		guess, valid = stamp()
	case guess.Before(now.AddDate(-1, 0, 1)):
		year++
		guess, valid = stamp()
	}
	if !valid {
		return m, false
	}
	m.Time = guess
	rest = strings.TrimPrefix(rest[n:], " ")
	// A first word that is a whole tag is no host.
	if first, _, _ := strings.Cut(rest, " "); !wholeTag(first) {
		m.Host, rest, _ = strings.Cut(rest, " ")
	}
	if app, pid, text, ok := tag(rest); ok {
		m.App, m.ProcID, m.Text = app, pid, text
	} else {
		m.Text = rest
	}
	return m, true
}

// tag splits s into the tag it starts with, "app:" or "app[pid]:", and the
// text after it.
func tag(s string) (app, pid, text string, ok bool) {
	n := 0
	for n < len(s) && n < maxTag && tagByte(s[n]) {
		n++
	}
	if n == 0 {
		return "", "", "", false
	}
	app, rest := s[:n], s[n:]
	if strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end < 0 || strings.ContainsRune(rest[:end], ' ') {
			return "", "", "", false
		}
		pid, rest = rest[1:end], rest[end+1:]
	}
	if rest, ok = strings.CutPrefix(rest, ":"); !ok {
		return "", "", "", false
	}
	return app, pid, strings.TrimPrefix(rest, " "), true
}

// wholeTag tells whether s is a tag and nothing after it.
func wholeTag(s string) bool {
	_, _, text, ok := tag(s)
	return ok && text == ""
}

func tagByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_-./", c) >= 0
}
