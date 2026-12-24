package gateway

import (
	"context"
	"flag"
	"fmt"
	"regexp"
	"time"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/device"
	"github.com/uubk/gnxi-kit/v2/cli/gnsi"
	"github.com/uubk/gnxi-kit/v2/cli/oper"
	"github.com/uubk/gnxi-kit/v2/cli/session"
)

// flagTestMACs is the flag the areas of the test kind take.
const flagTestMACs = "state-max-macs"

var testGrammar = func() *conf.Node {
	root, err := conf.Compile(conf.Container("test", "", conf.Leaf("hostname", "hostname {}", conf.String)))
	if err != nil {
		panic(err)
	}
	return root
}()

// testArea is an area of state that reads nothing.
func testArea(name string, every time.Duration) oper.Area {
	m, _ := oper.Module("test", "example", "2026-01-01", name, "An area of a test switch.", oper.Leaf("name", oper.Str))
	return oper.Area{Name: name, Schema: m, Every: every, Read: func(context.Context, oper.Shower, conf.Tree) (conf.Tree, []string, error) {
		return conf.Tree{}, nil, nil
	}}
}

// testKind is a kind of switch with the areas interfaces, lldp and mac, of
// which the last takes a flag.
var testKind = &Kind{
	Name:         "test-gnmi",
	Prefix:       "test",
	Organization: "example",
	Grammar:      func() *conf.Node { return testGrammar },
	Module: func() conf.Module {
		return conf.Module{Name: "test-config", Namespace: "urn:example:test-config", Prefix: "tc", Revision: "2026-01-01"}
	},
	Dialect: func() *session.Dialect {
		none := func(string) bool { return false }
		return &session.Dialect{
			Enable: "enable", Exit: "exit", Configure: "configure terminal", End: "end", ShowRunning: "show running-config", ConfigEnd: "end",
			MaxReload: 24 * time.Hour, ErrorLine: regexp.MustCompile(`^%`).MatchString, WarningLine: none, ConfigHeader: none,
		}
	},
	State: func(fs *flag.FlagSet) func() ([]oper.Area, error) {
		macs := fs.Int(flagTestMACs, 4096, "the most entries of the MAC address table that are served")
		return func() ([]oper.Area, error) {
			if *macs < 0 {
				return nil, fmt.Errorf("-%s takes a number of entries", flagTestMACs)
			}
			return []oper.Area{testArea("interfaces", 30*time.Second), testArea("lldp", time.Minute), testArea("mac", time.Minute)}, nil
		}
	},
	Replies:  oper.Replies{Error: func(string) bool { return false }, Unknown: func(string) bool { return false }},
	Accounts: gnsi.Accounts{List: "username", Name: "name", Password: "password"},
	Device: func(root *conf.Node, o device.Options, _ Upload) Device {
		return Device{Switch: device.New(root, o)}
	},
}
