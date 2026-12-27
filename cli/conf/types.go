package conf

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Type is the type of a leaf value: how it reads on a command line and how
// it is declared in YANG. Values are held as strings in one canonical form.
type Type struct {
	// Name is the YANG typedef, or empty when YANG is used in place.
	Name string
	// YANG is the type statement without the leading "type".
	YANG string
	// Words is how many words the value takes on a command line, 0 when
	// that depends on the value.
	Words int
	// Numeric values are JSON numbers.
	Numeric bool

	parse  func(words []string) (string, error)
	format func(value string) []string
	// take is how many of words, from the first, can hold a value, 0 when
	// none; nil when the value takes Words words.
	take func(words []string) int
	// members are the types of a union.
	members []*Type
	// encrypted reports whether a secret value is in the form the switch
	// prints it in, so that it prints it as it is.
	encrypted func(value string) bool
	// clearOnly marks a secret a client of the model states in clear text
	// alone, never in the form the switch prints.
	clearOnly bool
	// enum are the values of an enumeration.
	enum []string
	// blanks marks text that runs to the end of the line and keeps the
	// blanks between its words as typed.
	blanks bool
	// lines marks text that may hold line breaks.
	lines bool
	// printed marks text the switch prints and nothing types.
	printed bool
	// scalar is the kind of scalar a value is.
	scalar Scalar
	// order compares two values and reports whether both are of the type.
	order func(x, y string) (int, bool)
	// mark is what the switch prints text between, whatever delimiter it
	// was typed between (Marked).
	mark string
	// same reports whether two values that differ are one secret in two
	// forms (SameAs).
	same func(a, b string) bool
	// sealed reports whether a printed value is one that no value in clear
	// text can be told the same as (Sealed).
	sealed func(printed string) bool
}

// delimited reports whether a value is text typed between two delimiters.
func (t *Type) delimited() bool { return t != nil && t.lines }

// SameAs is t with same telling whether two values that differ are one
// secret in two of the forms the switch takes it in: a key and what it is
// encrypted to, a password and its digest.
func (t *Type) SameAs(same func(a, b string) bool) *Type {
	c := *t
	c.same = same
	return &c
}

// Sealed is t with sealed telling which printed values no value in clear
// text can be told the same as, such as a key encrypted under a key the
// switch never prints: a plan types such a secret again whenever it is
// stated.
func (t *Type) Sealed(sealed func(printed string) bool) *Type {
	c := *t
	c.sealed = sealed
	return &c
}

// Scalar is the kind of scalar a value of a type is, however it is held.
type Scalar int

// The kinds of scalars: text, an unsigned integer of any width, and a
// decimal number.
const (
	ScalarString Scalar = iota
	ScalarUint
	ScalarDecimal
)

// Scalar is the kind of scalar a value of t is.
func (t *Type) Scalar() Scalar {
	if t == nil {
		return ScalarString
	}
	return t.scalar
}

// as makes the values of t scalars of kind s.
func (t *Type) as(s Scalar) *Type {
	t.scalar = s
	return t
}

// isEncrypted reports whether v, a secret value, is in the form the switch
// prints it in.
func (t *Type) isEncrypted(v string) bool { return t != nil && t.encrypted != nil && t.encrypted(v) }

// Encrypted reports whether v, a secret value, is in the form the switch
// prints it in.
func (t *Type) Encrypted(v string) bool { return t.isEncrypted(v) }

// isPrinted reports whether t is text the switch prints and nothing types.
func (t *Type) isPrinted() bool { return t != nil && t.printed }

// FreeText reports whether a value of t is text that runs to the end of the
// line.
func (t *Type) FreeText() bool { return t != nil && t.blanks }

// Values are the values of an enumeration, none for another type.
func (t *Type) Values() []string { return slices.Clone(t.enum) }

// OrderedBy makes values of t order as compare tells, which reports false
// for values it does not read.
func (t *Type) OrderedBy(compare func(x, y string) (int, bool)) *Type {
	t.order = compare
	return t
}

// ordered compares two values as the type orders them, and reports whether
// it orders them at all.
func (t *Type) ordered(x, y string) (int, bool) {
	if t == nil || t.order == nil {
		return 0, false
	}
	return t.order(x, y)
}

