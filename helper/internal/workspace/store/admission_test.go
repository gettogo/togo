package store

import (
	"errors"
	"testing"
)

func TestAdmitOnce(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	in := Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: "hello"}}
	gone := Admission{ConversationID: "c1", Generation: "g1", Refuse: "No terminal is ready."}
	for _, first := range []bool{true, false} {
		id := "allowed"
		a, b := Admission{}, gone
		if !first {
			id = "denied"
			a, b = b, a
		}
		r, w, err := s.Admit(ctx, "phone", id, in, a)
		if err != nil || first && (r.State != "accepted" || w.EffectID == "" || w.Text != "hello") || !first && (r.State != "refused" || r.Reason != gone.Refuse || w.EffectID != "") {
			t.Fatalf("first: %+v %+v %v", r, w, err)
		}
		retry, work, err := s.Admit(ctx, "phone", id, in, b)
		if err != nil || retry != r || work.EffectID != "" {
			t.Fatalf("retry: %+v %+v %v", retry, work, err)
		}
		if _, _, err := s.Admit(ctx, "other", id, in, b); !errors.Is(err, ErrCommandReused) {
			t.Fatal(err)
		}
	}
}

func TestAdmitChecksTheDraftBeforeClearingIt(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	must[Receipt](t)(s.Accept(ctx, "phone", "draft", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "an image", AttachmentIDs: []string{"picture"}}))
	in := Send{ConversationID: "c1", Generation: "g1", Mode: "now", DraftRev: "2"}
	gate := Admission{CheckPrompt: func(_, text string, ids []string) string {
		if text == "an image" && len(ids) == 1 {
			return "No images."
		}
		return ""
	}}
	r, _, err := s.Admit(ctx, "phone", "one", in, gate)
	if err != nil || r.Reason != "No images." {
		t.Fatalf("gate: %+v %v", r, err)
	}
	_, w, err := s.Admit(ctx, "phone", "two", in, Admission{})
	if err != nil || w.Text != "an image" || len(w.AttachmentIDs) != 1 {
		t.Fatalf("draft lost: %+v %v", w, err)
	}
}

func TestAdmitStopChecksTheAgentRunAndNeverRestartsIt(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	id, rev := startRun(t, newFeed(s, "c1"))
	in := Stop{ConversationID: "c1", Generation: "g1", RunID: id, RunRev: rev}
	r, _, err := s.Admit(ctx, "phone", "one", in, Admission{RunNative: "other"})
	if err != nil || r.State != "applied" || r.Reason != reasonRunEnded {
		t.Fatalf("different run: %+v %v", r, err)
	}
	r, w, err := s.Admit(ctx, "phone", "two", in, Admission{RunNative: "u1"})
	if err != nil || r.State != "accepted" || w.Kind != "stop" {
		t.Fatalf("same run: %+v %v", r, err)
	}
	s = reopen(t, s)
	recovered(t, s)
	if got, _ := receipt(t, s, "two"); got != "withdrawn" {
		t.Fatalf("stop after restart: %s", got)
	}
}

func TestReplayKeepsRunRevision(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	id, first := startRun(t, f)
	same, again := startRun(t, f)
	if id != same || first != again {
		t.Fatalf("replay changed %s/%s to %s/%s", id, first, same, again)
	}
}
