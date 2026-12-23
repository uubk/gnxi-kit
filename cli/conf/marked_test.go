package conf

import (
	"reflect"
	"slices"
	"testing"
)

// markedGrammar has texts a switch prints between two "^C", as IOS does.
func markedGrammar(t *testing.T) *Node {
	t.Helper()
	text := Marked("^C")
	root, err := Compile(Container("root", "",
		Leaf("login", "banner login {}", text, Body(), Overwrites(), Remove("no banner login")),
		Leaf("motd", "banner motd {}", text, Body(), Overwrites(), Remove("no banner motd")),
		Leaf("hostname", "hostname {}", String, Overwrites()),
	))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestMarkedText(t *testing.T) {
	root := markedGrammar(t)
	cases := []struct {
		name string
		// printed is what the switch prints, value what a tree holds of it
		// and typed the lines that set it.
		printed string
		value   string
		typed   []string
	}{
		{"one line", "banner motd ^CAuthorized access only^C\n", "Authorized access only", []string{"banner motd $Authorized access only$"}},
		{"several lines", "banner motd ^C\nline one\nline two with a # hash^C\n", "line one\nline two with a # hash",
			[]string{"banner motd $", "line one", "line two with a # hash$"}},
		{"the mark on a line of its own", "banner motd ^C\nline one\n\nline three\n^C\n", "line one\n\nline three\n",
			[]string{"banner motd $", "line one", "", "line three", "$"}},
		{"a delimiter in the text", "banner motd ^Ccosts $5^C\n", "costs $5", []string{"banner motd #costs $5#"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text := c.printed + "!\nhostname sw\n!\nend\n"
			tree, unparsed := Parse(root, text)
			if len(unparsed) != 0 {
				t.Fatalf("lines without a command: %+v", unparsed)
			}
			if want := (Tree{"motd": c.value, "hostname": "sw"}); !reflect.DeepEqual(tree, want) {
				t.Fatalf("tree %q; want %q", tree, want)
			}
			if got := Render(root, tree); got != text {
				t.Errorf("rendered:\n%q\nwant:\n%q", got, text)
			}
			cmd, ok := root.Child("motd").Command(tree, c.value, false)
			if got := append([]string{cmd.Line}, cmd.Continuation...); !ok || !slices.Equal(got, c.typed) {
				t.Errorf("typed %q, %v; want %q", got, ok, c.typed)
			}
			cfg := NewConfig(root, Tree{})
			k := cfg.Cursor()
			for _, line := range c.typed {
				if _, err := k.Line(line); err != nil {
					t.Fatalf("%q: %v", line, err)
				}
			}
			if got := cfg.Tree()["motd"]; got != c.value || k.InText() {
				t.Errorf("the lines typed leave %q, in a text %v; want %q", got, k.InText(), c.value)
			}
		})
	}
}

// A text typed after the delimiter on its line prints after the mark.
func TestMarkedTextOnItsLine(t *testing.T) {
	root := markedGrammar(t)
	tree, unparsed := Parse(root, "banner login ^Cfirst\nhostname inside\nlast^C\nhostname sw\nend\n")
	if len(unparsed) != 0 {
		t.Fatalf("lines without a command: %+v", unparsed)
	}
	if want := (Tree{"login": "first\nhostname inside\nlast", "hostname": "sw"}); !reflect.DeepEqual(tree, want) {
		t.Errorf("tree %q; want %q", tree, want)
	}
}