// width is how many of words, from the first, can hold a value, 0 when none.
func (t *Type) width(words []string) int {
	if t.take != nil {
		return t.take(words)
	}
	if len(words) < t.Words {
		return 0
	}
	return t.Words
}

// statement is the YANG type statement of t without the leading "type".
func (t *Type) statement() string {
	if t.Name != "" {
		return t.Name + ";"
	}
	return terminated(t.YANG)
}

func word(name, yang string, check func(string) (string, error)) *Type {
	return &Type{
		Name: name, YANG: yang, Words: 1,
		parse: func(w []string) (string, error) {
			if check == nil {
				return w[0], nil
			}
			return check(w[0])
		},
		format: func(v string) []string { return []string{v} },
	}
}

// Word is one word that canon turns into the form the switch holds it in,
// or refuses; a YANG string.
func Word(canon func(string) (string, error)) *Type { return word("", "string;", canon) }

// Typedef is Word as a YANG typedef called name with the type statement
// yang.
func Typedef(name, yang string, canon func(string) (string, error)) *Type {
	return word(name, yang, canon)
}

// Phrase is a value of a fixed number of words that canon turns into the
// form the switch holds it in, its words joined by blanks, or refuses; a
// YANG typedef called name with the type statement yang.
func Phrase(name, yang string, words int, canon func(words []string) (string, error)) *Type {
	return &Type{Name: name, YANG: yang, Words: words, parse: canon, format: strings.Fields}
}

// Pattern is one word that matches the regular expression re, a YANG
// typedef called name.
func Pattern(name, re string) *Type {
	compiled := regexp.MustCompile("^(?:" + re + ")$")
	return word(name, fmt.Sprintf("string { pattern '%s'; }", re), func(s string) (string, error) {
		if !compiled.MatchString(s) {
			return "", fmt.Errorf("%q is not a %s", s, name)
		}
		return s, nil
	})
}

func address(name, yang string, accept func(netip.Addr) bool) *Type {
	return word(name, yang, func(s string) (string, error) {
		a, err := netip.ParseAddr(s)
		if err != nil || !accept(a) {
			return "", fmt.Errorf("%q is not an %s", s, name)
		}
		return a.String(), nil
	})
}

// Uint is an unsigned integer in [min, max].
func Uint(min, max uint64) *Type {
	base := "uint64"
	switch {
	case max <= 0xff:
		base = "uint8"
	case max <= 0xffff:
		base = "uint16"
	case max <= 0xffffffff:
		base = "uint32"
	}
	t := word("", fmt.Sprintf(`%s { range "%d..%d"; }`, base, min, max), func(s string) (string, error) {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil || v < min || v > max {
			return "", fmt.Errorf("%q is not a number in %d..%d", s, min, max)
		}
		return strconv.FormatUint(v, 10), nil
	})
	// YANG encodes 64-bit integers as JSON strings.
	t.Numeric = base != "uint64"
	return t.as(ScalarUint)
}

// UintStep is Uint whose values are multiples of step: one between two is
// rounded up to the next, as a switch that changes such a value does.
func UintStep(min, max, step uint64) *Type {
	t := Uint(min, max)
	check := t.parse
	t.parse = func(w []string) (string, error) {
		s, err := check(w)
		if err != nil {
			return "", err
		}
		v, _ := strconv.ParseUint(s, 10, 64)
		if v%step != 0 {
			v += step - v%step
		}
		if v > max {
			return "", fmt.Errorf("%q is not a number in %d..%d", w[0], min, max)
		}
		return strconv.FormatUint(v, 10), nil
	}
	return t
}

