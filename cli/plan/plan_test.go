package plan

import (
	"slices"
	"testing"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

func grammar(t *testing.T) *conf.Node {
	t.Helper()
	ids := conf.CommaRanges{Min: 1, Max: 4094}
	root, err := conf.Compile(conf.Container("root", "",
		conf.List("port", "interface {name}", "name", conf.Fixed(), conf.Prompt("config-if"),
			conf.Leaf("name", "", conf.String),
			conf.LeafList("allowed", "switchport trunk allowed vlan {*}", conf.VlanID, conf.Ranged(ids), conf.Overwrites(),
				conf.Remove("no switchport trunk allowed vlan")),
		),
		conf.List("user", "username {name}", "name", conf.Remove("no username {name}"), conf.RemoveAsks(),
			conf.Leaf("name", "", conf.String),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestPlan(t *testing.T) {
	port := func(allowed ...string) conf.Tree {
		p := conf.Tree{"name": "Gi0/1"}
		if len(allowed) > 0 {
			p["allowed"] = allowed
		}
		return conf.Tree{"port": []conf.Tree{p}}
	}
	cases := []struct {
		name       string
		have, want conf.Tree
		lines      []string
		modes      []string
		asks       []bool
	}{
		{
			name: "a list stated whole takes the place of the one held",
			have: port("20", "30"), want: port("30", "40", "41"),
			lines: []string{"interface Gi0/1", "switchport trunk allowed vlan 30,40-41", "exit"},
			modes: []string{"config-if", "config-if", TopMode},
			asks:  []bool{false, false, false},
		},
		{
			name: "a list stated whole goes with one line",
			have: port("20", "30"), want: port(),
			lines: []string{"interface Gi0/1", "no switchport trunk allowed vlan", "exit"},
			modes: []string{"config-if", "config-if", TopMode},
			asks:  []bool{false, false, false},
		},
		{
			name: "a list held as wanted takes no line",
			have: port("30", "20"), want: port("20", "30"),
		},
		{
			name: "a removal that asks",
			have: conf.Tree{"user": []conf.Tree{{"name": "old"}}}, want: conf.Tree{"user": []conf.Tree{{"name": "new"}}},
			lines: []string{"no username old", "username new"},
			modes: []string{TopMode, TopMode},
			asks:  []bool{true, false},
		},
	}
	root := grammar(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := New(root, c.have, c.want)
			if err != nil {
				t.Fatal(err)
			}
			var lines, modes []string
			var asks []bool
			for _, s := range p.Steps {
				lines, modes, asks = append(lines, s.Line), append(modes, s.Mode), append(asks, s.Asks)
			}
			if !slices.Equal(lines, c.lines) || !slices.Equal(modes, c.modes) || !slices.Equal(asks, c.asks) {
				t.Errorf("lines %q in %q asking %v;\nwant  %q in %q asking %v", lines, modes, asks, c.lines, c.modes, c.asks)
			}
		})
	}
}
