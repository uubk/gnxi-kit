package conf

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Ranges is how the switch prints a leaf-list on one line as runs of
// neighbours: the ports of a VLAN, the VLANs of a trunk.
type Ranges interface {
	// Parse reads the words of the line into single values.
	Parse(words []string) ([]string, error)
	// Format writes values in order, a run of neighbours as one range.
	Format(values []string) []string
	// Sort is values in order, each once.
	Sort(values []string) []string
}

// numberSep stands between the numbers of a numbered value.
const numberSep = "/"

// numbered is a value of numbers joined by "/": a port "1/1/4". Two are
// neighbours when the last numbers follow each other and the others are
// equal.
type numbered []int

// parseNumbered reads s as parts numbers of at most limit each.
func parseNumbered(s string, parts, limit int) (numbered, error) {
	words := strings.Split(s, numberSep)
	if len(words) != parts {
		return nil, fmt.Errorf("%q is not %d numbers joined by %q", s, parts, numberSep)
	}
	n := make(numbered, parts)
	for i, w := range words {
		// Atoi also takes a sign.
		v, err := strconv.Atoi(w)
		if err != nil || w[0] < '0' || w[0] > '9' || v > limit {
			return nil, fmt.Errorf("%q: %q is not a number up to %d", s, w, limit)
		}
		n[i] = v
	}
	return n, nil
}

func (n numbered) String() string {
	words := make([]string, len(n))
	for i, v := range n {
		words[i] = strconv.Itoa(v)
	}
	return strings.Join(words, numberSep)
}

// last is the last number of n.
func (n numbered) last() int { return n[len(n)-1] }

// follows reports whether n is the neighbour after m.
func (n numbered) follows(m numbered) bool {
	return slices.Equal(n[:len(n)-1], m[:len(m)-1]) && n.last() == m.last()+1
}

// Numbered is one word of parts numbers of at most limit each, joined by
// "/", held without leading zeros and ordered by its numbers; a YANG typedef
// called name with the type statement yang.
func Numbered(name, yang string, parts, limit int) *Type {
	t := word(name, yang, func(s string) (string, error) {
		n, err := parseNumbered(s, parts, limit)
		if err != nil {
			return "", err
		}
		return n.String(), nil
	})
	return t.OrderedBy(func(x, y string) (int, bool) {
		p, errP := parseNumbered(x, parts, limit)
		q, errQ := parseNumbered(y, parts, limit)
		return slices.Compare(p, q), errP == nil && errQ == nil
	})
}

// KeywordRanges prints numbered values as single values and ranges, each
// behind a keyword: "ethe 1/1/1 ethe 1/1/3 to 1/1/47".
type KeywordRanges struct {
	// Parts and Limit are those of the values (Numbered).
	Parts, Limit int
	// Keywords are the keywords read, Print the one written.
	Keywords []string
	Print    string
	// To stands between the first and the last value of a range.
	To string
}

func (r KeywordRanges) Parse(words []string) ([]string, error) {
	var out []string
	for i := 0; i < len(words); {
		if !slices.Contains(r.Keywords, words[i]) || i+1 >= len(words) {
			return nil, fmt.Errorf("range list: unexpected %q", words[i])
		}
		first, err := parseNumbered(words[i+1], r.Parts, r.Limit)
		if err != nil {
			return nil, err
		}
		last := first
		i += 2
		if i+1 < len(words) && words[i] == r.To {
			if last, err = parseNumbered(words[i+1], r.Parts, r.Limit); err != nil {
				return nil, err
			}
			if !slices.Equal(last[:len(last)-1], first[:len(first)-1]) || last.last() < first.last() {
				return nil, fmt.Errorf("range list: bad range %s %s %s", first, r.To, last)
			}
			i += 2
		}
		for n := first.last(); n <= last.last(); n++ {
			one := slices.Clone(first)
			one[len(one)-1] = n
			out = append(out, one.String())
		}
	}
	return out, nil
}

