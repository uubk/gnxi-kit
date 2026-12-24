package conf

import (
	"fmt"
	"slices"
	"strings"
)

// Module names the YANG module generated from a grammar.
type Module struct {
	Name         string
	Namespace    string
	Prefix       string
	Organization string
	Description  string
	// Revision is the revision date of the module, which Capabilities
	// tells as its version.
	Revision string
}

// The YANG extensions that carry a node's command template and its
// evidence, and mark a Quoted leaf.
const (
	cliExtension      = "cli"
	evidenceExtension = "evidence"
	quotedExtension   = "quoted"
)

// imageNote says what an image is, for the description of its feature.
var imageNote = map[Image]string{
	SwitchImage: "which does not route and has a management address of its own",
	RouterImage: "which routes",
}

// feature is the YANG feature of the switches that run img.
func feature(img Image) string { return img.String() + "-image" }

type yangWriter struct {
	m Module
	b strings.Builder
	// config marks a module of configuration data of DataYANG.
	config bool
}

// meta writes the organization, description and revision of the module,
// those that are set.
func (w *yangWriter) meta() {
	w.line(0, "")
	if w.m.Organization != "" {
		w.line(1, "organization %q;", w.m.Organization)
	}
	w.line(1, "description %q;", w.m.Description)
	if w.m.Revision != "" {
		w.line(0, "")
		w.line(1, "revision %s;", w.m.Revision)
	}
}

// YANG writes the module of the grammar below root. Every node with a
// command carries it in the module's cli extension.
func YANG(m Module, root *Node) string {
	w := &yangWriter{m: m}
	w.line(0, "module %s {", m.Name)
	w.line(1, "yang-version 1.1;")
	w.line(1, "namespace %q;", m.Namespace)
	w.line(1, "prefix %s;", m.Prefix)
	w.line(0, "")
	w.line(1, "import ietf-inet-types { prefix inet; }")
	w.meta()
	w.line(0, "")
	w.line(1, "extension %s {", cliExtension)
	w.line(2, "argument template;")
	w.line(2, "description")
	w.line(3, "%q;", "The command line that sets the node. {name} takes the value of a leaf, "+
		"{} the value of the node itself, {name*} and {*} the rest of the line, "+
		"and [ ] encloses an optional part.")
	w.line(1, "}")
	w.line(0, "")
	w.line(1, "extension %s {", evidenceExtension)
	w.line(2, "argument level;")
	w.line(2, "description")
	levels := make([]string, 0, len(Evidences()))
	for _, e := range Evidences() {
		levels = append(levels, e.String())
	}
	w.line(3, "%q;", "How the command line of the node is known: "+strings.Join(levels, ", ")+
		". captured: seen in a configuration a switch printed; "+
		"printed: printed by a switch in a vendor manual; "+
		"typed: typed in a vendor manual only, so how the switch prints it is a guess. "+
		"A node without the statement has the level of its parent.")
	w.line(1, "}")
	w.line(0, "")
	w.line(1, "extension %s {", quotedExtension)
	w.line(2, "description")
	w.line(3, "%q;", "The switch holds the text of the leaf with the pair of double quotes it was typed in, "+
		"as part of the text. The value is the text without one such pair around it: "+
		"text the switch holds in quotes and the same text held without read alike. "+
		"A value that reads as the one held changes nothing, so the switch keeps its quotes; "+
		"another is typed without quotes. A value that begins and ends with a double quote is refused, "+
		"unless it is the value read.")
	w.line(1, "}")
	for _, img := range Images() {
		w.line(0, "")
		w.line(1, "feature %s {", feature(img))
		w.line(2, "description")
		w.line(3, "%q;", "The switch runs the "+img.String()+" image of the software, "+imageNote[img]+
			"; nodes only that image has depend on the feature.")
		w.line(1, "}")
	}

	types := map[string]*Type{}
	collectTypes(root, types)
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
	w.node(root, 1)
	w.line(0, "}")
	return w.b.String()
}

func (w *yangWriter) line(depth int, format string, args ...any) {
	if format == "" {
		w.b.WriteByte('\n')
		return
	}
	w.b.WriteString(strings.Repeat("  ", depth))
	fmt.Fprintf(&w.b, format, args...)
	w.b.WriteByte('\n')
}

func collectTypes(n *Node, into map[string]*Type) {
	if n.Type != nil {
		namedTypes(n.Type, into)
	}
	for _, c := range n.Children {
		collectTypes(c, into)
	}
}

func namedTypes(t *Type, into map[string]*Type) {
	if t.Name != "" {
		into[t.Name] = t
	}
	for _, m := range t.members {
		namedTypes(m, into)
	}
}

// terminated closes a type statement that has no body of its own.
func terminated(yang string) string {
	if strings.HasSuffix(yang, ";") || strings.HasSuffix(yang, "}") {
		return yang
	}
	return yang + ";"
}

func (w *yangWriter) node(n *Node, depth int) {
	keyword := map[Kind]string{
		KContainer: "container", KList: "list", KLeaf: "leaf",
		KLeafList: "leaf-list", KFlag: "leaf", KBool: "leaf",
	}[n.Kind]
	w.line(depth, "%s %s {", keyword, n.Name)
	if n.Cmd != "" {
		w.line(depth+1, "%s:%s %q;", w.m.Prefix, cliExtension, n.Cmd)
	}
	if n.parent == nil || n.Evidence != n.parent.Evidence {
		w.line(depth+1, "%s:%s %s;", w.m.Prefix, evidenceExtension, n.Evidence)
	}
	if n.Image != AnyImage && (n.parent == nil || n.Image != n.parent.Image) {
		w.line(depth+1, "if-feature %s;", feature(n.Image))
	}
	switch n.Kind {
	case KContainer:
		if n.Cmd != "" {
			w.line(depth+1, "presence %q;", "The command is configured.")
		}
	case KList:
		w.line(depth+1, "key %q;", strings.Join(n.Keys, " "))
		if !n.Sorted {
			w.line(depth+1, "ordered-by user;")
		}
	case KLeaf:
		if n.Quoted {
			w.line(depth+1, "%s:%s;", w.m.Prefix, quotedExtension)
		}
		if got, err := n.Type.Canonical(n.Mask); n.masked() && (err != nil || got != n.Mask) {
			// A client reads the mask, which is no value of the type.
			w.line(depth+1, "type union { type %s type enumeration { enum %q; } }", n.Type.statement(), n.Mask)
			break
		}
		w.line(depth+1, "type %s", n.Type.statement())
		// A key takes no default in YANG (RFC 7950 7.8.2).
		if n.Unprinted != "" && (n.parent == nil || !slices.Contains(n.parent.Keys, n.Name)) {
			w.line(depth+1, "default %q;", n.Unprinted)
		}
	case KLeafList:
		w.line(depth+1, "type %s", n.Type.statement())
		// The switch prints a ranged list sorted; any other list as entered.
		if n.Ranges == nil {
			w.line(depth+1, "ordered-by user;")
		}
	case KFlag:
		w.line(depth+1, "type empty;")
	case KBool:
		w.line(depth+1, "type boolean;")
		w.line(depth+1, "default %t;", n.Default)
	}
	for _, c := range n.Children {
		w.node(c, depth+1)
	}
	w.line(depth, "}")
}
