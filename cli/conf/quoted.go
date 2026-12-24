package conf

import (
	"fmt"
	"maps"
	"slices"
)

// The switch holds free text typed in double quotes with the quotes, and
// prints it so: `port-name "Voice-2"` and `port-name Voice-2` are two names
// to it (seen on the ICX6430, FastIron 08.0.30). A tree of the configuration
// holds the text as the switch does. A client of the model reads a Quoted
// leaf without them (Shown) and states it without them (Held).

// A client of the model reads every secret that is no key as its Mask,
// whatever the switch prints: an encrypted key can be decrypted, and an
// SNMPv3 digest authenticates as it is. A client that states the mask states
// the secret held there.

// masked reports whether a client reads n as its Mask.
func (n *Node) masked() bool {
	return n.Secret && n.parent != nil && !slices.Contains(n.parent.Keys, n.Name)
}

// Shown is v, a value of n, as a client of the model reads it: the Mask of a
// secret that is no key; that of a Quoted leaf without the pair of double
// quotes around it, where what stands between them is a value of the leaf.
func (n *Node) Shown(v string) string {
	if n.masked() {
		return n.Mask
	}
	if !n.Quoted || len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return v
	}
	inner := v[1 : len(v)-1]
	if got, err := n.Type.Canonical(inner); err != nil || got != inner {
		return v
	}
	return inner
}

// Shown is tree with the values of its Quoted and masked leaves as a client
// reads them; tree itself where it has none to change.
func Shown(root *Node, tree Tree) Tree {
	out, _, _ := requote(root, tree, nil, func(c *Node, _ Tree, v string) (string, error) { return c.Shown(v), nil })
	return out
}

// Held is tree, a configuration as a client states it, with each value of a
// Quoted or masked leaf the way held has it where held shows that value, so
// that the switch keeps its quotes and its secrets. A mask where held has no
// secret, and a password stated as the digest the switch prints (Localized),
// are errors. Any other value is typed as stated; one that
// would read otherwise once the switch holds it is an error.
func Held(root *Node, held, tree Tree) (Tree, error) {
	out, _, err := requote(root, tree, held, func(c *Node, h Tree, v string) (string, error) {
		if hv, ok := h[c.Name].(string); ok && c.Shown(hv) == v {
			return hv, nil
		}
		if c.masked() {
			switch {
			case v == c.Mask:
				return "", fmt.Errorf("%s: %q stands for the secret held there, and none is", c.path(), v)
			case c.Type.clearOnly && c.Type.isEncrypted(v):
				return "", fmt.Errorf("%s: a password or the mask, not the digest the switch prints", c.path())
			}
			return v, nil
		}
		if s := c.Shown(v); s != v {
			return "", fmt.Errorf("%s: %q would read as %q: text in double quotes reads without them, so a value cannot begin and end with one",
				c.path(), v, s)
		}
		return v, nil
	})
	return out, err
}

// requote is t, a tree of n, with the value of each Quoted leaf as value
// gives it for the leaf, the tree of other that stands where its holder
// does, and the value; t itself, and false, where nothing changes.
func requote(n *Node, t, other Tree, value func(c *Node, other Tree, v string) (string, error)) (Tree, bool, error) {
	out, changed := t, false
	set := func(name string, v any) {
		if !changed {
			out, changed = maps.Clone(t), true
		}
		out[name] = v
	}
	for _, c := range n.Children {
		if !c.reshown {
			continue
		}
		switch v := t[c.Name].(type) {
		case Tree:
			o, _ := other[c.Name].(Tree)
			got, differs, err := requote(c, v, o, value)
			if err != nil {
				return nil, false, err
			}
			if differs {
				set(c.Name, got)
			}
		case []Tree:
			others, _ := other[c.Name].([]Tree)
			var entries []Tree
			for i, e := range v {
				got, differs, err := requote(c, e, c.Entry(others, e), value)
				if err != nil {
					return nil, false, err
				}
				if !differs {
					continue
				}
				if entries == nil {
					entries = slices.Clone(v)
				}
				entries[i] = got
			}
			if entries != nil {
				set(c.Name, entries)
			}
		case string:
			got, err := value(c, other, v)
			if err != nil {
				return nil, false, err
			}
			if got != v {
				set(c.Name, got)
			}
		}
	}
	return out, changed, nil
}
