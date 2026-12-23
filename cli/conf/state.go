package conf

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Counter64 is a counter that only grows, held and encoded as its digits.
var Counter64 = word("", "yang:counter64;", func(s string) (string, error) {
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return "", fmt.Errorf("%q is not a counter", s)
	}
	return strconv.FormatUint(v, 10), nil
}).as(ScalarUint)

// DateAndTime is an RFC 3339 timestamp, as YANG date-and-time holds it.
var DateAndTime = word("", "yang:date-and-time;", func(s string) (string, error) {
	if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
		return "", fmt.Errorf("%q is not a date and time", s)
	}
	return s, nil
})

// Verbatim is text as the switch prints it, blanks and all, in read-only
// data: no node with a command takes it. A path names a key of it as
// printed.
var Verbatim = &Type{
	YANG: "string;", Words: 1, blanks: true, printed: true,
	parse:  func(w []string) (string, error) { return w[0], nil },
	format: func(v string) []string { return []string{v} },
}

// Uint32 and Uint64 are unsigned integers of any value.
var (
	Uint32 = unsigned("uint32;", 32)
	Uint64 = unsigned("uint64;", 64)
)

func unsigned(yang string, bits int) *Type {
	t := word("", yang, func(s string) (string, error) {
		v, err := strconv.ParseUint(s, 10, bits)
		if err != nil {
			return "", fmt.Errorf("%q is not a number of %d bits", s, bits)
		}
		return strconv.FormatUint(v, 10), nil
	})
	// YANG encodes 64-bit integers as JSON strings.
	t.Numeric = bits < 64
	return t.as(ScalarUint)
}

// Decimal is a decimal number with digits digits after the point, held with
// all of them.
func Decimal(digits int) *Type {
	return word("", fmt.Sprintf("decimal64 { fraction-digits %d; }", digits), func(s string) (string, error) {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return "", fmt.Errorf("%q is not a decimal number", s)
		}
		return strconv.FormatFloat(v, 'f', digits, 64), nil
	}).as(ScalarDecimal)
}

// Doc describes the node in the YANG module of read-only data.
func Doc(text string) Option { return func(n *Node) { n.Doc = text } }

// StateYANG writes the module of read-only data (config false) below root,
// whose nodes have no command.
func StateYANG(m Module, root *Node) string { return dataYANG(m, root, false) }

// DataYANG writes the module of configuration data below root whose nodes
// have no command: data the gateway holds, not a switch.
func DataYANG(m Module, root *Node) string { return dataYANG(m, root, true) }

func dataYANG(m Module, root *Node, config bool) string {
	w := &yangWriter{m: m, config: config}
	w.line(0, "module %s {", m.Name)
	w.line(1, "yang-version 1.1;")
	w.line(1, "namespace %q;", m.Namespace)
	w.line(1, "prefix %s;", m.Prefix)
	types := map[string]*Type{}
	collectTypes(root, types)
	var imports []string
	for _, imp := range []struct{ prefix, module string }{{"inet", "ietf-inet-types"}, {"yang", "ietf-yang-types"}} {
		if usesPrefix(root, types, imp.prefix+":") {
			imports = append(imports, fmt.Sprintf("import %s { prefix %s; }", imp.module, imp.prefix))
		}
	}
	if len(imports) > 0 {
		w.line(0, "")
	}
	for _, imp := range imports {
		w.line(1, "%s", imp)
	}
	w.meta()
	names := make([]string, 0, len(types))
	for name := range types {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		w.line(0, "")
		w.line(1, "typedef %s {", name)
		w.line(2, "type %s", terminated(types[name].YANG))
		w.line(1, "}")
	}
	w.line(0, "")
	w.stateNode(root, 1)
	w.line(0, "}")
	return w.b.String()
}

// usesPrefix reports whether a type below n, or a typedef, names a type of
// the module imported as prefix.
func usesPrefix(n *Node, typedefs map[string]*Type, prefix string) bool {
	for _, t := range typedefs {
		if strings.Contains(t.YANG, prefix) {
			return true
		}
	}
	var uses func(n *Node) bool
	uses = func(n *Node) bool {
		if n.Type != nil && n.Type.Name == "" && strings.Contains(n.Type.YANG, prefix) {
			return true
		}
		return slices.ContainsFunc(n.Children, uses)
	}
	return uses(n)
}

func (w *yangWriter) stateNode(n *Node, depth int) {
	keyword := map[Kind]string{
		KContainer: "container", KList: "list", KLeaf: "leaf",
		KLeafList: "leaf-list", KFlag: "leaf", KBool: "leaf",
	}[n.Kind]
	w.line(depth, "%s %s {", keyword, n.Name)
	if depth == 1 && !w.config {
		w.line(depth+1, "config false;")
	}
	if n.Kind == KList {
		w.line(depth+1, "key %q;", strings.Join(n.Keys, " "))
		if w.config {
			w.line(depth+1, "ordered-by user;")
		}
	}
	if n.Doc != "" {
		w.line(depth+1, "description %q;", n.Doc)
	}
	switch n.Kind {
	case KLeaf, KLeafList:
		w.line(depth+1, "type %s", n.Type.statement())
	case KFlag:
		w.line(depth+1, "type empty;")
	case KBool:
		w.line(depth+1, "type boolean;")
	}
	for _, c := range n.Children {
		w.stateNode(c, depth+1)
	}
	w.line(depth, "}")
}