// Enum is one of the given values. A value may be several words.
func Enum(values ...string) *Type {
	var b strings.Builder
	b.WriteString("enumeration {")
	words := 1
	for _, v := range values {
		if strings.Contains(v, " ") {
			fmt.Fprintf(&b, " enum %q;", v)
			words = 0
		} else {
			fmt.Fprintf(&b, " enum %s;", v)
		}
	}
	b.WriteString(" }")
	return &Type{
		YANG: b.String(), Words: words, enum: slices.Clone(values),
		take: func(w []string) int {
			longest := 0
			for _, v := range values {
				vw := strings.Fields(v)
				if len(vw) > longest && len(w) >= len(vw) && slices.Equal(w[:len(vw)], vw) {
					longest = len(vw)
				}
			}
			return longest
		},
		parse: func(w []string) (string, error) {
			s := strings.Join(w, " ")
			if slices.Contains(values, s) {
				return s, nil
			}
			return "", fmt.Errorf("%q is not one of %s", s, strings.Join(values, ", "))
		},
		format: strings.Fields,
	}
}

// text is free text up to the end of the line, starting with one of leads
// when there are any. Runs of blanks read as one space.
func text(leads ...string) *Type {
	start := `\S+`
	if len(leads) > 0 {
		start = "(" + strings.Join(leads, "|") + ")"
	}
	fits := func(w []string) bool {
		return len(w) > 0 && (len(leads) == 0 || slices.Contains(leads, w[0]))
	}
	return &Type{
		YANG: fmt.Sprintf(`string { pattern '%s( +\S+)*'; }`, start),
		take: func(w []string) int {
			if !fits(w) {
				return 0
			}
			return len(w)
		},
		parse: func(w []string) (string, error) {
			s := strings.TrimSpace(strings.Join(w, " "))
			if !fits(strings.Fields(s)) {
				return "", fmt.Errorf("%q is not a %s line", s, strings.Join(leads, " or "))
			}
			return s, nil
		},
		format: func(v string) []string { return []string{v} },
		blanks: true,
	}
}

// Statement is free text up to the end of the line whose first word is one
// of leads.
func Statement(leads ...string) *Type { return text(leads...) }

// Union is a value of the first of types that reads it. Its members are
// held as JSON strings, so none of them may be Numeric.
func Union(types ...*Type) *Type {
	var b strings.Builder
	b.WriteString("union {")
	words := types[0].Words
	for _, t := range types {
		fmt.Fprintf(&b, " type %s", t.statement())
		if t.Words != words {
			words = 0
		}
	}
	b.WriteString(" }")
	reads := func(t *Type, w []string) bool {
		_, err := t.parse(w)
		return err == nil
	}
	order := func(x, y string) (int, bool) {
		for _, t := range types {
			if c, ok := t.ordered(x, y); ok {
				return c, true
			}
		}
		return 0, false
	}
	return &Type{
		YANG: b.String(), Words: words, members: types, order: order,
		take: func(w []string) int {
			for _, t := range types {
				if n := t.width(w); n > 0 && reads(t, w[:n]) {
					return n
				}
			}
			return 0
		},
		parse: func(w []string) (string, error) {
			for _, t := range types {
				if t.width(w) == len(w) && reads(t, w) {
					return t.parse(w)
				}
			}
			return "", fmt.Errorf("%q is not a valid value", strings.Join(w, " "))
		},
		format: func(v string) []string {
			for _, t := range types {
				if got, err := t.Canonical(v); err == nil && got == v {
					return t.format(v)
				}
			}
			return strings.Fields(v)
		},
	}
}

