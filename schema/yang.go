package schema

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var revisionDate = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

var yangTypes = map[Base]string{
	String:      "string",
	Int32:       "int32",
	Uint32:      "uint32",
	IPv4Address: "inet:ipv4-address",
	IPv6Address: "inet:ipv6-address",
	IPAddress:   "inet:ip-address",
	IPv4Prefix:  "inet:ipv4-prefix",
	IPv6Prefix:  "inet:ipv6-prefix",
	IPPrefix:    "inet:ip-prefix",
	MACAddress:  "yang:mac-address",
	Counter64:   "yang:counter64",
	Boolean:     "boolean",
	Uint64:      "uint64",
}

// YANG writes the YANG module of the schema.
func (s *Schema) YANG(w io.Writer) error {
	if !revisionDate.MatchString(s.Revision) {
		return fmt.Errorf("module %s: revision %q is no date", s.Module, s.Revision)
	}
	y := &yangWriter{prefix: s.Prefix, state: s.State, nativeName: s.NativeNameExtension}
	y.open("module " + s.Module)
	y.line("yang-version 1.1;")
	y.line("namespace %s;", quote(s.Namespace))
	y.line("prefix %s;", s.Prefix)
	y.line("")
	if uses(s.Root, "inet:") {
		y.line("import ietf-inet-types { prefix inet; }")
	}
	if uses(s.Root, "yang:") {
		y.line("import ietf-yang-types { prefix yang; }")
	}
	if uses(s.Root, "") {
		y.line("")
	}
	if s.Organization != "" {
		y.line("organization %s;", quote(s.Organization))
	}
	y.line("description %s;", quote(s.Description))
	y.line("")
	if s.RevisionDescription == "" {
		y.line("revision %s;", s.Revision)
	} else {
		y.open("revision " + s.Revision)
		y.line("description %s;", quote(s.RevisionDescription))
		y.close()
	}
	if y.nativeName != "" {
		y.open("extension " + y.nativeName)
		y.line("argument name;")
		y.line("description %s;", quote(s.NativeNameDescription))
		y.close()
	}
	if !s.Plain {
		y.line("extension secret { description %s; }", quote("A sensitive value."))
	}
	for _, name := range slices.Sorted(maps.Keys(s.Typedefs)) {
		y.line("")
		y.open("typedef " + name)
		y.line("type %s", s.Typedefs[name])
		y.close()
	}
	y.line("")
	y.node(s.Root, true)
	y.close()
	_, err := w.Write(y.w.Bytes())
	return err
}

// uses reports whether a type below n is written with the prefix; with ""
// whether one is written with any prefix.
func uses(n *Node, prefix string) bool {
	if n.Kind == Leaf || n.Kind == LeafList {
		name := yangTypes[n.Type.Base]
		if n.YANGType != "" {
			name = n.YANGType
		}
		if prefix == "" {
			return strings.Contains(name, ":")
		}
		return strings.Contains(name, prefix)
	}
	for _, c := range n.Children {
		if uses(c, prefix) {
			return true
		}
	}
	return false
}

type yangWriter struct {
	w          bytes.Buffer
	depth      int
	prefix     string
	nativeName string
	// state is set for a module of read-only data.
	state bool
}

func (y *yangWriter) line(format string, args ...any) {
	if format == "" {
		y.w.WriteByte('\n')
		return
	}
	y.w.WriteString(strings.Repeat("  ", y.depth))
	fmt.Fprintf(&y.w, format, args...)
	y.w.WriteByte('\n')
}

func (y *yangWriter) open(statement string) {
	y.line("%s {", statement)
	y.depth++
}

func (y *yangWriter) close() {
	y.depth--
	y.line("}")
}

func (y *yangWriter) node(n *Node, top bool) {
	switch n.Kind {
	case Container:
		y.open("container " + n.Name)
		y.common(n)
		switch {
		case y.state && top:
			y.line("config false;")
		case !y.state && !top:
			y.line("presence %s;", quote("Configured."))
		}
		y.children(n)
	case List:
		y.open("list " + n.Name)
		y.line("key %s;", quote(strings.Join(n.Keys, " ")))
		y.common(n)
		if n.UserOrdered && !y.state {
			y.line("ordered-by user;")
		}
		y.children(n)
	case Leaf:
		y.open("leaf " + n.Name)
		y.common(n)
		y.typ(n)
	case LeafList:
		y.open("leaf-list " + n.Name)
		y.common(n)
		y.typ(n)
		if !y.state {
			y.line("ordered-by user;")
		}
	case Flag:
		y.open("leaf " + n.Name)
		y.common(n)
		y.line("type empty;")
	}
	for _, d := range n.Defaults {
		y.line("default %s;", quote(d))
	}
	y.close()
}

func (y *yangWriter) common(n *Node) {
	if y.nativeName != "" && n.NativeName != "" && n.NativeName != n.Name {
		y.line("%s:%s %s;", y.prefix, y.nativeName, quote(n.NativeName))
	}
	if n.Secret {
		y.line("%s:secret;", y.prefix)
	}
	if n.Help != "" {
		y.line("description %s;", quote(n.Help))
	}
}

func (y *yangWriter) children(n *Node) {
	for _, c := range n.Children {
		y.node(c, false)
	}
}

func (y *yangWriter) typ(n *Node) {
	if n.YANGType != "" {
		y.line("type %s", n.YANGType)
		return
	}
	t := n.Type
	if t.Path != "" {
		y.line("type leafref { path %s; }", quote(t.Path))
		return
	}
	if t.Pattern != "" {
		y.line("type string { pattern %s; }", quote(t.Pattern))
		return
	}
	switch t.Base {
	case Int32, Uint32:
		if len(t.Ranges) == 0 {
			y.line("type %s;", yangTypes[t.Base])
			return
		}
		y.line("type %s { range %s; }", yangTypes[t.Base], quote(rangeText(t.Ranges)))
	case Decimal:
		y.line("type decimal64 { fraction-digits %d; }", decimalDigits)
	case Enum:
		y.open("type enumeration")
		seen := map[string]bool{}
		for _, e := range t.Enum {
			if !seen[e] {
				seen[e] = true
				y.line("enum %s;", quote(e))
			}
		}
		y.close()
	default:
		y.line("type %s;", yangTypes[t.Base])
	}
}

// rangeText writes the ranges ascending and disjoint, as YANG wants them.
func rangeText(ranges []Range) string {
	sorted := append([]Range(nil), ranges...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Min < sorted[j].Min })
	merged := sorted[:1]
	for _, r := range sorted[1:] {
		last := &merged[len(merged)-1]
		if r.Min <= last.Max {
			last.Max = max(last.Max, r.Max)
			continue
		}
		merged = append(merged, r)
	}
	parts := make([]string, len(merged))
	for i, r := range merged {
		if r.Min == r.Max {
			parts[i] = fmt.Sprint(r.Min)
			continue
		}
		parts[i] = fmt.Sprintf("%d..%d", r.Min, r.Max)
	}
	return strings.Join(parts, " | ")
}

var quoter = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`)

func quote(s string) string { return `"` + quoter.Replace(s) + `"` }
