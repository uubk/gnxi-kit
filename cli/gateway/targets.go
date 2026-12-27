package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"unicode"

	kitaccess "github.com/uubk/gnxi-kit/v2/access"
)

// Members of the targets file.
const (
	keyDefaults = "defaults"
	keyTargets  = ownTarget
)

// gatewayKey is the key of a ConfigMap or a Secret that holds the gateway
// settings file.
const gatewayKey = "gateway.json"

// ownFlags are the flags of a target that say what it alone is: no default
// gives them.
var ownFlags = []string{flagName, flagSwitch, flagConfig}

// member is a member of a JSON object.
type member struct {
	name  string
	value json.RawMessage
}

func (o *Options) loadTargets(ctx context.Context) error {
	data, err := o.gatewayAt.Load(ctx)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("-%s %s: %w", kitaccess.FlagSettings, gatewayKey, err)
	}
	o.read = data
	o.doc, err = readDoc(data)
	if err == nil {
		err = o.doc.readPasswords(ctx, o.at.Secrets)
	}
	if err == nil {
		o.Targets, err = o.doc.options(*o)
	}
	if err != nil {
		return fmt.Errorf("-%s %s: %w", kitaccess.FlagSettings, gatewayKey, err)
	}
	return nil
}

// targetsDoc is the targets file as written: the members of the defaults,
// and those of each target.
type targetsDoc struct {
	passwords passwords
	defaults  []member
	targets   [][]member
}

// readDoc reads the members of the targets file, and checks no flag.
func readDoc(data []byte) (targetsDoc, error) {
	var doc targetsDoc
	top, err := members(data)
	if err != nil {
		return doc, err
	}
	if len(top) != 1 || top[0].name != ownTop {
		return doc, fmt.Errorf("expected a single %q container", ownTop)
	}
	top, err = members(top[0].value)
	if err != nil {
		return doc, err
	}
	var entries []json.RawMessage
	listed := false
	for _, m := range top {
		switch m.name {
		case keyDefaults:
			if doc.defaults, err = members(m.value); err != nil {
				return doc, fmt.Errorf("%q: %w", keyDefaults, err)
			}
		case keyTargets:
			if err := json.Unmarshal(m.value, &entries); err != nil {
				return doc, fmt.Errorf("%q is a list of objects, one per target", keyTargets)
			}
			listed = true
		default:
			return doc, fmt.Errorf("unknown member %q; the file has %q and %q", m.name, keyDefaults, keyTargets)
		}
	}
	if !listed {
		return doc, fmt.Errorf("%q, the list of the targets, is required", keyTargets)
	}
	for i, raw := range entries {
		own, err := members(raw)
		if err != nil {
			return doc, fmt.Errorf("target %d: %w", i+1, err)
		}
		doc.targets = append(doc.targets, own)
	}
	return doc, nil
}

// options are the targets of the file, each with its flags set and
// checked.
func (doc targetsDoc) options(process Options) ([]Options, error) {
	for _, m := range doc.defaults {
		if slices.Contains(ownFlags, m.name) {
			return nil, fmt.Errorf("%q: %q is stated for each target", keyDefaults, m.name)
		}
	}
	// The defaults are checked as given, also where every target replaces
	// them.
	if _, err := setFlags(&Options{Kind: process.Kind}, doc.defaults); err != nil {
		return nil, fmt.Errorf("%q: %w", keyDefaults, err)
	}
	var out []Options
	for i, own := range doc.targets {
		o, err := doc.targetOf(own, process)
		label := fmt.Sprintf("target %d", i+1)
		if o.Name != "" {
			label = fmt.Sprintf("target %q", o.Name)
		}
		if err == nil {
			err = distinct(out, o)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		out = append(out, o)
	}
	return out, nil
}

// MarshalJSON writes the targets file.
func (doc targetsDoc) MarshalJSON() ([]byte, error) {
	targets := make([]jsonObject, len(doc.targets))
	for i, own := range doc.targets {
		targets[i] = own
	}
	top := jsonObject{}
	if doc.defaults != nil {
		raw, err := json.Marshal(jsonObject(doc.defaults))
		if err != nil {
			return nil, err
		}
		top = append(top, member{name: keyDefaults, value: raw})
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]jsonObject{ownTop: append(top, member{name: keyTargets, value: raw})})
}

// jsonObject is a JSON object of members, written in their order.
type jsonObject []member

func (o jsonObject) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		name, err := json.Marshal(m.name)
		if err != nil {
			return nil, err
		}
		b.Write(name)
		b.WriteByte(':')
		b.Write(m.value)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// targetOf reads one target: the defaults, where it is a switch, and its
