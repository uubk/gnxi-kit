package syslog

import (
	"testing"
	"time"
	"unicode/utf8"
)

var cet = time.FixedZone("CET", 3600)

// datagrams are those of TestParse, for FuzzParse to start from.
var cases = []struct {
	name string
	data string
	now  time.Time // zero for the now of the tests
	want Message
}{
	{"an ICX, as assumed", "<189>Dec 12 09:59:58 switch-1 System: Interface ethernet 1/1/2, state up", time.Time{}, Message{
		Facility: 23, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), Host: "switch-1", App: "System",
		Text: "Interface ethernet 1/1/2, state up"}},
	{"RFC 3164 with a process", "<34>Oct  1 22:14:15 mymachine su[230]: 'su root' failed", time.Time{}, Message{
		Facility: 4, Severity: 2, Time: time.Date(2026, 10, 1, 22, 14, 15, 0, cet), Host: "mymachine", App: "su", ProcID: "230",
		Text: "'su root' failed"}},
	{"RFC 3164 with a day of two digits and a zero", "<34>Oct 01 22:14:15 h a: x", time.Time{}, Message{
		Facility: 4, Severity: 2, Time: time.Date(2026, 10, 1, 22, 14, 15, 0, cet), Host: "h", App: "a", Text: "x"}},
	{"a timestamp of the year before", "<13>Dec 31 23:59:58 h a: x", time.Date(2027, 1, 1, 0, 0, 5, 0, cet), Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 31, 23, 59, 58, 0, cet), Host: "h", App: "a", Text: "x"}},
	{"a timestamp of the year after", "<13>Jan  1 00:00:03 h a: x", time.Date(2026, 12, 31, 23, 59, 58, 0, cet), Message{
		Facility: 1, Severity: 5, Time: time.Date(2027, 1, 1, 0, 0, 3, 0, cet), Host: "h", App: "a", Text: "x"}},
	{"a timestamp of eleven months ago", "<13>Jan 12 10:00:00 h a: x", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 1, 12, 10, 0, 0, 0, cet), Host: "h", App: "a", Text: "x"}},
	{"a timestamp a little ahead", "<13>Dec 12 10:00:30 h a: x", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 10, 0, 30, 0, cet), Host: "h", App: "a", Text: "x"}},
	{"Feb 29 in a leap year", "<13>Feb 29 10:00:00 h a: x", time.Date(2028, 3, 1, 10, 0, 0, 0, cet), Message{
		Facility: 1, Severity: 5, Time: time.Date(2028, 2, 29, 10, 0, 0, 0, cet), Host: "h", App: "a", Text: "x"}},
	{"Feb 29 in a non-leap year is no RFC 3164 date", "<13>Feb 29 10:00:00 h a: x", time.Date(2026, 3, 1, 10, 0, 0, 0, cet), Message{
		Facility: 1, Severity: 5, Text: "Feb 29 10:00:00 h a: x"}},
	{"RFC 3164 without a tag", "<13>Dec 12 09:59:58 h message without tag", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), Host: "h", Text: "message without tag"}},
	{"a colon that ends no tag", "<13>Dec 12 09:59:58 h link is up: yes", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), Host: "h", Text: "link is up: yes"}},
	{"a tag without a text", "<13>Dec 12 09:59:58 h a:", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), Host: "h", App: "a"}},
	{"RFC 3164 without a host", "<13>Dec 12 09:59:58", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet)}},
	{"a tag and no host", "<189>Dec 12 09:59:58 System: Interface ethernet 1/1/2, state up", time.Time{}, Message{
		Facility: 23, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), App: "System", Text: "Interface ethernet 1/1/2, state up"}},
	{"a tag with a process and no host", "<34>Oct  1 22:14:15 su[230]: 'su root' failed", time.Time{}, Message{
		Facility: 4, Severity: 2, Time: time.Date(2026, 10, 1, 22, 14, 15, 0, cet), App: "su", ProcID: "230", Text: "'su root' failed"}},
	{"a tag alone", "<13>Dec 12 09:59:58 a:", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), App: "a"}},
	{"a host that is an IPv6 address", "<13>Dec 12 09:59:58 2001:db8::1 a: x", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), Host: "2001:db8::1", App: "a", Text: "x"}},
	{"a host that ends in colons", "<13>Dec 12 09:59:58 2001:db8:: a: x", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), Host: "2001:db8::", App: "a", Text: "x"}},
	{"a line break and a NUL at the end", "<13>Dec 12 09:59:58 h a: x\n\x00", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), Host: "h", App: "a", Text: "x"}},
	{"RFC 5424", `<165>1 2026-12-12T08:59:58.003Z switch-2 evntslog - ID47 [exampleSDID@32473 iut="3"] An application event`, time.Time{}, Message{
		Facility: 20, Severity: 5, Time: time.Date(2026, 12, 12, 8, 59, 58, 3000000, time.UTC), Host: "switch-2", App: "evntslog", MsgID: "ID47",
		Structured: `[exampleSDID@32473 iut="3"]`, Text: "An application event"}},
	{"RFC 5424 with a zone and a process", "<165>1 2026-12-12T09:59:58+01:00 h a 77 - - x", time.Time{}, Message{
		Facility: 20, Severity: 5, Time: time.Date(2026, 12, 12, 8, 59, 58, 0, time.UTC), Host: "h", App: "a", ProcID: "77", Text: "x"}},
	{"RFC 5424 with nothing", "<165>1 - - - - - - text", time.Time{}, Message{Facility: 20, Severity: 5, Text: "text"}},
	{"RFC 5424 without a text", "<165>1 - h - - - -", time.Time{}, Message{Facility: 20, Severity: 5, Host: "h"}},
	{"structured data with an escape", `<165>1 - h a - - [x y="a\]b"][z] msg`, time.Time{}, Message{
		Facility: 20, Severity: 5, Host: "h", App: "a", Structured: `[x y="a\]b"][z]`, Text: "msg"}},
	{"structured data alone", `<165>1 - h a - - [z]`, time.Time{}, Message{Facility: 20, Severity: 5, Host: "h", App: "a", Structured: `[z]`}},
	{"a byte order mark", "<165>1 - h a - - - \xef\xbb\xbfhello", time.Time{}, Message{Facility: 20, Severity: 5, Host: "h", App: "a", Text: "hello"}},
	{"a version that starts no RFC 5424", "<13>1 packet dropped on port 3", time.Time{}, Message{Facility: 1, Severity: 5, Text: "1 packet dropped on port 3"}},
	{"RFC 5424 cut short", "<13>1 - h a", time.Time{}, Message{Facility: 1, Severity: 5, Text: "1 - h a"}},
	{"structured data that does not end", `<13>1 - h a - - [x y="1`, time.Time{}, Message{Facility: 1, Severity: 5, Text: `1 - h a - - [x y="1`}},
	{"a priority and a text", "<13>no timestamp here", time.Time{}, Message{Facility: 1, Severity: 5, Text: "no timestamp here"}},
	{"the least priority", "<0>x", time.Time{}, Message{Text: "x"}},
	{"the greatest priority", "<191>x", time.Time{}, Message{Facility: 23, Severity: 7, Text: "x"}},
	{"a priority alone", "<13>", time.Time{}, Message{Facility: 1, Severity: 5}},
	{"no priority", "hello world", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true, Text: "hello world"}},
	{"a priority that is too great", "<192>x", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true, Text: "<192>x"}},
	{"a priority of four digits", "<0013>x", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true, Text: "<0013>x"}},
	{"a priority that is no number", "<1a>x", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true, Text: "<1a>x"}},
	{"an empty priority", "<>x", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true, Text: "<>x"}},
	{"a priority that does not end", "<13", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true, Text: "<13"}},
	{"nothing", "", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true}},
	{"line breaks alone", "\r\n", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true}},
	{"bytes that are no text", "\xff\xfe\x00\x01", time.Time{}, Message{Facility: -1, Severity: -1, Raw: true, Text: "\ufffd\x00\x01"}},
	{"a host that is no text", "<13>Dec 12 09:59:58 h\xff a: x", time.Time{}, Message{
		Facility: 1, Severity: 5, Time: time.Date(2026, 12, 12, 9, 59, 58, 0, cet), Host: "h\ufffd", App: "a", Text: "x"}},
}

