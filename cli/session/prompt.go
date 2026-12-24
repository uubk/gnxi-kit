package session

import (
	"regexp"
	"strings"
)

// Mode is the CLI mode a prompt shows: ModeUser, ModePrivileged, or the text
// in the parentheses of a config prompt, such as "config" or "config-vif-10".
type Mode string

const (
	ModeUser       Mode = "user"
	ModePrivileged Mode = "privileged"
	ModeConfig     Mode = "config"
)

const (
	userSuffix       = ">"
	privilegedSuffix = "#"
	configOpen       = "("
	configClose      = ")" + privilegedSuffix
)

// wildcard in a mode a line asks for stands for a word the switch fills
// in, without a hyphen: the speed of a port ("config-if-e*-1/1/4" for
// "config-if-e1000-1/1/4").
const wildcard = "*"

// Matches reports whether got is the mode m asks for: the same, a wildcard
// in m standing for a word without a hyphen.
func (m Mode) Matches(got Mode) bool {
	if !strings.Contains(string(m), wildcard) {
		return m == got
	}
	parts := strings.Split(string(m), wildcard)
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re, err := regexp.Compile("^" + strings.Join(parts, "[^-*]+") + "$")
	return err == nil && re.MatchString(string(got))
}

// promptRE matches a prompt: the session prefix ("SSH@", "telnet@" or none on
// a console) and hostname, then ">", "#" or "(mode)#". A FastIron hostname
// without a configured name holds a space, as in "ICX6610-48 Router".
var promptRE = regexp.MustCompile(`^([^#>()]+)(>|#|\([^()]+\)#)$`)

// parsePrompt reads any prompt; it is used at login, before the hostname is
// known. host is the part before the mode, prefix included.
func parsePrompt(line string) (host string, mode Mode, ok bool) {
	m := promptRE.FindStringSubmatch(line)
	if m == nil {
		return "", "", false
	}
	mode, ok = promptMode(m[2])
	return m[1], mode, ok
}

// promptMode reads the part of a prompt after the hostname.
func promptMode(suffix string) (Mode, bool) {
	switch suffix {
	case userSuffix:
		return ModeUser, true
	case privilegedSuffix:
		return ModePrivileged, true
	}
	inner, ok := strings.CutPrefix(suffix, configOpen)
	if !ok {
		return "", false
	}
	inner, ok = strings.CutSuffix(inner, configClose)
	if !ok || inner == "" || strings.ContainsAny(inner, "()") {
		return "", false
	}
	return Mode(inner), true
}

// isConfig reports whether m is config mode or one of its sub-modes: every
// mode a prompt shows between parentheses. IOS 15.2(7)E names some without
// "config", as "conf-ssh-pubkey".
func isConfig(m Mode) bool {
	return m != "" && m != ModeUser && m != ModePrivileged
}

// lastLine is the text after the last line break, without trailing blanks.
func lastLine(text string) string {
	return strings.TrimRight(text[strings.LastIndexByte(text, '\n')+1:], " ")
}

// firstLine is the first line of text that is not blank, without blanks
// around it.
func firstLine(text string) string {
	for l := range strings.SplitSeq(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}
