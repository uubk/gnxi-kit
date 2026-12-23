package conf

import (
	"encoding/base64"
	"reflect"
	"testing"
)

// A key prints after the digit 1 in a form of its own, after the digit 2
// as that form in base64. The values are made up from the characters
// measured.
func TestSameSecret(t *testing.T) {
	root, err := Compile(Container("root", "",
		Leaf("key", "key {}", Key, Secret("2 $.....")),
	))
	if err != nil {
		t.Fatal(err)
	}
	key := root.Child("key")
	const clear, first = "toffee-pony", "osGGnnMSsg\\"
	second := base64.StdEncoding.EncodeToString([]byte(first))
	cases := []struct {
		a, b string
		same bool
	}{
		{clear, clear, true},
		{clear, "1 $" + first, true},
		{clear, "2 $" + second, true},
		{"1 $" + first, "2 $" + second, true},
		{clear + "y", "2 $" + second, false},
		{"tofu", "1 $" + first, false},
		// A character no key measured has.
		{"tofu!", "1 $osG?!", false},
		{"2 $.....", "2 $" + second, false},
		{"2 $not base64", "1 $" + first, false},
	}
	for _, c := range cases {
		if got := key.SameSecret(c.a, c.b); got != c.same {
			t.Errorf("SameSecret(%q, %q) = %v; want %v", c.a, c.b, got, c.same)
		}
	}
	have := Tree{"key": "2 $" + second}
	if got := HeldSecrets(root, Tree{"key": clear}, have); got["key"] != have["key"] {
		t.Errorf("HeldSecrets keeps %q", got["key"])
	}
	if got := HeldSecrets(root, Tree{"key": "other"}, have); got["key"] != "other" {
		t.Errorf("HeldSecrets takes the held key for another: %q", got["key"])
	}
}

// A client reads a secret as its mask, and stating the mask keeps the
// secret held.
func TestMaskedSecrets(t *testing.T) {
	root, err := Compile(Container("root", "",
		Leaf("key", "key {}", Key, Secret("2 $....."), Overwrites()),
		List("community", "community {name} {access}", "name",
			Leaf("name", "", Key, Secret(".....")),
			Leaf("access", "", Enum("ro", "rw")),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	held := Tree{"key": "2 $LV5afDgzVg==", "community": []Tree{{"name": "public", "access": "ro"}}}
	shown := Shown(root, held)
	if shown["key"] != "2 $....." {
		t.Errorf("Shown key = %v; want the mask", shown["key"])
	}
	if name := shown["community"].([]Tree)[0]["name"]; name != "public" {
		t.Errorf("Shown community name = %v; a key is not masked", name)
	}
	if got, err := Held(root, held, shown); err != nil || got["key"] != held["key"] {
		t.Errorf("Held of the mask = %v, %v; want %v", got["key"], err, held["key"])
	}
	if got, err := Held(root, held, Tree{"key": "new"}); err != nil || got["key"] != "new" {
		t.Errorf("Held of a new key = %v, %v; want new", got["key"], err)
	}
	if got, err := Held(root, Tree{}, Tree{"key": "2 $....."}); err == nil {
		t.Errorf("Held of a mask with no secret held = %v; want an error", got)
	}
}

// The mask of a digest decodes as what a client read and stands for the
// digest held; the digest itself is no value a client states.
func TestMaskedDigest(t *testing.T) {
	root, err := Compile(Container("root", "",
		List("user", "user {name} auth {auth}", "name",
			Leaf("name", "", String),
			Leaf("auth", "", Localized(".....", 8, 20), Secret(".....")),
		),
	))
	if err != nil {
		t.Fatal(err)
	}
	held := Tree{"user": []Tree{{"name": "u", "auth": "0123456789abcdef0123456789abcdef"}}}
	data, err := MarshalJSON(Module{Name: "m"}, root, Shown(root, held))
	if err != nil {
		t.Fatal(err)
	}
	stated, err := UnmarshalJSON(Module{Name: "m"}, root, data)
	if err != nil {
		t.Fatalf("decoding what Get gives: %v", err)
	}
	if got, err := Held(root, held, stated); err != nil || !reflect.DeepEqual(got, held) {
		t.Errorf("Held = %v, %v; want %v", got, err, held)
	}
	if _, err := Held(root, held, held); err == nil {
		t.Errorf("Held takes the digest a client states")
	}
	if _, err := Held(root, held, Tree{"user": []Tree{{"name": "u", "auth": "maplesyrup"}}}); err != nil {
		t.Errorf("Held of a password: %v", err)
	}
}
