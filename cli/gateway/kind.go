package gateway

import (
	"context"
	"flag"
	"strings"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/device"
	"github.com/uubk/gnxi-kit/v2/cli/gnoi"
	"github.com/uubk/gnxi-kit/v2/cli/gnsi"
	"github.com/uubk/gnxi-kit/v2/cli/oper"
	"github.com/uubk/gnxi-kit/v2/cli/session"
	"github.com/uubk/gnxi-kit/v2/metrics"
)

// Kind is a kind of switch a gateway serves, and what the gateway for it is
// called.
type Kind struct {
	// Name is the name of the gateway, as "icx-gnmi": that of its command,
	// the start of the names of its own modules (<name>-gateway,
	// <name>-gateway-oper and <name>-state) and, with "_" for "-", of its
	// metrics.
	Name string
	// Prefix starts the prefixes of the gateway's own modules: "icx" makes
	// "icxg", "icxgs" and "icxs".
	Prefix string
	// Organization is that of the modules.
	Organization string
	// Build is the version and the commit of the gateway, as a stamped
	// build sets them in its own package; the metrics tell of it.
	Build metrics.Build
	// Grammar is the grammar of the configuration, Module the YANG module
	// it is served as, and Dialect the CLI of the switch.
	Grammar func() *conf.Node
	Module  func() conf.Module
	Dialect func() *session.Dialect
	// Image reads the label and the kind of the software image from "show
	// version", as device.Options.Image takes it; nil where the grammar
	// tells no images apart.
	Image func(showVersion string) (label string, img conf.Image)
	// State registers on fs the flags of one target that its areas of
	// operational state take, none of them a boolean, and returns the func
	// that checks their values and makes the areas, in the order their
	// models are served. Replies tells the answers of the switch to their
	// show commands apart.
	State   func(fs *flag.FlagSet) func() ([]oper.Area, error)
	Replies oper.Replies
	// Accounts is where the configuration holds the accounts of the
	// switch.
	Accounts gnsi.Accounts
	// LoginPassword is the password the configuration tree holds for the
	// account user, EnablePassword the one it holds for privileged EXEC,
	// each empty where it holds none, and ClearPassword the text of such a
	// password, where it is held as text.
	LoginPassword  func(tree conf.Tree, user string) string
	EnablePassword func(tree conf.Tree) string
	ClearPassword  func(held string) (string, bool)
	// PasswordLogin says whether the configuration tree lets SSH logins
	// authenticate by password; nil where it always does.
	PasswordLogin func(tree conf.Tree) bool
	// Device makes the switch of one target, with what the kind does on it
	// beside its configuration.
	Device func(root *conf.Node, o device.Options, upload Upload) Device
}

// Upload copies a file to a switch over a connection of its own, as
// session.SCP does; nil where the gateway has no way to.
type Upload func(context.Context, session.Upload) error

// Device is the switch of one target as its kind makes it.
type Device struct {
	Switch *device.Switch
	// Software replaces the software of the switch, Probes are its ping
	// and its traceroute, and Keys its SSH keys; each nil where the kind
	// has none.
	Software gnoi.Software
	Probes   gnoi.Probes
	Keys     gnsi.Keys
	// Copying, when set, tells whether a file is being copied to the
	// switch.
	Copying func() bool
}

// metric is the name of a metric of the gateway.
func (k *Kind) metric(name string) string { return k.metrics() + "_" + name }

// metrics starts the names of the metrics.
func (k *Kind) metrics() string { return strings.ReplaceAll(k.Name, "-", "_") }

// StateModule names the YANG module of the state tree of a switch.
func (k *Kind) StateModule() conf.Module {
	return device.StateModule(k.Name, k.Prefix+"s", k.Organization)
}

// areas are the areas of state of a target whose flags are the defaults.
func (k *Kind) areas() []oper.Area {
	areas, err := k.State(flag.NewFlagSet("", flag.ContinueOnError))()
	if err != nil {
		panic(k.Name + ": the defaults of the flags of the state are refused: " + err.Error())
	}
	return areas
}

// stateFlags are the names of the flags State registers.
func (k *Kind) stateFlags() map[string]bool {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	k.State(fs)
	out := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) { out[f.Name] = true })
	return out
}
