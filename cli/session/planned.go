package session

import "github.com/uubk/gnxi-kit/v2/cli/plan"

// Planned are the steps of p as the session types them, with the checks the
// plan knows of.
func Planned(p plan.Plan) []Line {
	out := make([]Line, len(p.Steps))
	for i, st := range p.Steps {
		out[i] = Line{
			Text: st.Line, Mode: Mode(st.Mode), Notes: st.Notes, Continuation: st.Continuation,
			Secrets: st.Secrets, Asks: st.Asks, Renames: st.Renames, Host: st.Host,
		}
		switch {
		case st.Kind == plan.Command:
			out[i].Move = MoveStay
		case st.Moves:
			out[i].Move = MoveChange
		}
	}
	return out
}
