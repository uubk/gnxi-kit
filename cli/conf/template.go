package conf

import (
	"errors"
	"slices"
	"strings"
)

// tok is one element of a command template: a literal word, a placeholder,
// an optional group, or a gap.
type tok struct {
	lit   string
	ph    bool
	name  string
	rest  bool
	group bool
	opt   []tok
	// gap is a second blank the switch prints between two words, written
	// as two blanks in the template. It reads as one blank and is typed as
	// one.
	gap bool
	// form is, for a group of words alone, the type of the first secret
	// after it: the group is written where that secret is in the form the
	// switch prints ("encrypted" before a digest), and read either way.
	form *Type
	// formOf names that secret.
	formOf string
}

// gapWord stands for a gap while a template is split into words.
const gapWord = "\x00"

func compileTemplate(s string) ([]tok, error) {
	s = strings.ReplaceAll(s, "  ", " "+gapWord+" ")
	words := strings.Fields(strings.NewReplacer("[", " [ ", "]", " ] ").Replace(s))
	pos := 0
	var parse func(inGroup bool) ([]tok, error)
	parse = func(inGroup bool) ([]tok, error) {
		var out []tok
		for pos < len(words) {
			w := words[pos]
			pos++
			switch {
			case w == "[":
				inner, err := parse(true)
				if err != nil {
					return nil, err
				}
				out = append(out, tok{group: true, opt: inner})
			case w == gapWord:
				out = append(out, tok{gap: true})
			case w == "]":
				if !inGroup {
					return nil, errors.New("template: ] without [")
				}
				return out, nil
			case strings.HasPrefix(w, "{") && strings.HasSuffix(w, "}"):
				name := w[1 : len(w)-1]
				rest := strings.HasSuffix(name, "*")
				out = append(out, tok{ph: true, name: strings.TrimSuffix(name, "*"), rest: rest})
			default:
				out = append(out, tok{lit: w})
			}
		}
		if inGroup {
			return nil, errors.New("template: [ without ]")
		}
		return out, nil
	}
	return parse(false)
}

// bound is the words a placeholder took from a line.
type bound struct {
	name  string
	rest  bool
	words []string
}

// width tells how many of words, from the first, hold the value of the
// named placeholder; false when they hold none.
type width func(name string, words []string) (int, bool)

// match binds the whole of words to toks. take says how many words the
// placeholder of a leaf takes, so that a value of the wrong type tries the
// next way to read the line.
func match(toks []tok, words []string, take width) ([]bound, bool) {
	if len(toks) == 0 {
		return nil, len(words) == 0
	}
	t, rest := toks[0], toks[1:]
	switch {
	case t.gap:
		return match(rest, words, take)
	case t.group:
		with := append(append([]tok{}, t.opt...), rest...)
		if b, ok := match(with, words, take); ok {
			return b, true
		}
		return match(rest, words, take)
	case t.ph && t.rest:
		if len(words) == 0 || len(rest) != 0 {
			return nil, false
		}
		return []bound{{t.name, true, words}}, true
	case t.ph:
		n, ok := take(t.name, words)
		if !ok {
			return nil, false
		}
		b, ok := match(rest, words[n:], take)
		if !ok {
			return nil, false
		}
		return append([]bound{{t.name, false, words[:n]}}, b...), true
	default:
		if len(words) == 0 || words[0] != t.lit {
			return nil, false
		}
		return match(rest, words[1:], take)
	}
}

// fill writes toks out with the words get has for each placeholder. An
// optional group is left out when get lacks one of its placeholders. A gap
// is an empty word, which joined with blanks prints as a second blank.
func fill(toks []tok, get func(name string) ([]string, bool)) ([]string, bool) {
	var out []string
	for _, t := range toks {
		switch {
		case t.gap:
			out = append(out, "")
		case t.group && t.form != nil:
			if w, ok := get(t.formOf); ok && t.form.isEncrypted(strings.Join(w, " ")) {
				out = append(out, literals(t.opt)...)
			}
		case t.group:
			if w, ok := fill(t.opt, get); ok {
				out = append(out, w...)
			}
		case t.ph:
			w, ok := get(t.name)
			if !ok {
				return nil, false
			}
			out = append(out, w...)
		default:
			out = append(out, t.lit)
		}
	}
	return out, true
}

// literals are the words of toks.
func literals(toks []tok) []string {
	var out []string
	for _, t := range toks {
		if t.lit != "" {
			out = append(out, t.lit)
		}
	}
	return out
}

// literal reports whether the group t holds words alone.
func literal(t tok) bool {
	return t.group && len(t.opt) > 0 && !slices.ContainsFunc(t.opt, func(o tok) bool { return o.ph || o.group || o.gap })
}

// placeholders adds the names of the placeholders of toks to names.
func placeholders(toks []tok, names []string) []string {
	for _, t := range toks {
		switch {
		case t.group:
			names = placeholders(t.opt, names)
		case t.ph:
			names = append(names, t.name)
		}
	}
	return names
}
