package conf

import (
	"reflect"
	"slices"
	"strings"
)

// setValue applies the line of a leaf and reports whether the leaf changed.
func setValue(h hit) (changed bool, err error) {
	c := h.node
	// A bool stated as false is a value, not a removal.
	create := !h.neg || c.Kind == KBool
	t := h.holder(create)
	if h.list != nil {
		holder := t
		entries, _ := holder[h.list.Name].([]Tree)
		i := entryIndex(entries, h.list, h.vals)
		switch {
		case i >= 0:
			t = entries[i]
		case !create:
			return false, refuse("%s is not configured", c.path())
		default:
			t = Tree{}
			for _, key := range h.list.Keys {
				t[key] = h.vals[key]
			}
			holder[h.list.Name] = append(slices.Clone(entries), t)
		}
		defer prune(holder, h.list, t)
	}
	own := h.vals[""]
	switch {
	case c.Kind == KFlag:
		on := t[c.Name] == true
		if h.neg && !on {
			return false, refuse("%s is not configured", c.path())
		}
		if !h.neg && on && c.Repeat == RepeatRefused {
			return false, refuse("%s is set already", c.path())
		}
		setOrDelete(t, c.Name, true, !h.neg)
		return on == h.neg, nil
	case c.Kind == KBool:
		old, state := c.Default, !h.neg
		if v, ok := t[c.Name].(bool); ok {
			old = v
		}
		setOrDelete(t, c.Name, state, state != c.Default)
		return old != state, nil
	case c.Kind == KLeafList && c.PerLine:
		return setMembers(c, t, []string{own.(string)}, h.neg)
	case c.Kind == KLeafList && c.Ranges != nil && c.Overwrite:
		old, _ := t[c.Name].([]string)
		var now []string
		if !h.neg {
			now = c.Ranges.Sort(own.([]string))
		}
		setOrDelete(t, c.Name, now, len(now) > 0)
		return !slices.Equal(old, now), nil
	case c.Kind == KLeafList && (c.Ranges != nil || c.Members):
		return setMembers(c, t, own.([]string), h.neg)
	}
	old, has := t[c.Name]
	same := reflect.DeepEqual(old, own)
	if h.neg && c.Type.blanks {
		// The ICX6430 takes "no snmp-server location" with the blanks of
		// the text other than it holds them.
		o, _ := old.(string)
		w, _ := own.(string)
		same = strings.Join(strings.Fields(o), " ") == strings.Join(strings.Fields(w), " ")
	}
	switch {
	case h.neg && (!has || (own != nil && !same)):
		return false, refuse("%s is not configured with that value", c.path())
	case h.neg && c.Once, has && !same && c.Once:
		return false, refuse("%s cannot be changed", c.path())
	case h.neg:
		delete(t, c.Name)
		return true, nil
	case has && !same && !c.Overwrite:
		return false, refuse("%s has another value; remove it first", c.path())
	case has && same && c.Repeat == RepeatRefused:
		return false, refuse("%s holds that value already", c.path())
	}
	t[c.Name] = own
	return !same, nil
}

func setOrDelete(t Tree, name string, v any, set bool) {
	if set {
		t[name] = v
	} else {
		delete(t, name)
	}
}

// setMembers adds values to a leaf-list that holds each value once, or
// removes them.
func setMembers(c *Node, t Tree, values []string, remove bool) (bool, error) {
	old, _ := t[c.Name].([]string)
	if !remove && c.Repeat == RepeatTaken {
		values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return slices.Contains(old, v) })
		if len(values) == 0 {
			return false, nil
		}
	}
	for _, v := range values {
		if slices.Contains(old, v) != remove {
			if remove {
				return false, refuse("%s does not hold %s", c.path(), v)
			}
			return false, refuse("%s holds %s already", c.path(), v)
		}
	}
	var now []string
	if remove {
		now = slices.DeleteFunc(slices.Clone(old), func(v string) bool { return slices.Contains(values, v) })
	} else {
		now = append(slices.Clone(old), values...)
	}
	setOrDelete(t, c.Name, now, len(now) > 0)
	return true, nil
}

// prune drops entry from a list without a command once no command of the
// entry is left.
func prune(holder Tree, list *Node, entry Tree) {
	for _, c := range list.Children {
		if v, ok := entry[c.Name].(bool); ok && c.Kind == KBool && v == c.Default {
			delete(entry, c.Name)
		}
	}
	if !list.bare(entry) {
		return
	}
	entries, _ := holder[list.Name].([]Tree)
	if i := entryIndex(entries, list, entry); i >= 0 {
		setEntries(holder, list, slices.Delete(slices.Clone(entries), i, i+1))
	}
}