func TestParse(t *testing.T) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			now := c.now
			if now.IsZero() {
				now = time.Date(2026, 12, 12, 10, 0, 0, 0, cet)
			}
			got := Parse([]byte(c.data), now)
			if !got.Time.Equal(c.want.Time) {
				t.Errorf("the time is %v, want %v", got.Time, c.want.Time)
			}
			got.Time, c.want.Time = time.Time{}, time.Time{}
			if got != c.want {
				t.Errorf("Parse(%q)\n gives %+v,\n  want %+v", c.data, got, c.want)
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	for _, c := range cases {
		f.Add([]byte(c.data))
	}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, cet)
	f.Fuzz(func(t *testing.T, data []byte) {
		m := Parse(data, now)
		for _, s := range []string{m.Text, m.Host, m.App, m.ProcID, m.MsgID, m.Structured} {
			if !utf8.ValidString(s) {
				t.Errorf("%q is no UTF-8", s)
			}
		}
		if m.Raw != (m.Facility == -1) || m.Raw != (m.Severity == -1) {
			t.Errorf("raw is %v with the facility %d and the severity %d", m.Raw, m.Facility, m.Severity)
		}
		if !m.Raw && (m.Facility < 0 || m.Facility > 23 || m.Severity < 0 || m.Severity > 7) {
			t.Errorf("the facility is %d and the severity %d", m.Facility, m.Severity)
		}
		if n := len(m.Text); n > 0 && (m.Text[n-1] == '\n' || m.Text[n-1] == 0) {
			t.Errorf("the text %q ends in a line break or a NUL", m.Text)
		}
	})
}
