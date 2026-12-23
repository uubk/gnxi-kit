package plan

import "github.com/uubk/gnxi-kit/v2/cli/conf"

// Script plans desired for a switch without configuration, in two parts:
// first the settings that take effect after a reload only, then the rest.
// "write memory" and a reload belong between the two. Read-only values are
// left out, since a script cannot check them.
func Script(root *conf.Node, desired conf.Tree) (reload, rest Plan, err error) {
	all := filter(root, desired, false, false)
	first := filter(root, desired, true, false)
	if reload, err = New(root, conf.Tree{}, first); err != nil {
		return Plan{}, Plan{}, err
	}
	rest, err = New(root, first, all)
	return reload, rest, err
}

// Settable is tree without its read-only values, which no line sets.
func Settable(root *conf.Node, tree conf.Tree) conf.Tree {
	return filter(root, tree, false, false)
}

// ReloadFirst is current with the settings that take effect after a reload
// only as desired has them, and with the blocks of desired that lead to
// one: what a switch is to hold before "write memory" and a reload, so
// that the rest of desired is typed with those settings in effect.
func ReloadFirst(root *conf.Node, current, desired conf.Tree) conf.Tree {
	return conf.Clone(reloadFirst(root, current, desired))
}

func reloadFirst(n *conf.Node, current, desired conf.Tree) conf.Tree {
	out := conf.Tree{}
	for _, c := range n.Children {
		have, held := current[c.Name]
		want, wanted := desired[c.Name]
		switch {
		case c.Reload:
			if wanted {
				out[c.Name] = want
			}
		case c.Kind == conf.KContainer && held:
			sub, _ := want.(conf.Tree)
			out[c.Name] = reloadFirst(c, have.(conf.Tree), sub)
		case c.Kind == conf.KContainer && wanted:
			if sub := filter(c, want.(conf.Tree), true, false); sub != nil {
				out[c.Name] = sub
			}
		case c.Kind == conf.KList:
			there, _ := have.([]conf.Tree)
			wants, _ := want.([]conf.Tree)
			var kept []conf.Tree
			for _, e := range there {
				kept = append(kept, reloadFirst(c, e, c.Entry(wants, e)))
			}
			for _, e := range wants {
				if c.Entry(there, e) != nil {
					continue
				}
				if sub := filter(c, e, true, false); sub != nil {
					kept = append(kept, sub)
				}
			}
			if kept != nil {
				out[c.Name] = kept
			}
		case held:
			out[c.Name] = have
		}
	}
	return out
}

// filter copies tree without its read-only nodes; with reloadOnly it keeps
// only reload-only settings and the blocks that lead to them. within tells
// that n is such a setting.
func filter(n *conf.Node, tree conf.Tree, reloadOnly, within bool) conf.Tree {
	out := conf.Tree{}
	content := false
	for _, c := range n.Children {
		v, ok := tree[c.Name]
		within := within || c.Reload
		switch {
		case !ok || c.ReadOnly:
		case c.Kind == conf.KContainer:
			sub := filter(c, v.(conf.Tree), reloadOnly, within)
			if sub != nil {
				out[c.Name], content = sub, true
			}
		case c.Kind == conf.KList:
			var kept []conf.Tree
			for _, e := range v.([]conf.Tree) {
				if sub := filter(c, e, reloadOnly, within); sub != nil {
					kept = append(kept, sub)
				}
			}
			if kept != nil {
				out[c.Name], content = kept, true
			}
		case c.Cmd == "":
			// A leaf the line of n states goes with n.
			out[c.Name] = v
		case within || !reloadOnly:
			out[c.Name], content = v, true
		}
	}
	if reloadOnly && !within && !content {
		return nil
	}
	return out
}