// own members over them.
func (doc targetsDoc) targetOf(own []member, process Options) (Options, error) {
	o := Options{Kind: process.Kind}
	file := slices.ContainsFunc(own, func(m member) bool { return m.name == flagConfig })
	var defaults []member
	for _, m := range doc.defaults {
		if (m.name == flagPoll) == file {
			defaults = append(defaults, m)
		}
	}
	own = append(defaults, own...)
	set, err := setFlags(&o, own)
	switch {
	case err != nil:
		// The name tells which target the error is of.
		for _, m := range own {
			if m.name == flagName {
				_ = json.Unmarshal(m.value, &o.Name)
			}
		}
		return o, err
	case !set[flagName]:
		return o, fmt.Errorf("%q is required", flagName)
	}
	if err := checkName(o.Name); err != nil {
		return o, err
	}
	if !file {
		doc.passwords.bind(&o, process.at.Secrets)
		o.Reach.FirstUse = keptKey{settings: process.at.Settings, name: o.Name, seen: process.hostKeys}
		o.written = keptWritten{settings: process.at.Settings, name: o.Name}
	}
	o.SyslogListen = process.SyslogListen
	return o, checkTarget(&o, set)
}

// setFlags sets the flags of one target that ms name in o, a later member
// over an earlier one of its name, and returns the names of those set.
func setFlags(o *Options, ms []member) (map[string]bool, error) {
	fs := targetFlags(o)
	set := map[string]bool{}
	for _, m := range ms {
		switch {
		case isPassword(m.name):
			return nil, fmt.Errorf("%q belongs in -secrets, not %s", m.name, gatewayKey)
		case fs.Lookup(m.name) == nil || isPasswordKeyFlag(m.name):
			return nil, fmt.Errorf("unknown member %q: a member is a flag of one target, by its name without the dash", m.name)
		}
		text, err := m.text()
		if err != nil {
			return nil, fmt.Errorf("%q: %w", m.name, err)
		}
		if err := fs.Set(m.name, text); err != nil {
			return nil, fmt.Errorf("%q: invalid value %q: %w", m.name, text, err)
		}
		set[m.name] = true
	}
	o.stateFlags = map[string]string{}
	for name := range o.Kind.stateFlags() {
		o.stateFlags[name] = fs.Lookup(name).Value.String()
	}
	return set, nil
}

// checkName refuses a name that a request could not give, or that reads as
// more than one target.
func checkName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("%q is empty", flagName)
	case strings.ContainsAny(name, `/\`):
		return errors.New("the name contains a path separator")
	case name == "*":
		return fmt.Errorf("the %s \"*\" would read as every target", flagName)
	case strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
		return fmt.Errorf("the %s %q holds a blank or a control character", flagName, name)
	}
	return nil
}

// distinct refuses a target whose name, switch or record directory is that
// of one before it: two targets of one switch would change it at once.
func distinct(before []Options, o Options) error {
	for _, b := range before {
		switch {
		case b.Name == o.Name:
			return errors.New("the name is that of another target")
		case o.Reach.Target.Addr != "" && b.Reach.Target.Addr == o.Reach.Target.Addr:
			return fmt.Errorf("the switch %s is that of the target %q", o.Reach.Target.Addr, b.Name)
		case o.Record != "" && b.Record == o.Record:
			return fmt.Errorf("the record directory %s is that of the target %q", o.Record, b.Name)
		}
	}
	return nil
}

// members are the members of the JSON object raw, in their order. A name
// that stands twice is refused.
func members(raw []byte) ([]member, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("JSON: %w", err)
	} else if tok != json.Delim('{') {
		return nil, errors.New("is not a JSON object")
	}
	var out []member
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("JSON: %w", err)
		}
		m := member{name: key.(string)}
		if err := dec.Decode(&m.value); err != nil {
			return nil, fmt.Errorf("JSON: %q: %w", m.name, err)
		}
		if slices.ContainsFunc(out, func(o member) bool { return o.name == m.name }) {
			return nil, fmt.Errorf("the member %q stands twice", m.name)
		}
		out = append(out, m)
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("JSON: text follows the object")
	}
	return out, nil
}

// text reads the RFC 7951 scalar of a member.
func (m member) text() (string, error) {
	if boolFlags[m.name] {
		s := string(m.value)
		if s != "true" && s != "false" {
			return "", errors.New("takes a boolean")
		}
		return s, nil
	}
	var v string
	if len(m.value) == 0 || m.value[0] != '"' {
		return "", errors.New("takes a string")
	}
	if err := json.Unmarshal(m.value, &v); err != nil {
		return "", err
	}
	return v, nil
}
