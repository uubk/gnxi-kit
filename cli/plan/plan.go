// Package plan turns a change of the configuration tree into the command
// lines that make it on a switch without transactions.
//
// Removals come first, in reverse grammar order, then additions and changes
// in grammar order: the grammar is in the order the switch prints, which
// has what others refer to first. Every line is run against a conf.Config,
// the model of what the switch holds, so later lines are planned from what
// earlier ones leave, side effects included.
package plan

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
)

// TopMode is the mode of the prompt outside every block, as session names
// it (session.ModeConfig); plan reads no prompt, so it does not import
// session.
const TopMode = "config"

const exitLine = "exit"

var (
	// ErrReadOnly reports a desired value for something no command sets.
	ErrReadOnly = errors.New("read-only")
	// ErrMasked reports a desired secret that is the mask the switch
	// prints, where the switch holds no secret to keep.
	ErrMasked = errors.New("secret is a mask")
	// ErrPermanent reports a change to a value the switch does not let go.
	ErrPermanent = errors.New("cannot be changed or removed once set")
	// ErrUnreachable reports a desired state no known commands lead to.
	ErrUnreachable = errors.New("no commands lead to the desired state")
)

// Kind tells what a step does to the CLI mode.
type Kind int

const (
	// Command stays in the mode it is typed in.
	Command Kind = iota
	// Enter opens a block.
	Enter
	// Exit closes the innermost block.
	Exit
)

// Step is one line to type in config mode.
type Step struct {
	Line string
	Kind Kind
	// Depth counts the blocks open after the line.
	Depth int
	// Mode is the mode the prompt shows after the line, empty where the
	// grammar does not name it.
	Mode string
	// Moves reports that the prompt shows another mode after the line than
	// before it. An Enter or Exit that the prompt may not show has it unset.
	Moves bool
	// Reload marks a setting that takes effect after a reload only.
	Reload bool
	// Continuation is the lines typed after Line without a prompt between,
	// the text of several lines it opens; the prompt follows the last.
	Continuation []string
	// Secrets are the secret values the line holds, as typed.
	Secrets []string
	// Notes match the lines of output, besides warnings, that the line may
	// print when it succeeds.
	Notes []*regexp.Regexp
	// Asks reports that the switch asks before it runs the line, and runs
	// it once the question is answered.
	Asks bool
	// Renames reports that the line changes the host name the prompt shows,
	// to Host; Host is empty where the switch picks the name (a removal).
	Renames bool
	Host    string
}

// secretLabel stands for a line that holds a secret.
const secretLabel = "(a line that holds a secret)"

// Label is the line as errors and reports show it: a line that holds a
// secret is not shown.
func (s Step) Label() string {
	if len(s.Secrets) > 0 {
		return secretLabel
	}
	return s.Line
}

// Plan is the lines that turn one configuration into another, in order.
type Plan struct {
	Steps []Step
	// Reload reports that a step takes effect only after "write memory"
	// and a reload.
	Reload bool
}

// frame is a block on the way to a line.
type frame struct {
	node   *conf.Node
	cmd    conf.Command
	mode   string
	reload bool
	tree   conf.Tree
}

type planner struct {
	cfg    *conf.Config
	cursor *conf.Cursor
	open   []frame
	steps  []Step
	err    error
}

// New plans the change from current to desired. The same trees give the
// same plan.
func New(root *conf.Node, current, desired conf.Tree) (Plan, error) {
	cfg := conf.NewConfig(root, current)
	want := conf.HeldSecrets(root, conf.Normalize(root, desired), cfg.Tree())
	if err := check(root, cfg.Tree(), want, nil); err != nil {
		return Plan{}, err
	}
	p := &planner{cfg: cfg, cursor: cfg.Cursor()}
	p.remove(root, cfg.Tree, want, nil, false)
	p.add(root, cfg.Tree, want, nil, false)
	p.sync(nil)
	if p.err != nil {
		return Plan{}, p.err
	}
	if left := Verify(root, want, cfg.Tree()); len(left) > 0 {
		return Plan{}, fmt.Errorf("%w: %s", ErrUnreachable, left)
	}
	out := Plan{Steps: p.steps}
	for _, s := range p.steps {
		out.Reload = out.Reload || s.Reload
	}
	return out, nil
}

