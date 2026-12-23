package wire

import (
	"bytes"
	"encoding/json"
	"errors"
)

// CapCallPlace is what a client names, in hello for version 1 and in
// workspace.open for the workspace, when it shows where a command runs and
// the variables it sets. Only such a client is sent them.
const CapCallPlace = "callplace.v1"

// CallVar is an environment variable a tool call sets for its command. A
// secret's value is the redaction marker.
type CallVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// UnmarshalJSON takes what the schema does: a name and a value, both
// strings, and nothing else. An empty value is one; a missing one is not.
func (v *CallVar) UnmarshalJSON(b []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}
	name, value := bytes.TrimSpace(fields["name"]), bytes.TrimSpace(fields["value"])
	if len(fields) != 2 || len(name) == 0 || name[0] != '"' || len(value) == 0 || value[0] != '"' {
		return errors.New("a variable is not a name and a value")
	}
	if err := json.Unmarshal(name, &v.Name); err != nil {
		return err
	}
	return json.Unmarshal(value, &v.Value)
}

// CallEnv is an ordered list of variables as its JSON, "" for none: a
// request is compared whole, with ==, before an answer to it goes.
type CallEnv string

// NewCallEnv is the list of vars, in their order.
func NewCallEnv(vars []CallVar) CallEnv {
	if len(vars) == 0 {
		return ""
	}
	b, _ := json.Marshal(vars)
	return CallEnv(b)
}

// Vars is the list.
func (e CallEnv) Vars() []CallVar {
	var vars []CallVar
	if e != "" {
		_ = json.Unmarshal([]byte(e), &vars)
	}
	return vars
}

func (e CallEnv) MarshalJSON() ([]byte, error) {
	if e == "" {
		return []byte("[]"), nil
	}
	return []byte(e), nil
}

// UnmarshalJSON takes what the schema does: a list of variables.
func (e *CallEnv) UnmarshalJSON(b []byte) error {
	if b = bytes.TrimSpace(b); len(b) == 0 || b[0] != '[' {
		return errors.New("variables are not a list")
	}
	var vars []CallVar
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	for _, r := range raw {
		var v CallVar
		// By hand: a null in a list never reaches CallVar's own method.
		if err := v.UnmarshalJSON(r); err != nil {
			return err
		}
		vars = append(vars, v)
	}
	*e = NewCallEnv(vars)
	return nil
}

// Place is where a command runs and with what: the folder and variables
// its call sets, redacted and held to their limits. It is part of what a
// person agrees to, beside the command.
type Place struct {
	Cwd string  `json:"cwd,omitempty"`
	Env CallEnv `json:"env,omitempty"`
	// PlaceCut says that it cannot be agreed to: some of it is missing or
	// hidden, or it is not known (inspection.PlaceOf).
	PlaceCut bool `json:"placeCut,omitempty"`
	// PlaceRedacted says some of the folder, a name or a value was masked.
	PlaceRedacted bool `json:"placeRedacted,omitempty"`
}

// Unseen reports a place that a client which is not sent it must hear of:
// the command does not run where a person would think, or where it runs
// cannot be agreed to, wherever that is.
func (p Place) Unseen(elsewhere bool) bool { return elsewhere || p.PlaceCut }

// ShellCall is a shell call the agent's record holds and has no result
// for, as the agent will run it. It stays inside the helper.
type ShellCall struct {
	Command, Cwd string
	Env          []CallVar
	// Folder is the session's own, where a call that names none runs.
	Folder string
	// Odd says the call sets a folder or variables in a shape not known.
	Odd bool
	// Approval is CallAsked while the record says the call waits for an
	// approval, CallSettled once it says how that ended, "" when the
	// record says neither.
	Approval string
}

const (
	CallAsked   = "asked"
	CallSettled = "settled"
)

// ForClient is a as a client is sent it: one that did not name
// CapCallPlace gets no place, and a request whose place it would have to
// show (Unseen) comes to it as cut, which it lets a person only deny.
func (a Approval) ForClient(placed bool) Approval {
	if placed || a.Inspection == nil || a.Inspection.Place == (Place{}) && !a.Inspection.Elsewhere {
		return a
	}
	i := *a.Inspection
	unseen := i.Place.Unseen(i.Elsewhere)
	i.Place = Place{}
	if unseen {
		i.OmittedBytes, i.OmittedUnknown = max(1, i.OmittedBytes), true
	}
	a.Inspection = &i
	return a
}
