package gateway

import (
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// OwnModule names the YANG module of the gateway's own model, the targets
// it serves: <name>-gateway.
func (k *Kind) OwnModule() conf.Module {
	return conf.Module{
		Name:         k.Name + "-gateway",
		Namespace:    "urn:" + k.Organization + ":" + k.Name + "-gateway",
		Prefix:       k.Prefix + "g",
		Organization: k.Organization,
		Description: "The targets the gateway serves, and their defaults. An admin Set of the empty target rewrites gateway.json. " +
			"Passwords and private keys are stored separately and read back as redacted.",
		Revision: "2026-12-27",
	}
}

// Names of the nodes of the gateway's own model.
const (
	ownTop    = "gateway"
	ownTarget = "target"
)

// OwnGrammar is the grammar of the gateway's own model: a list of the
// targets, each with a leaf per flag of one target. Its nodes have no
// command.
func (k *Kind) OwnGrammar() *conf.Node {
	items := []any{conf.Doc("The targets the gateway serves, in the order of the targets file.")}
	var defaults []any
	add := func(n *conf.Node) {
		items = append(items, n)
		if !slices.Contains(ownFlags, n.Name) {
			defaults = append(defaults, n.Copy())
		}
	}
	targetFlags(&Options{Kind: k}).VisitAll(func(f *flag.Flag) {
		switch {
		case isPasswordKeyFlag(f.Name):
		case boolFlags[f.Name]:
			add(conf.Bool(f.Name, "", false, conf.Doc(f.Usage)))
		default:
			// A value is a path, a host key or a list as the flag takes it,
			// blanks and all.
			add(conf.Leaf(f.Name, "", conf.Verbatim, conf.Doc(f.Usage)))
		}
	})
	for _, name := range passwordMembers {
		items = append(items, conf.Leaf(name, "", conf.Verbatim, conf.Secret(redacted),
			conf.Doc("Stored in the gateway secrets; redacted keeps the current value only at the same switch address.")))
	}
	return conf.Container(ownTop, "", conf.Container(keyDefaults, "", defaults...), conf.List(ownTarget, "", flagName, items...))
}

// freeFlags are the flags of one target a Set of the gateway states as it
// likes, beside those of the state of its kind. Every other flag takes only
// a value the targets file states for the same target or in its defaults,
// so a caller names no new file on the gateway host.
var freeFlags = map[string]bool{
	flagName: true, flagSwitch: true, "user": true, "host-key": true,
	"ssh-kex": true, "ssh-ciphers": true, "ssh-macs": true, "ssh-host-key-algorithms": true, "command-timeout": true,
	flagPoll: true, flagReread: true, flagSave: true, flagGuard: true, flagSyslogSender: true,
	flagState: true, flagStatePoll: true, flagStateTimeout: true,
}

// boolFlags are the flags of one target that take a boolean, which the
// targets file writes as one. Those a kind registers for its state take
// text.
var boolFlags = func() map[string]bool {
	out := map[string]bool{}
	sharedFlags(&Options{}).VisitAll(func(f *flag.Flag) {
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			out[f.Name] = true
		}
	})
	return out
}()

// texts are the members of a target as the flags take them.
func texts(ms []member) (map[string]string, error) {
	out := make(map[string]string, len(ms))
	for _, m := range ms {
		text, err := m.text()
		if err != nil {
			return nil, fmt.Errorf("%q: %w", m.name, err)
		}
		out[m.name] = text
	}
	return out, nil
}

// tree is the gateway's own model of doc: each target with the members the
// file states for it.
func (doc targetsDoc) tree() (conf.Tree, error) {
	entries := make([]conf.Tree, 0, len(doc.targets))
	memberTree := func(own []member) (conf.Tree, error) {
		ts, err := texts(own)
		if err != nil {
			return nil, err
		}
		e := conf.Tree{}
		for name, text := range ts {
			e[name] = text
			if b, err := strconv.ParseBool(text); err == nil && boolFlags[name] {
				e[name] = b
			}
		}
		return e, nil
	}
	for _, own := range doc.targets {
		e, err := memberTree(own)
		if err != nil {
			return nil, err
		}
		name := e[flagName].(string)
		for _, p := range passwordMembers {
			if _, ok := doc.passwords[passwordKey(p, name)]; ok {
				e[p] = redacted
			}
		}
		entries = append(entries, e)
	}
	tree := conf.Tree{ownTarget: entries}
	defaults, err := memberTree(doc.defaults)
	if len(defaults) > 0 {
		tree[keyDefaults] = defaults
	}
	return tree, err
}

