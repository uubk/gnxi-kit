package session

import (
	"slices"
	"testing"
)

func TestUnlogged(t *testing.T) {
	const (
		first  = "SYSLOG: <14>Jan  1 00:00:33 sw-exampleCo STP: VLAN 1 Port 1/3/1 STP State -> BLOCKING (DOT1wTransition)"
		second = "SYSLOG: <14>Jan  1 00:00:33 sw-exampleCo System: Interface ethernet 1/3/1, state up"
	)
	cases := []struct {
		name, text, clean string
		logs              []string
	}{
		{name: "none", text: "show clock\n10:00:00\nsw#", clean: "show clock\n10:00:00\nsw#"},
		{name: "in an echo", text: "skip-pag\n" + first + " \n\n" + second + " \ne-display\nsw#",
			clean: "skip-page-display\nsw#", logs: []string{first, second}},
		{name: "after a whole line", text: "end\n\n" + first + " \nsw#", clean: "end\nsw#", logs: []string{first}},
		{name: "after a prompt", text: "end\nsw#\n" + first + " \n", clean: "end\nsw#", logs: []string{first}},
		{name: "at the start", text: first + " \nsw#", clean: "sw#", logs: []string{first}},
		{name: "not whole yet", text: "sw#\n" + first[:20], clean: "sw#\n" + first[:20]},
		{name: "its first characters", text: "sw#\nSYS", clean: "sw#\nSYS"},
		{name: "a line end", text: "sw#\n", clean: "sw#\n"},
		{name: "a line that starts like one", text: "sw#\nSYSTEM", clean: "sw#\nSYSTEM"},
		{name: "not at the start of a line", text: "vlan 2 " + first + " \nsw#", clean: "vlan 2 " + first + " \nsw#"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clean, logs := unlogged(c.text, "SYSLOG: <")
			if clean != c.clean || !slices.Equal(logs, c.logs) {
				t.Errorf("unlogged: %q, %q; want %q, %q", clean, logs, c.clean, c.logs)
			}
		})
	}
}
