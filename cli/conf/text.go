package conf

import (
	"slices"
	"strings"
)

// textValue is a text of several lines in the form a leaf with a Body
// holds it: each line without the blanks around it, and no empty line
// first. An empty last line stays: the ICX6430 prints the delimiter alone
// after the text where it was typed alone.
func textValue(lines []string) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimSpace(l)
	}
	return strings.TrimLeft(strings.Join(out, "\n"), "\n")
}

// textLines are the lines a leaf with a Body prints for v after its line
// with delimiter d: an empty line as d alone, the last ending with d.
func textLines(v, d string) []string {
	lines := strings.Split(v, "\n")
	last := len(lines) - 1
	if lines[last] != "" {
		lines[last] += d
	}
	for i, l := range lines {
		if l == "" {
			lines[i] = d
		}
	}
	return lines
}

// markedLines are the lines a leaf of a Marked type prints for v after its
// line with the mark: each as it is, the last ending with the mark.
func markedLines(v, mark string) []string {
	lines := strings.Split(v, "\n")
	lines[len(lines)-1] += mark
	return lines
}

// opensWith reports whether line is the line of n, a leaf of a Marked
// type, with the mark and the first line of a text that goes on below it.
func (n *Node) opensWith(line string) (first string, ok bool) {
	if !n.Body || n.Type.mark == "" {
		return "", false
	}
	header := strings.Join(n.header(n.Type.mark), " ")
	first, ok = strings.CutPrefix(line, header)
	return first, ok && first != "" && !strings.HasSuffix(first, n.Type.mark)
}

// openText is a text of several lines being typed for a leaf with a Body.
type openText struct {
	hit   hit
	depth int
	// mode is the tree of the block the line that opened it ran in.
	mode  Tree
	lines []string
}

// opens reports whether words open a text of several lines of n and
// returns its delimiter: the line of n with the delimiter alone in place
// of the text.
func (n *Node) opens(words []string) (string, bool) {
	if !n.Body || len(words) == 0 {
		return "", false
	}
	d := words[len(words)-1]
	return d, (opener(d) || d == n.Type.mark) && slices.Equal(words, n.header(d))
}

// opensOnOneLine reports whether words are the line of n with a text
// between two delimiters, which the ICX6430 answers as the line that opens
// a text of several lines, with the request for the text, and the
// delimiter: the text on the line is taken to be dropped.
func (n *Node) opensOnOneLine(words []string) (string, bool) {
	if !n.Body || len(words) == 0 || n.Type.mark != "" {
		return "", false
	}
	w := words[len(words)-1]
	d := w[:1]
	if len(w) < 2 || !opener(d) {
		return "", false
	}
	return d, slices.Equal(append(slices.Clone(words[:len(words)-1]), d), n.header(d))
}

// InText reports whether the cursor takes the lines of a text, which the
// switch reads without a prompt between.
func (k *Cursor) InText() bool { return k.text != nil }

// textLine takes the next line of the open text as typed. The line that
// ends with the delimiter, blanks aside, ends the text and sets the value.
func (k *Cursor) textLine(line string) (Effect, error) {
	t := k.text
	last, closed := strings.CutSuffix(strings.TrimRight(line, " "), t.hit.opens)
	if !closed {
		t.lines = append(t.lines, line)
		return Effect{}, nil
	}
	k.text = nil
	h := t.hit
	value := textValue(append(t.lines, last))
	h.vals = map[string]any{"": value}
	cleared, err := k.apply(h, t.depth, t.mode)
	if err != nil {
		return Effect{}, err
	}
	return Effect{Node: h.node, Value: value, Cleared: cleared}, nil
}