// sorted is the values that read, in order, each once.
func (r KeywordRanges) sorted(values []string) []numbered {
	out := make([]numbered, 0, len(values))
	for _, v := range values {
		if n, err := parseNumbered(v, r.Parts, r.Limit); err == nil {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b numbered) int { return slices.Compare(a, b) })
	return slices.CompactFunc(out, func(a, b numbered) bool { return slices.Equal(a, b) })
}

func (r KeywordRanges) Sort(values []string) []string {
	sorted := r.sorted(values)
	out := make([]string, len(sorted))
	for i, n := range sorted {
		out[i] = n.String()
	}
	return out
}

func (r KeywordRanges) Format(values []string) []string {
	sorted := r.sorted(values)
	var out []string
	for i := 0; i < len(sorted); {
		j := i
		for j+1 < len(sorted) && sorted[j+1].follows(sorted[j]) {
			j++
		}
		out = append(out, r.Print, sorted[i].String())
		if j > i {
			out = append(out, r.To, sorted[j].String())
		}
		i = j + 1
	}
	return out
}

// Itemized is Ranges whose line can go on on another (Wrapped).
type Itemized interface {
	Ranges
	// Items is values in order, those of each single value or range apart.
	Items(values []string) [][]string
}

// CommaRanges prints numbers from Min to Max as one word of single values
// and ranges: "20,30,50-52". Neighbours print as a range from Run of them
// on, from two where it is not set.
type CommaRanges struct{ Min, Max, Run int }

const (
	commaSep  = ","
	commaDash = "-"
)

func (r CommaRanges) number(s string) (int, error) {
	v, err := strconv.Atoi(s)
	if err != nil || s[0] < '0' || s[0] > '9' || v < r.Min || v > r.Max {
		return 0, fmt.Errorf("%q is not a number from %d to %d", s, r.Min, r.Max)
	}
	return v, nil
}

func (r CommaRanges) Parse(words []string) ([]string, error) {
	if len(words) != 1 {
		return nil, fmt.Errorf("range list: %d words, want one", len(words))
	}
	var out []string
	for _, item := range strings.Split(words[0], commaSep) {
		lo, hi, ranged := strings.Cut(item, commaDash)
		first, err := r.number(lo)
		if err != nil {
			return nil, err
		}
		last := first
		if ranged {
			if last, err = r.number(hi); err != nil {
				return nil, err
			}
			if last < first {
				return nil, fmt.Errorf("range list: bad range %s", item)
			}
		}
		for n := first; n <= last; n++ {
			out = append(out, strconv.Itoa(n))
		}
	}
	return out, nil
}

// sorted is the values that read, in order, each once.
func (r CommaRanges) sorted(values []string) []int {
	out := make([]int, 0, len(values))
	for _, v := range values {
		if n, err := r.number(v); err == nil {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (r CommaRanges) Sort(values []string) []string {
	sorted := r.sorted(values)
	out := make([]string, len(sorted))
	for i, n := range sorted {
		out[i] = strconv.Itoa(n)
	}
	return out
}

func (r CommaRanges) Items(values []string) [][]string {
	sorted := r.sorted(values)
	var out [][]string
	for i := 0; i < len(sorted); {
		j := i
		for j+1 < len(sorted) && sorted[j+1] == sorted[j]+1 {
			j++
		}
		if j-i+1 < max(r.Run, 2) {
			j = i
		}
		item := make([]string, 0, j-i+1)
		for _, n := range sorted[i : j+1] {
			item = append(item, strconv.Itoa(n))
		}
		out = append(out, item)
		i = j + 1
	}
	return out
}

func (r CommaRanges) Format(values []string) []string {
	items := r.Items(values)
	if len(items) == 0 {
		return nil
	}
	words := make([]string, len(items))
	for i, item := range items {
		words[i] = item[0]
		if len(item) > 1 {
			words[i] += commaDash + item[len(item)-1]
		}
	}
	return []string{strings.Join(words, commaSep)}
}
