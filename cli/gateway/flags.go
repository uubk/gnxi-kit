package gateway

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"reflect"
	"time"

	kitaccess "github.com/uubk/gnxi-kit/v2/access"
	"github.com/uubk/gnxi-kit/v2/cli/device"
	"github.com/uubk/gnxi-kit/v2/cli/oper"
	"github.com/uubk/gnxi-kit/v2/cli/reach"
	"github.com/uubk/gnxi-kit/v2/metrics"
	"github.com/uubk/gnxi-kit/v2/store"
)

// Options holds process settings or the resolved members of one target.
type Options struct {
	Kind *Kind
	// Places are where the gateway keeps its TLS, its secrets and its
	// settings, and at are those.
	Places kitaccess.Flags
	at     kitaccess.Places
	// gatewayAt is gateway.json in the settings store.
	gatewayAt store.Value
	Targets   []Options
	Name      string

	doc  targetsDoc
	read []byte
	// hostKeys are the host keys kept of the switches whose key the
	// targets file names none of.
	hostKeys *hostKeys
	// written keeps what the switch printed of the secrets written; nil
	// keeps nothing.
	written device.Written

	// MetricsListen is where the metrics are served over HTTP; empty for
	// nowhere.
	MetricsListen string

	// A configuration file.
	Config string
	Poll   time.Duration

	// A switch.
	Reach         reach.Flags
	Reread        time.Duration
	Save          bool
	Guard         time.Duration
	SyslogListen  string
	SyslogSenders reach.List
	Record        string

	// State names the areas of operational state to read; none reads no
	// state.
	State        StateAreas
	StatePoll    time.Duration
	StateTimeout time.Duration
	// Areas checks the flags the kind registered for the state and makes
	// its areas of them; stateFlags are the values of those flags.
	Areas      func() ([]oper.Area, error)
	stateFlags map[string]string
}

// same reports whether p describes the target o does.
func (o Options) same(p Options) bool {
	// Two targets with the same values of stateFlags have the same Areas.
	o.Areas, p.Areas = nil, nil
	return reflect.DeepEqual(o, p)
}

// Flag names that the checks refer to.
const (
	flagName   = "name"
	flagConfig = "config"
	flagPoll   = "poll"
	flagSwitch = "switch"

	flagSyslogListen = "syslog-listen"
	flagSyslogSender = "syslog-sender"
	flagSave         = "save"
	flagReread       = "reread"
	flagGuard        = "reload-guard"
	flagRecord       = "record"

	flagState        = "state"
	flagStatePoll    = "state-poll"
	flagStateTimeout = "state-timeout"
)

// ParseFlags reads the flags of the command of the gateway for kind, and
// the targets its settings name.
func ParseFlags(ctx context.Context, kind *Kind, args []string, stderr io.Writer) (Options, error) {
	o := Options{Kind: kind}
	fs := newFlagSet(&o, stderr)
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	var err error
	if o.at, err = o.Places.Open(); err != nil {
		return o, err
	}
	if err := checkAccess(o); err != nil {
		return o, err
	}
	o.gatewayAt = store.Value{Store: o.at.Settings, Name: gatewayKey}
	o.hostKeys = &hostKeys{keys: map[string]string{}}
	err = o.loadTargets(ctx)
	return o, err
}

