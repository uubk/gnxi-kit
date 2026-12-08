package schema

import (
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
)

// Base is the built-in type a value is of.
type Base int

const (
	String Base = iota
	Uint32
	Enum
	IPv4Address
	IPv6Address
	IPAddress
	IPv4Prefix
	IPv6Prefix
	IPPrefix
	MACAddress
	// Counter64 is an unsigned number of 64 bits.
	Counter64
	Boolean
	// Uint64 is an unsigned number of 64 bits that is no counter.
	Uint64
	// Decimal is a number with two fraction digits.
	Decimal
	Int32
)

// decimalDigits is how many fraction digits a Decimal has.
const decimalDigits = 2

// decimalLimit is beyond what a Decimal holds in 64 bits.
var decimalLimit = float64(math.MaxInt64) / math.Pow10(decimalDigits)

var decimalText = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][-+]?[0-9]+)?$`)

// Range is the closed interval from Min to Max.
type Range struct{ Min, Max int64 }

// Type is the type of the values of a Leaf or LeafList.
type Type struct {
	Base Base
	// Pattern constrains the whole string. Use the common subset of Go and YANG regular expressions.
	Pattern string
	// Path is a module-local leafref, absolute or parent-relative without
	// predicates. Bind inherits the destination's scalar type.
	Path string
	// Ranges a Uint32 lies in; none means any value.
	Ranges []Range
	// Enum lists the values of an Enum.
	Enum []string
}

// Canonical checks v against the type and returns its canonical form.
func (t Type) Canonical(v string) (string, error) {
	switch t.Base {
	case String:
		if t.Pattern != "" {
			ok, err := regexp.MatchString("^(?:"+t.Pattern+")$", v)
			if err != nil || !ok {
				return "", fmt.Errorf("value does not match pattern %q", t.Pattern)
			}
		}
		return v, nil
	case Int32:
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil || !t.inRange(n) {
			return "", fmt.Errorf("%q is not an int32 in range", v)
		}
		return strconv.FormatInt(n, 10), nil
	case Uint32:
		return t.canonicalUint(v)
	case Enum:
		if !slices.Contains(t.Enum, v) {
			return "", fmt.Errorf("%q is not one of %v", v, t.Enum)
		}
		return v, nil
	case IPv4Address, IPv6Address, IPAddress:
		a, err := netip.ParseAddr(v)
		if err != nil {
			return "", fmt.Errorf("%q is not an IP address", v)
		}
		if !familyFits(t.Base, a, IPv4Address, IPv6Address) {
			return "", fmt.Errorf("%q is not an address of the family wanted", v)
		}
		return v, nil
	case IPv4Prefix, IPv6Prefix, IPPrefix:
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return "", fmt.Errorf("%q is not an IP prefix", v)
		}
		if !familyFits(t.Base, p.Addr(), IPv4Prefix, IPv6Prefix) {
			return "", fmt.Errorf("%q is not a prefix of the family wanted", v)
		}
		return v, nil
	case MACAddress:
		if !isMAC(v) {
			return "", fmt.Errorf("%q is not a MAC address", v)
		}
		return v, nil
	case Decimal:
		return canonicalDecimal(v)
	case Counter64, Uint64:
		if !isDigits(v) {
			return "", fmt.Errorf("%q is not a number", v)
		}
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return "", fmt.Errorf("%q is not a number up to %d", v, uint64(math.MaxUint64))
		}
		return strconv.FormatUint(n, 10), nil
	case Boolean:
		if v != "true" && v != "false" {
			return "", fmt.Errorf("%q is not true or false", v)
		}
		return v, nil
	}
	return "", fmt.Errorf("unknown type %d", t.Base)
}

func (t Type) canonicalUint(v string) (string, error) {
	if !isDigits(v) {
		return "", fmt.Errorf("%q is not a number", v)
	}
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil {
		return "", fmt.Errorf("%q is not a number up to %d", v, math.MaxUint32)
	}
	if !t.inRange(int64(n)) {
		return "", fmt.Errorf("%s is out of range", v)
	}
	return strconv.FormatUint(n, 10), nil
}

func (t Type) inRange(n int64) bool {
	return len(t.Ranges) == 0 || slices.ContainsFunc(t.Ranges, func(r Range) bool { return r.Min <= n && n <= r.Max })
}

// canonicalDecimal rounds v to the fraction digits of a Decimal and writes
// it in the shortest form.
func canonicalDecimal(v string) (string, error) {
	if !decimalText.MatchString(v) {
		return "", fmt.Errorf("%q is not a decimal number", v)
	}
	x, err := strconv.ParseFloat(v, 64)
	if err != nil || math.Abs(x) >= decimalLimit {
		return "", fmt.Errorf("%q is out of the range of a decimal number", v)
	}
	scale := math.Pow10(decimalDigits)
	x = math.Round(x*scale) / scale
	if x == 0 {
		// Also what rounds to a negative zero.
		return "0", nil
	}
	return strconv.FormatFloat(x, 'f', -1, 64), nil
}

func isDigits(v string) bool {
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	return v != ""
}

// familyFits reports whether a has the family base asks for; v4 and v6 are
// the bases that ask for one family.
func familyFits(base Base, a netip.Addr, v4, v6 Base) bool {
	switch base {
	case v4:
		return a.Is4()
	case v6:
		return a.Is6()
	}
	return true
}

// isMAC reports whether v is six pairs of hex digits separated by colons.
func isMAC(v string) bool {
	if len(v) != 17 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if i%3 == 2 {
			if c != ':' {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
