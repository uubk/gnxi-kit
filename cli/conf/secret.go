package conf

import (
	"encoding/base64"
	"strings"
)

// The ICX6430 on 08.0.30u prints a key typed in clear text after the digit
// 1 or 2 ("mac-authentication password-override 1 $...", "radius-server
// key 2 $..."). The string after "2 $" is the string after "1 $" in base64
// (two keys, each seen in both forms), and the same key prints the same
// way each time it is typed. The string after "1 $" has a character for
// each character of the key, the same one wherever it stands in the two
// keys measured; keyChars holds the characters those keys had. What the
// other characters become, and whether a character becomes the same one at
// positions not measured, is not known.
var keyChars = map[rune]rune{
	'-': 'M', 'c': 'd', 'e': 'n', 'f': 'G', 'k': 'D', 'n': 'g', 'o': 's',
	'p': 'S', 's': '-', 't': 'o', 'w': '+', 'y': '\\',
}

// Prefixes of the encrypted forms of a key.
const (
	keyForm1 = "1 $"
	keyForm2 = "2 $"
)

// firstForm is key in the form after the digit 1, without "1 $": as it
// stands for an encrypted key, decoded from base64 for the form after the
// digit 2, encrypted by keyChars for a key in clear text. It reports false
// where that form is not known.
func firstForm(t *Type, key string) (string, bool) {
	switch {
	case strings.HasPrefix(key, keyForm1):
		return key[len(keyForm1):], true
	case strings.HasPrefix(key, keyForm2):
		b, err := base64.StdEncoding.DecodeString(key[len(keyForm2):])
		return string(b), err == nil
	case t.isEncrypted(key):
		return "", false
	}
	var out strings.Builder
	for _, r := range key {
		e, ok := keyChars[r]
		if !ok {
			return "", false
		}
		out.WriteRune(e)
	}
	return out.String(), key != ""
}

// SameSecret reports whether a and b, values of the secret leaf n, are the
// same key in the forms the switch takes: equal, or one form of the other
// as far as it is known. A mask is the same as nothing but itself.
func (n *Node) SameSecret(a, b string) bool {
	if a == b {
		return true
	}
	if !n.Secret || a == n.Mask || b == n.Mask {
		return false
	}
	if n.Type.same != nil {
		return n.Type.same(a, b)
	}
	if n.Type != Key {
		return false
	}
	fa, okA := firstForm(n.Type, a)
	fb, okB := firstForm(n.Type, b)
	return okA && okB && fa == fb
}

// Sealed reports whether v, a value of the secret leaf n as the switch
// prints it, is one no value in clear text can be told the same as.
func (n *Node) Sealed(v string) bool {
	return n.Secret && v != n.Mask && n.Type.sealed != nil && n.Type.sealed(v)
}

// HeldSecrets is a copy of want with each secret that is the same as the
// one have holds at its place (SameSecret) in have's form, so that a plan
// does not type it again.
func HeldSecrets(n *Node, want, have Tree) Tree {
	out := Clone(want)
	heldSecrets(n, out, have)
	return out
}

func heldSecrets(n *Node, want, have Tree) {
	if have == nil {
		return
	}
	for _, c := range n.Children {
		switch v := want[c.Name].(type) {
		case Tree:
			sub, _ := have[c.Name].(Tree)
			heldSecrets(c, v, sub)
		case []Tree:
			held, _ := have[c.Name].([]Tree)
			for _, e := range v {
				heldSecrets(c, e, c.Entry(held, e))
			}
		case string:
			if h, ok := have[c.Name].(string); ok && c.Secret && c.SameSecret(v, h) {
				want[c.Name] = h
			}
		}
	}
}