var (
	String = word("", "string;", nil)
	VlanID = Uint(1, 4094)
	ASN    = Uint(1, 0xffffffff)

	IPv4 = address("", "inet:ipv4-address-no-zone;", netip.Addr.Is4)
	IPv6 = address("", "inet:ipv6-address-no-zone;", netip.Addr.Is6)
	IP   = address("", "inet:ip-address-no-zone;", netip.Addr.IsValid)

	// MAC is a MAC address as three groups of four digits: "0000.5e00.5301".
	MAC = Pattern("mac-address", `[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4}`)

	// Prefix is a route destination in prefix notation.
	Prefix = word("", "inet:ip-prefix;", func(s string) (string, error) {
		p, err := netip.ParsePrefix(s)
		if err != nil || p != p.Masked() {
			return "", fmt.Errorf("%q is not a network prefix", s)
		}
		return p.String(), nil
	})

	// IPv6Interface is an interface address with its prefix length.
	IPv6Interface = word("ipv6-interface-address",
		`string { pattern '[0-9a-fA-F:.]+/[0-9]+'; }`,
		func(s string) (string, error) {
			p, err := netip.ParsePrefix(s)
			if err != nil || !p.Addr().Is6() {
				return "", fmt.Errorf("%q is not an IPv6 interface address", s)
			}
			return p.String(), nil
		})

	// IPv4Interface is an interface address printed with a dotted netmask;
	// the value is held in prefix notation.
	IPv4Interface = &Type{
		Name:  "ipv4-interface-address",
		YANG:  `string { pattern '[0-9.]+/[0-9]+'; }`,
		Words: 2,
		parse: func(w []string) (string, error) {
			a, err := netip.ParseAddr(w[0])
			mask := net.ParseIP(w[1]).To4()
			if err != nil || !a.Is4() || mask == nil {
				return "", fmt.Errorf("%q is not an IPv4 address and netmask", strings.Join(w, " "))
			}
			ones, bits := net.IPMask(mask).Size()
			if bits == 0 {
				return "", fmt.Errorf("%q is not a netmask", w[1])
			}
			return netip.PrefixFrom(a, ones).String(), nil
		},
		format: func(v string) []string {
			p, err := netip.ParsePrefix(v)
			if err != nil {
				return []string{v}
			}
			return []string{p.Addr().String(), net.IP(net.CIDRMask(p.Bits(), 32)).String()}
		},
	}

	// Text is free text up to the end of the line, with the blanks between
	// its words as typed.
	Text = text()

	// Key is a password or key: one word as typed, or an encryption digit
	// and the string, as FastIron prints an encrypted one. As a secret it
	// prints as it is when it has a digit other than 0.
	Key = &Type{
		Name: "key-string",
		YANG: `string { pattern '\S+|[0-9] \S+'; }`,
		take: func(w []string) int {
			switch {
			case len(w) >= 2 && len(w[0]) == 1 && w[0][0] >= '0' && w[0][0] <= '9':
				return 2
			case len(w) >= 1:
				return 1
			}
			return 0
		},
		parse: func(w []string) (string, error) {
			// A digit alone reads as the encryption of the word after it.
			if len(w) == 1 && len(w[0]) == 1 && w[0][0] >= '0' && w[0][0] <= '9' {
				return "", fmt.Errorf("%q: a key of one digit reads as the encryption of what follows it", w[0])
			}
			return strings.Join(w, " "), nil
		},
		format: strings.Fields,
		// 0 marks a key typed in clear text.
		encrypted: func(v string) bool { return len(v) > 2 && v[0] >= '1' && v[0] <= '9' && v[1] == ' ' },
	}

	// Delimited is text typed between two equal delimiter characters, which
	// it may not hold, nor a double quote. It keeps the blanks between its
	// words; blanks around a line of it are no part of it, nor is an empty
	// first or last line. As a value it may hold line breaks.
	Delimited = &Type{
		blanks: true,
		lines:  true,
		YANG:   "string;",
		take:   func(w []string) int { return len(w) },
		parse: func(w []string) (string, error) {
			s := strings.Join(w, " ")
			if len(s) < 2 || s[0] != s[len(s)-1] || s[0] == '"' || strings.IndexByte(s[1:len(s)-1], s[0]) >= 0 {
				return "", fmt.Errorf("%q is no text between two delimiters", s)
			}
			if len(w) > 1 {
				return "", fmt.Errorf("%q: the text between two delimiters on one line is one word", s)
			}
			return textValue(strings.Split(s[1:len(s)-1], "\n")), nil
		},
		format: func(v string) []string {
			if d, ok := delimiter(v); ok {
				return []string{d + v + d}
			}
			return []string{v}
		},
	}

	// NextHop is the target of a static route.
	NextHop = word("next-hop", `union { type inet:ip-address-no-zone; type enumeration { enum null0; } }`,
		func(s string) (string, error) {
			if s == "null0" {
				return s, nil
			}
			return IP.parse([]string{s})
		})
)

