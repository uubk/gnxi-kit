// Package schema describes device-independent YANG modules.
package schema

// Kind is the kind of a node.
type Kind int

const (
	Container Kind = iota
	// List entries are identified by all their key leaves.
	List
	Leaf
	LeafList
	// Flag is a leaf without a value.
	Flag
)

// Node is a node of a schema tree.
type Node struct {
	// Name is the YANG identifier, unique among siblings.
	Name string
	// NativeName names the node on a backend whose identifiers need not be YANG identifiers.
	NativeName string
	Kind       Kind
	Keys       []string
	// UserOrdered marks a configuration List whose entry order carries meaning.
	UserOrdered bool
	Secret      bool
	// NonPresence marks a grouping container whose existence carries no data.
	NonPresence bool
	// Type is the type of a Leaf or LeafList.
	Type Type
	// YANGType is the declared type statement (after "type") of a native
	// grammar, ending in ";" or "}". Type still determines the wire
	// encoding; the module imports the type modules it names.
	YANGType string
	Help     string
	// Normalize supplies the canonical spelling from a native grammar.
	Normalize func(string) (string, error) `json:"-"`
	// Defaults is empty for no default. A leaf takes at most one.
	Defaults []string
	Children []*Node
	// Module is the name of the module the node belongs to; the same for
	// a whole tree. Bind sets it.
	Module            string
	refScope, refLeaf *Node
}

// Reference returns the ancestor that scopes a leafref and its destination leaf.
func (n *Node) Reference() (scope, leaf *Node) { return n.refScope, n.refLeaf }

func (n *Node) Canonical(value string) (string, error) {
	if n.Normalize != nil {
		return n.Normalize(value)
	}
	return n.Type.Canonical(value)
}

// Child returns the child with the YANG name, nil when there is none.
func (n *Node) Child(name string) *Node {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// Schema is a YANG module: the configuration or a module of state.
type Schema struct {
	// Module, Namespace and Prefix of the YANG module.
	Module, Namespace, Prefix string
	Organization              string
	// Description of the module, and Revision as YYYY-MM-DD.
	Description, Revision string
	RevisionDescription   string
	// Typedefs maps native type names to their YANG type statements.
	Typedefs map[string]string
	// Plain omits the kit's secret extension for modules without it.
	Plain bool
	// NativeNameExtension publishes differing native names, with argument "name".
	NativeNameExtension, NativeNameDescription string
	// State marks a module of read-only data.
	State bool
	// Root is the top container.
	Root *Node
}

// Bind assigns the module to every node. Each list key names a non-secret
// child leaf. The schema is read-only once bound.
func (s *Schema) Bind() *Schema {
	parents := map[*Node]*Node{}
	var visit func(*Node)
	visit = func(n *Node) {
		n.Module = s.Module
		if n.Secret && n.Kind != Leaf && n.Kind != LeafList {
			panic("schema: only leaves can be secret")
		}
		if (n.Kind == List) != (len(n.Keys) > 0) {
			panic("schema: invalid key declaration on " + n.Name)
		}
		seen := map[string]bool{}
		for _, k := range n.Keys {
			c := n.Child(k)
			if seen[k] || c == nil || c.Kind != Leaf || c.Secret {
				panic("schema: invalid list key " + k)
			}
			seen[k] = true
		}
		for _, c := range n.Children {
			if _, shared := parents[c]; shared || c == s.Root || n.Child(c.Name) != c {
				panic("schema: duplicate child " + c.Name)
			}
			parents[c] = n
			visit(c)
		}
	}
	visit(s.Root)
	s.bindReferences(parents)
	return s
}
