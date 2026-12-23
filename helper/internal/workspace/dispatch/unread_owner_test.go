package dispatch

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// No prompt from the phone asks about the first turn while the person
// works at the desk. The mapper can forget the ID before the phone returns.
func TestReadTurnSurvivesManyDeskPrompts(t *testing.T) {
	ctx := t.Context()
	r := openCodeRig(t, new(cut))
	release := r.holdRecords(t, "session.execution.started")
	if _, _, err := r.lane.Submit(ctx, "u", "one", "now", "first"); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(t, "one", "applied")
	release[0]()
	r.waitTurnEnd(t, "first")
	desk := make([]sessiongen.Turn, 64)
	desk[len(desk)-1].Prompt = "last at the desk"
	if err := r.log.Append(desk...); err != nil {
		t.Fatal(err)
	}
	r.waitSeen(t, "last at the desk")
	r.waitTurnEnd(t, "last at the desk")
	if _, _, err := r.lane.Submit(ctx, "u", "two", "now", "second"); err != nil {
		t.Fatal("the first turn was read before the desk prompts:", err)
	}
	r.waitStatus(t, "two", "applied")
}

// A reader that began before handback can finish its last inspection
// after the new lane has proved a later prompt in the same conversation.
func TestRetiredReaderCannotReplaceTheNewHold(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	end, err := r.Engine.SourceEnd(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	old := r.lane.target
	r.lane.Handback()
	r.lane, err = Attach(ctx, true, r.Engine, r.db, r.bind, "chat")
	if err != nil {
		t.Fatal(err)
	}
	defer r.lane.Handback()
	r.holdRecords(t, `"first"`)
	queueTwo(t, r)
	r.wantHeld(t)
	proof := source.PromptIntake{ID: "previous", Native: end.Conversation, Position: end.Read.Position, Identity: end.Identity}
	if old.Proved(proof) {
		t.Error("the retired reader could still record a receipt")
	}
	r.wantHeld(t)
}
