package wire

import "slices"

// Withheld reports whether a does not show all that a yes to it allows:
// a plan or a file change of which it has the question or the path. A file
// or command the agent's hook named whole is shown.
func (a Approval) Withheld() bool {
	i := a.Inspection
	return a.Unshown && (i == nil || !i.CompleteSource() || i.Kind != SubjectCommand && i.Kind != SubjectFile)
}

// ForPhone is a as a phone gets it. A withheld request keeps the choices
// that deny it, under their own numbers, and takes no words; one without
// such a choice is answered in the terminal.
func (a Approval) ForPhone() Approval {
	if !a.Withheld() {
		return a
	}
	a.Options = slices.DeleteFunc(slices.Clone(a.Options), func(o Option) bool { return o.Role != RoleDeny })
	a.AllowText = false
	if len(a.Options) == 0 {
		no := false
		a.Answerable = &no
	}
	return a
}