// wantedDoc separates the passwords from the edited defaults and targets, keeping
// the members of its entry, in the order was
// states them for the target of its name, and the others after by name.
// A trusted member takes only a value was states for the target of its
// name or in its defaults.
func wantedDoc(k *Kind, was targetsDoc, tree conf.Tree) (targetsDoc, error) {
	free := k.stateFlags()
	maps.Copy(free, freeFlags)
	doc := targetsDoc{passwords: passwords{}}
	// stated holds, by the name of a target, "" for the defaults, the
	// values of its members.
	stated := map[string]map[string]string{"": {}}
	order := map[string][]string{}
	if ts, err := texts(was.defaults); err == nil {
		stated[""] = ts
	}
	for _, own := range was.targets {
		ts, err := texts(own)
		if err != nil {
			continue
		}
		stated[ts[flagName]] = ts
		names := make([]string, len(own))
		for i, m := range own {
			names[i] = m.name
		}
		order[ts[flagName]] = names
	}
	entries, _ := tree[ownTarget].([]conf.Tree)
	defaults, _ := tree[keyDefaults].(conf.Tree)
	for i, e := range append([]conf.Tree{defaults}, entries...) {
		name, _ := e[flagName].(string)
		addr, _ := e[flagSwitch].(string)
		names := slices.Sorted(maps.Keys(e))
		before := order[name]
		slices.SortStableFunc(names, func(a, b string) int {
			ia, ib := slices.Index(before, a), slices.Index(before, b)
			switch {
			case a == flagName && ia < 0:
				return -1
			case b == flagName && ib < 0:
				return 1
			case ia < 0 && ib < 0:
				return 0
			case ia < 0:
				return 1
			case ib < 0:
				return -1
			}
			return ia - ib
		})
		var own []member
		for _, n := range names {
			if isPassword(n) {
				key := passwordKey(n, name)
				v, _ := e[n].(string)
				if v == redacted {
					if addr != stated[name][flagSwitch] {
						return doc, fmt.Errorf("restate %s when changing the switch address", key)
					}
					v = was.passwords[key]
				}
				switch {
				case n == memberPrivateKey:
					// A key in PEM spans lines; the secrets keep it without
					// its last line break, as store.Secret reads it.
					v = strings.TrimSuffix(strings.TrimSuffix(v, "\n"), "\r")
				case strings.ContainsAny(v, "\r\n"):
					return doc, fmt.Errorf("%s must fit on one line", key)
				}
				if v == "" {
					return doc, fmt.Errorf("no value for %s", key)
				}
				doc.passwords[key] = v
				continue
			}
			var text string
			value := json.RawMessage(nil)
			switch v := e[n].(type) {
			case bool:
				text, value = strconv.FormatBool(v), json.RawMessage(strconv.FormatBool(v))
			case string:
				text, value = v, jsonString(v)
			}
			shared, hasDefault := stated[""][n]
			if mine, ok := stated[name][n]; !free[n] && (!ok || mine != text) && (!hasDefault || shared != text) {
				return doc, fmt.Errorf("target %q: %q takes only a value the targets file states for it or in its defaults: "+
					"a Set of the gateway names no file the operator did not", name, n)
			}
			own = append(own, member{name: n, value: value})
		}
		if i == 0 {
			doc.defaults = own
		} else {
			doc.targets = append(doc.targets, own)
		}
	}
	return doc, nil
}

func jsonString(s string) json.RawMessage {
	raw, _ := json.Marshal(s)
	return raw
}