// Marked is Delimited for a switch that prints the text between two of
// mark, whatever delimiter it was typed between, as IOS prints "^C": typed
// between two delimiters on one line it may hold blanks, and prints on one
// line; its lines print as they are, the last ending with mark.
func Marked(mark string) *Type {
	return &Type{
		blanks: true,
		lines:  true,
		mark:   mark,
		YANG:   "string;",
		take:   func(w []string) int { return len(w) },
		parse: func(w []string) (string, error) {
			s := strings.Join(w, " ")
			if inner, ok := strings.CutPrefix(s, mark); ok && len(s) >= 2*len(mark) && strings.HasSuffix(inner, mark) {
				return textValue(strings.Split(strings.TrimSuffix(inner, mark), "\n")), nil
			}
			if len(s) < 2 || s[0] != s[len(s)-1] || s[0] == '"' || strings.IndexByte(s[1:len(s)-1], s[0]) >= 0 {
				return "", fmt.Errorf("%q is no text between two delimiters", s)
			}
			return textValue(strings.Split(s[1:len(s)-1], "\n")), nil
		},
		format: func(v string) []string {
			if d, ok := delimiter(v); ok {
				return []string{d + v + d}
			}
			return []string{v}
		},
	}
}

var hexDigest = regexp.MustCompile(`^[0-9a-fA-F]+$`)

// Localized is a password the switch turns into a digest and prints as
// that, in hexadecimal: one word of min to max printable characters, a
// digest of more hexadecimal digits than max, the form printed, or mask. A
// client of the model states the password or the mask, never the digest
// (Held); a configuration read from the switch holds the digest.
func Localized(mask string, min, max int) *Type {
	t := &Type{
		YANG: fmt.Sprintf(`union { type string { length "%d..%d"; pattern '[!-~]+'; } `+
			`type string { pattern '[0-9a-fA-F]{%d,}'; } type enumeration { enum %q; } }`, min, max, max+1, mask),
		Words:     1,
		format:    func(v string) []string { return []string{v} },
		clearOnly: true,
	}
	t.encrypted = func(v string) bool { return len(v) > max && hexDigest.MatchString(v) }
	t.parse = func(w []string) (string, error) {
		if v := w[0]; v != mask && !t.encrypted(v) && (len(v) < min || len(v) > max) {
			return "", fmt.Errorf("a password of %d to %d characters, or a digest of more hexadecimal digits", min, max)
		}
		return w[0], nil
	}
	return t
}

// delimiters are the characters Delimited is typed between, in the order
// they are tried.
var delimiters = []rune{'$', '#', '%', '&', '|', '~', '@', '^', '*', '+', '='}

// delimiter is the first of delimiters that v lacks.
func delimiter(v string) (string, bool) {
	for _, d := range delimiters {
		if !strings.ContainsRune(v, d) {
			return string(d), true
		}
	}
	return "", false
}

// opener reports whether w opens a Delimited text of several lines: the
// delimiter alone, any character Delimited takes.
func opener(w string) bool { return len(w) == 1 && w != `"` }

// Canonical is v in the form the type holds it, or why v is not a value of
// the type.
func (t *Type) Canonical(v string) (string, error) {
	w := t.format(v)
	if len(w) == 0 || (!t.blanks && t.width(w) != len(w)) {
		return "", fmt.Errorf("%q is not a valid value", v)
	}
	return t.parse(w)
}

// typable is why v, a value of t that a client states, cannot be typed on a
// command line; nil when it can. The line editor of FastIron acts on control
// characters (Ctrl+U erases what is typed, Ctrl+Z leaves configuration mode)
// and on a question mark (help), so a value holds printable ASCII alone;
// text that may hold line breaks also takes them, and question marks. A
// value that is no free text is words without blanks: one with a blank, or
// none at all, reads otherwise once typed.
func (t *Type) typable(v string) error {
	if t.printed {
		return nil
	}
	if !t.blanks && slices.ContainsFunc(t.format(v), func(w string) bool { return w == "" || strings.ContainsRune(w, ' ') }) {
		return fmt.Errorf("%q: a value of words without blanks", v)
	}
	for _, r := range v {
		switch {
		case r >= ' ' && r <= '~' && r != '?':
		case t.lines && (r == '?' || r == '\n'):
		default:
			return fmt.Errorf("%q: %q cannot be typed on a command line", v, r)
		}
	}
	return nil
}
