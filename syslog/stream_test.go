package syslog

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestReadStream(t *testing.T) {
	full := strings.Repeat("x", MaxSize)
	counted := strconv.Itoa(len(full)) + " " + full
	data := "first\r\n" + counted + counted + "last"
	if len(data) <= 2*streamBuffer {
		t.Fatalf("the stream has %d bytes", len(data))
	}
	var got []string
	if err := ReadStream(strings.NewReader(data), func(msg []byte) { got = append(got, string(msg)) }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"first", full, full, "last"}) {
		t.Errorf("unexpected messages: %q", got)
	}
}

// frames is what frame gives of buf, message after message, until it asks
// for more or fails.
func frames(t *testing.T, buf []byte, eof bool) (msgs []string, err error) {
	t.Helper()
	rest := buf
	for {
		n, msg, more, err := frame(rest, eof)
		if err != nil {
			return msgs, err
		}
		if more {
			return msgs, nil
		}
		if n <= 0 || n > len(rest) {
			t.Fatalf("frame takes %d of %d bytes", n, len(rest))
		}
		if len(msg) > 0 {
			off := cap(rest) - cap(msg)
			if off < 0 || off+len(msg) > n || &rest[off] != &msg[0] {
				t.Fatalf("the message %q is not within the %d bytes taken", msg, n)
			}
		}
		if msg != nil {
			msgs = append(msgs, string(msg))
		}
		rest = rest[n:]
	}
}

func TestFrame(t *testing.T) {
	line := func(n int) string { return strings.Repeat("a", n) }
	counted := func(n int) string { return strconv.Itoa(n) + " " + line(n) }
	for _, c := range []struct {
		name string
		buf  string
		eof  bool
		want []string
		err  bool
	}{
		{"two counted messages", "5 <13>a7 <13>b c", false, []string{"<13>a", "<13>b c"}, false},
		{"two lines", "<13>a\n<13>b\n", false, []string{"<13>a", "<13>b"}, false},
		{"a counted message then a line", "5 <13>a<13>b\n", false, []string{"<13>a", "<13>b"}, false},
		{"a counted message cut after its length", "5 <13", false, nil, false},
		{"a counted message cut after its space", "5 ", false, nil, false},
		{"a length cut", "12", false, nil, false},
		{"a length of five digits cut", "12345", false, nil, false},
		{"a length of 0", "0 x", false, nil, true},
		{"a length with a leading zero", "05 <13>a", false, nil, true},
		{"a length of six digits", "123456 x", false, nil, true},
		{"a length of six digits cut", "123456", false, nil, true},
		{"a length of 8193", "8193 x", false, nil, true},
		{"a length followed by a letter", "5x<13>a", false, nil, true},
		{"a counted message of 8192 bytes", counted(8192), false, []string{line(8192)}, false},
		{"a counted message of 8192 bytes cut", counted(8192)[:8196], false, nil, false},
		{"a line of 8192 bytes", line(8192) + "\n", false, []string{line(8192)}, false},
		{"a line of 8193 bytes", line(8193) + "\n", false, nil, true},
		{"a line of 8193 bytes without a line feed", line(8193), false, nil, true},
		{"a line of 8191 bytes and CR LF", line(8191) + "\r\n", false, []string{line(8191)}, false},
		{"a line of 8192 bytes and CR LF", line(8192) + "\r\n", false, nil, true},
		{"a line of 8192 bytes without a line feed", line(8192), false, nil, false},
		{"a line without a line feed", "<13>a", false, nil, false},
		{"an empty line", "\n<13>a\n", false, []string{"<13>a"}, false},
		{"an empty line of CR LF", "\r\n<13>a\n", false, []string{"<13>a"}, false},
		{"a line of CR LF", "<13>a\r\n", false, []string{"<13>a"}, false},
		{"a line of two CR and LF", "<13>a\r\r\n", false, []string{"<13>a\r"}, false},
		{"messages before a bad frame", "<13>a\n0 x", false, []string{"<13>a"}, true},
		{"an unfinished line at the end", "<13>a", true, []string{"<13>a"}, false},
		{"an unfinished line with a CR at the end", "<13>a\r", true, []string{"<13>a\r"}, false},
		{"an unfinished line of 8192 bytes at the end", line(8192), true, []string{line(8192)}, false},
		{"an unfinished counted message at the end", "9 <13>a", true, nil, false},
		{"a line then an unfinished counted message at the end", "<13>a\n9 <13>b", true, []string{"<13>a"}, false},
		{"nothing at the end", "", true, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			msgs, err := frames(t, []byte(c.buf), c.eof)
			if c.err != errors.Is(err, ErrFrame) {
				t.Errorf("the error is %v, want ErrFrame: %v", err, c.err)
			}
			if len(msgs) != len(c.want) {
				t.Fatalf("%d messages, want %d: %q", len(msgs), len(c.want), msgs)
			}
			for i := range msgs {
				if msgs[i] != c.want[i] {
					t.Errorf("the message %d is %q, want %q", i, msgs[i], c.want[i])
				}
			}
		})
	}
}

func FuzzFrame(f *testing.F) {
	for _, seed := range []string{"5 <13>a7 <13>b c", "<13>a\n<13>b\n", "5 <13>a<13>b\n", "8192 x", "0 x", "99999 ", "<13>a\r\n", "\n"} {
		f.Add([]byte(seed), false)
		f.Add([]byte(seed), true)
	}
	f.Add([]byte("<13>a"), true)
	f.Fuzz(func(t *testing.T, buf []byte, eof bool) {
		msgs, _ := frames(t, buf, eof)
		for _, msg := range msgs {
			if len(msg) > MaxSize {
				t.Fatalf("a message of %d bytes", len(msg))
			}
		}
	})
}
