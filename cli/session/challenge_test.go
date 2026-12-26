package session_test

import (
	"bufio"
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/fake"
	"github.com/uubk/gnxi-kit/v2/cli/session"
)

const enablePassword = "enable-pw"

// serveCLI answers rw as a switch that logs in to privileged EXEC and asks
// for enablePassword at "enable". leave is the one line that leaves
// privileged EXEC for user EXEC; "exit" in an EXEC mode otherwise ends the
// session, as on IOS. It reports the lines typed.
func serveCLI(rw io.ReadWriteCloser, leave string, typed chan<- []string) {
	defer rw.Close()
	var lines []string
	defer func() { typed <- lines }()
	in := bufio.NewReader(rw)
	read := func() (string, bool) {
		line, err := in.ReadString('\r')
		lines = append(lines, strings.TrimSuffix(line, "\r"))
		return strings.TrimSuffix(line, "\r"), err == nil
	}
	privileged := true
	for {
		prompt := "sw>"
		if privileged {
			prompt = "sw#"
		}
		if _, err := io.WriteString(rw, prompt); err != nil {
			return
		}
		line, ok := read()
		if !ok {
			return
		}
		_, _ = io.WriteString(rw, line+"\r\n")
		switch {
		case privileged && line == leave:
			privileged = false
		case line == "exit":
			return
		case !privileged && line == "enable":
			_, _ = io.WriteString(rw, "Password: ")
			password, ok := read()
			if !ok {
				return
			}
			_, _ = io.WriteString(rw, "\r\n")
			privileged = password == enablePassword
		}
	}
}

// A login that must prove the enable password leaves privileged EXEC first,
// with the dialect's Disable where "exit" would end the session.
func TestEnableChallenge(t *testing.T) {
	dialect := func(disable string) *session.Dialect {
		return &session.Dialect{
			Enable: "enable", Exit: "exit", Disable: disable, Configure: "configure terminal", End: "end",
			ShowRunning: "show running-config", ConfigEnd: "end",
			ErrorLine:    func(l string) bool { return strings.HasPrefix(l, "%") },
			WarningLine:  func(string) bool { return false },
			ConfigHeader: func(string) bool { return false },
		}
	}
	for _, tc := range []struct {
		name           string
		disable, leave string
		want           []string
	}{
		{"exit leaves privileged EXEC", "", "exit", []string{"exit", "enable", enablePassword}},
		{"disable leaves privileged EXEC", "disable", "disable", []string{"disable", "enable", enablePassword}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := fake.Pipe()
			typed := make(chan []string, 1)
			go serveCLI(server, tc.leave, typed)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s, err := session.New(ctx, client, session.Options{Dialect: dialect(tc.disable), Settle: 20 * time.Millisecond,
				Enable: func(context.Context) (string, bool) { return enablePassword, true }})
			if err != nil {
				t.Fatal(err)
			}
			if s.Mode() != session.ModePrivileged {
				t.Errorf("mode %v after the login", s.Mode())
			}
			_ = s.Close()
			if got := <-typed; !slices.Equal(got[:min(len(got), len(tc.want))], tc.want) {
				t.Errorf("typed %q, want %q first", got, tc.want)
			}
		})
	}
}