// check refuses desired values that no plan can set.
func check(n *conf.Node, have, want conf.Tree, path []conf.PathElem) error {
	for _, c := range n.Children {
		at := append(path[:len(path):len(path)], conf.PathElem{Name: c.Name})
		w, wanted := want[c.Name]
		switch {
		case !wanted:
		case c.ReadOnly:
			if !equal(c, w, have[c.Name]) {
				return fmt.Errorf("%s: %w", conf.FormatPath(at), ErrReadOnly)
			}
		case c.Kind == conf.KContainer:
			sub, _ := have[c.Name].(conf.Tree)
			if err := check(c, sub, w.(conf.Tree), at); err != nil {
				return err
			}
		case c.Kind == conf.KList:
			for _, e := range w.([]conf.Tree) {
				at := append(path[:len(path):len(path)], entryElem(c, e))
				if err := check(c, c.Entry(entries(have, c.Name), e), e, at); err != nil {
					return err
				}
			}
		case c.Secret && w == c.Mask && have[c.Name] != c.Mask:
			return fmt.Errorf("%s: %w", conf.FormatPath(at), ErrMasked)
		}
	}
	return nil
}

// sync closes and opens blocks until the open ones are those of ctx.
func (p *planner) sync(ctx []frame) {
	common := 0
	for common < len(p.open) && common < len(ctx) &&
		p.open[common].node == ctx[common].node && p.open[common].cmd.Line == ctx[common].cmd.Line {
		common++
	}
	for len(p.open) > common {
		top := p.open[len(p.open)-1]
		p.open = p.open[:len(p.open)-1]
		p.step(Step{Line: cmp.Or(top.node.Exit, exitLine), Kind: Exit, Moves: !top.node.SameMode, Reload: top.reload})
	}
	for _, f := range ctx[common:] {
		p.open = append(p.open, f)
		p.step(Step{Line: f.cmd.Line, Kind: Enter, Moves: !f.node.SameMode, Reload: f.reload, Secrets: f.cmd.Secrets})
	}
}

// command emits a line that runs inside the blocks of ctx.
func (p *planner) command(ctx []frame, cmd conf.Command, ok bool, reload bool) {
	if p.err != nil {
		return
	}
	if !ok {
		p.err = fmt.Errorf("%w: a command line lacks a value", ErrUnreachable)
		return
	}
	p.sync(ctx)
	p.step(Step{Line: cmd.Line, Continuation: cmd.Continuation, Reload: reload, Secrets: cmd.Secrets})
}

// step records s and runs it on the model.
func (p *planner) step(s Step) {
	if p.err != nil {
		return
	}
	s.Depth = len(p.open)
	s.Mode = TopMode
	if s.Depth > 0 {
		s.Mode = p.open[s.Depth-1].mode
	}
	effect, err := p.cursor.Line(s.Line)
	s.Notes = effect.Note().Lines
	for _, line := range s.Continuation {
		if err == nil {
			effect, err = p.cursor.Line(line)
			s.Notes = slices.Concat(s.Notes, effect.Note().Lines)
		}
	}
	if effect.Ignored != nil {
		err = effect.Ignored
	}
	switch {
	case err != nil:
		if len(s.Secrets) > 0 {
			// The model's error may quote the line.
			err = errors.New("the model does not take it")
		}
		p.err = fmt.Errorf("%w: line %q: %w", ErrUnreachable, s.Label(), err)
		return
	case p.cursor.InText():
		p.err = fmt.Errorf("%w: line %q leaves a text open", ErrUnreachable, s.Label())
		return
	}
	s.Asks = effect.Removal && effect.Node != nil && effect.Node.RemoveAsks
	if effect.Node != nil && effect.Node.Host {
		s.Renames = true
		s.Host, _ = effect.Value.(string)
	}
	if effect.Left != nil && s.Depth > 0 {
		// The removal left the block: the next line of it enters it again.
		top := p.open[len(p.open)-1]
		p.open = p.open[:len(p.open)-1]
		s.Kind, s.Moves, s.Depth = Exit, !top.node.SameMode, len(p.open)
		s.Mode = TopMode
		if s.Depth > 0 {
			s.Mode = p.open[s.Depth-1].mode
		}
	}
	if p.cursor.Depth() != s.Depth {
		p.err = fmt.Errorf("%w: line %q leaves %d blocks open, not %d", ErrUnreachable, s.Label(), p.cursor.Depth(), s.Depth)
		return
	}
	p.steps = append(p.steps, s)
}