// newFlagSet returns the flags of the command, which set o.
func newFlagSet(o *Options, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(o.Kind.Name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	o.Places.Register(fs, "device passwords and gNSI credentials. "+credentialsUsage, "the "+gatewayKey+" file containing gateway defaults and named targets")
	fs.StringVar(&o.MetricsListen, metrics.FlagListen, "", metrics.ListenUsage)
	fs.StringVar(&o.SyslogListen, flagSyslogListen, "", "take syslog messages over UDP at this host:port")
	return fs
}

// targetFlags are the flags of one target of the kind of o, which set o.
func targetFlags(o *Options) *flag.FlagSet {
	fs := sharedFlags(o)
	o.State = AllAreas(o.Kind)
	fs.Var(stateFlag{&o.State, o.Kind}, flagState, "the areas of operational state to read from the switch over a session of their own, comma-separated, "+
		"each with its interval where it is not to be the default, as in interfaces=30s,lldp: "+stateUsage(o.Kind)+"; all for all of them, none for no state")
	o.Areas = o.Kind.State(fs)
	return fs
}

// sharedFlags are the flags of one target that every kind has.
func sharedFlags(o *Options) *flag.FlagSet {
	fs := flag.NewFlagSet("target", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.Name, flagName, "", "the name of the target")
	fs.StringVar(&o.Config, flagConfig, "", "serve this file with the configuration as the switch prints it, read-only")
	fs.DurationVar(&o.Poll, flagPoll, 2*time.Second, "with -config: how often to check the file for changes")

	o.Reach.Register(fs, "serve the switch at this host[:port] over SSH")
	fs.DurationVar(&o.Reread, flagReread, 5*time.Minute, "how often to read the configuration of the switch again")
	fs.BoolVar(&o.Save, flagSave, false, "required with -switch: true runs \"write memory\" after each Set the switch holds; "+
		"false leaves saving to the operator, and a reload then boots a configuration without the changes since the last save")
	fs.DurationVar(&o.Guard, flagGuard, 0, "schedule a reload this long (whole minutes) before each Set and cancel it once the switch holds the change "+
		"or is back where it was, so that a switch the gateway loses reboots into its saved configuration; 0 for none")
	fs.Var(&o.SyslogSenders, flagSyslogSender, "with -syslog-listen: the addresses the switch sends syslog messages from, comma-separated, which no other switch sends from; empty for those of -switch")
	fs.StringVar(&o.Record, flagRecord, "", "record every byte exchanged with the switch, with its timing, to numbered transcript files in this directory")

	fs.DurationVar(&o.StatePoll, flagStatePoll, 0, "how often to read each area of state whose interval -state does not give; 0 for the area's own interval")
	fs.DurationVar(&o.StateTimeout, flagStateTimeout, time.Minute, "how long one show command of the state may take")
	return fs
}

// checkTarget checks the flags of one target; set holds the names of those
// given.
func checkTarget(o *Options, set map[string]bool) error {
	switch {
	case o.Config != "" && o.Reach.Target.Addr != "":
		return errors.New("-config and -switch exclude each other: serve a file or a switch")
	case o.Config != "":
		o.State = nil
		return checkFile(*o, set)
	case o.Reach.Target.Addr != "":
		return checkSwitch(*o, set)
	}
	return errors.New("config or switch is required")
}

// checkFile refuses the flags of a switch with -config.
func checkFile(o Options, set map[string]bool) error {
	if o.Poll <= 0 {
		return errors.New("-poll must be positive")
	}
	for name := range set {
		if name != flagConfig && name != flagPoll && name != flagName {
			return fmt.Errorf("-%s is for a switch; -config serves a file", name)
		}
	}
	return nil
}

func checkSwitch(o Options, set map[string]bool) error {
	switch {
	case set[flagPoll]:
		return errors.New("-poll is for -config; -reread sets how often the switch is read")
	case o.Reread <= 0:
		return errors.New("-reread must be positive")
	case o.Guard < 0 || o.Guard%time.Minute != 0 || o.Guard > o.Kind.Dialect().MaxReload:
		return fmt.Errorf("-reload-guard must be whole minutes, at most %v", o.Kind.Dialect().MaxReload)
	case o.StatePoll < 0 || o.StatePoll > 0 && o.StatePoll < minStateInterval:
		return fmt.Errorf("-%s must be at least %v, or 0 for the interval of each area", flagStatePoll, minStateInterval)
	}
	if err := checkSyslog(o); err != nil {
		return err
	}
	if o.StateTimeout <= 0 {
		return fmt.Errorf("-%s must be positive", flagStateTimeout)
	}
	if _, err := o.Areas(); err != nil {
		return err
	}
	if o.Reach.Target.Password == "" && o.Reach.Target.PrivateKey == "" {
		return fmt.Errorf("switch needs %s or %s in -secrets", passwordKey("password", o.Name), passwordKey(memberPrivateKey, o.Name))
	}
	if err := o.Reach.Check(set); err != nil {
		return err
	}
	if !set[flagSave] {
		return fmt.Errorf("-%s is required with -switch: -%[1]s=false leaves write memory to the operator, -%[1]s=true runs it after each Set", flagSave)
	}
	return nil
}

func checkSyslog(o Options) error {
	if len(o.SyslogSenders) > 0 && o.SyslogListen == "" {
		return fmt.Errorf("-%s needs -%s", flagSyslogSender, flagSyslogListen)
	}
	for _, a := range o.SyslogSenders {
		if _, err := netip.ParseAddr(a); err != nil {
			return fmt.Errorf("-%s: %w", flagSyslogSender, err)
		}
	}
	return nil
}

// Alone is o, the options of one target, as those of a gateway that serves
// that target alone and reads no targets file: its name is o.Name, else the
// address of its switch, else fallback. Its secrets and its settings are
// opened where o.Places says.
func (o Options) Alone(fallback string) (Options, error) {
	var err error
	if o.at, err = o.Places.Open(); err != nil {
		return o, err
	}
	o.Name = cmp.Or(o.Name, o.Reach.Target.Addr, fallback)
	o.Reach.Secrets = o.at.Secrets
	if o.Areas == nil {
		o.Areas = o.Kind.State(flag.NewFlagSet("", flag.ContinueOnError))
	}
	o.Targets = []Options{o}
	o.doc.targets = [][]member{{{name: flagName, value: jsonString(o.Name)}}}
	return o, nil
}
