package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// The older client can pick either real option. Only the form client
// sees the default, can leave the field out or can enter custom words.
func onePickForm(t *testing.T, optional, defaulted, custom bool) (*feed, RequestUpdate, Answer, string) {
	t.Helper()
	f, ask, in := newForm(t)
	before := must[string](t)(f.s.Head(ctx))
	ask.Form.Questions = ask.Form.Questions[:1]
	field := &ask.Form.Questions[0]
	field.Options = append(field.Options, harness.Choice{ID: "remote", Label: "Remote"})
	ask.Choices = append(ask.Choices, workspace.Choice{ID: "remote", Label: "Remote"})
	if optional {
		required := false
		field.Required = &required
	}
	if defaulted {
		field.Default = []string{"remote"}
	}
	if custom {
		field.AllowText = true
		ask.Choices = append(ask.Choices, workspace.Choice{ID: "text", Label: "Reply", AcceptsText: &field.AllowText})
	}
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	in.RequestRev = requestRecord(t, f.s, in.RequestID).Rev
	in.Legacy, in.ChoiceID, in.Answers = true, "local", nil
	return f, ask, in, before
}

func pickAsForm(pick Answer, answers ...workspace.FieldAnswer) Answer {
	fields := append([]workspace.FieldAnswer{}, answers...)
	pick.Legacy, pick.ChoiceID, pick.Answers = false, "", &fields
	return pick
}

// Compare both projected records on the wire. An acknowledged pick
// cannot leave a scalar outcome on a form with no choices array.
func checkPickViews(t *testing.T, s *Store, after string, ask RequestUpdate, pick Answer, state string) {
	t.Helper()
	head := must[string](t)(s.Head(ctx))
	rev := requestRecord(t, s, pick.RequestID).Rev
	for _, forms := range []bool{false, true} {
		items, cursor, _ := readAll(t, s, SnapshotRequest{Forms: forms})
		ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: after, Forms: forms}))
		if cursor != head || ev == nil || ev.Cursor != head {
			t.Fatalf("forms=%t: projections did not reach the same cursor", forms)
		}
		// Snapshots include only pending requests. A follow event also
		// carries the final projection that closes a displayed question.
		key := "request/" + pick.RequestID
		if state == "answered" {
			if items[key] != nil {
				t.Fatal("a closed question stayed in the snapshot")
			}
			items[key] = must[workspace.Item](t)(loadProjectedItem(s.read, ctx, kindRequest, pick.RequestID, 1<<20, forms, true))
		}
		q := items[key].(*workspace.Request)
		c := items["conversation/"+pick.ConversationID].(*workspace.Conversation)
		if q.State != state || q.Rev != rev || q.Question != ask.Question ||
			slices.Contains(c.Actions, "answer") != (state == "open") || state == "open" && q.ResponseMode != "live" {
			t.Fatalf("forms=%t: got %s/%s at %s with actions %v", forms, q.State, q.ResponseMode, q.Rev, c.Actions)
		}
		if forms {
			if !reflect.DeepEqual(q.Form, ask.Form) || len(q.Choices) != 0 {
				t.Fatal("the negotiated request must retain the complete field")
			}
		} else if q.Form != nil || !reflect.DeepEqual(q.Choices, ask.Choices[:2]) {
			t.Fatal("legacy clients must see only the two real choices")
		}
		if state == "answered" {
			want := workspace.Outcome{Decision: "answered"}
			if !forms {
				want.ChoiceID = pick.ChoiceID
			}
			if q.Outcome == nil || *q.Outcome != want {
				t.Fatalf("forms=%t: outcome %+v, want %+v", forms, q.Outcome, want)
			}
		}
		seen := 0
		for _, item := range ev.Put {
			id := identity(item)
			if id.Kind != kindConversation && id.Kind != kindRequest {
				continue
			}
			if !reflect.DeepEqual(item, items[id.Kind+"/"+id.ID]) {
				t.Fatalf("forms=%t: %s differs between follow and snapshot", forms, id.Kind)
			}
			seen++
		}
		var decoded workspace.Items
		data := must[[]byte](t)(json.Marshal(workspace.Items{q}))
		if err := json.Unmarshal(data, &decoded); err != nil || len(decoded) != 1 || !reflect.DeepEqual(decoded[0], q) || seen != 2 {
			t.Fatalf("forms=%t: request unreadable or incomplete follow, %v", forms, err)
		}
	}
}

func TestLegacyFormPickProjectionClaimAndReplay(t *testing.T) {
	for _, tc := range []struct {
		name                string
		optional, defaulted bool
	}{
		{"optional", true, false},
		{"defaulted", false, true},
		{"optional with default", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ask, pick, before := onePickForm(t, tc.optional, tc.defaulted, true)
			s := f.s
			checkPickViews(t, s, before, ask, pick, "open")
			r, w, err := s.Admit(ctx, "phone", "pick", pick, Admission{})
			if err != nil || r.State != "accepted" || w.EffectID == "" || w.ChoiceID != pick.ChoiceID ||
				w.Answers != nil || w.Text != "" {
				t.Fatalf("scalar admission: %s/%s, %v", r.State, r.Reason, err)
			}
			if !claim(t, s, w.EffectID, f, "pick").Claimed {
				t.Fatal("could not claim scalar pick")
			}
			before = must[string](t)(s.Head(ctx))
			if err := s.RecordAnswer(ctx, w.EffectID, AnswerAcknowledged, ""); err != nil {
				t.Fatal(err)
			}
			wantReceipt(t, s, "pick", "applied", "")
			checkPickViews(t, s, before, ask, pick, "answered")
			got := must[Receipt](t)(s.ReadReceipt(ctx, "pick"))
			for _, legacy := range []bool{true, false} {
				retry := pick
				retry.Legacy = legacy
				replay, work, err := s.Admit(ctx, "phone", "pick", retry, Admission{})
				if err != nil || replay != got || work.EffectID != "" || work.Answers != nil {
					t.Fatalf("legacy=%t: identical replay produced new work or lost its receipt: %v", legacy, err)
				}
			}
			// Even the same selection expressed as a whole form is a
			// different command intent.
			form := pickAsForm(pick, workspace.FieldAnswer{QuestionID: "where", OptionIDs: []string{"local"}})
			if _, err := s.Accept(ctx, "phone", "pick", form); !errors.Is(err, ErrCommandReused) {
				t.Fatalf("replayed a different shape: %v", err)
			}
			noFormRedelivery(t, s)
		})
	}
}

func TestLegacyFormPickRefusesTextAndOnlyFormClientsMayOmit(t *testing.T) {
	f, _, pick, _ := onePickForm(t, true, true, true)
	for _, tc := range []struct{ id, choice, text string }{
		{"synthetic", "text", ""},
		{"typed", "text", typedValue},
		{"with-pick", "local", typedValue},
		{"unknown", "elsewhere", ""},
	} {
		in := pick
		in.ChoiceID, in.Text = tc.choice, tc.text
		r, w, err := f.s.Admit(ctx, "phone", tc.id, in, Admission{})
		if err != nil || r.State != "refused" || r.Reason != "invalid_form" && r.Reason != "unknown_choice" ||
			w.EffectID != "" || w.Answers != nil || w.Text != "" {
			t.Fatalf("%s: %s/%s, %v", tc.id, r.State, r.Reason, err)
		}
	}
	newClient := pick
	newClient.Legacy = false
	if r := must[Receipt](t)(f.s.Accept(ctx, "desk", "scalar", newClient)); r.Reason != "invalid_form" {
		t.Fatalf("negotiated client could send a scalar: %+v", r)
	}
	oldClient := pickAsForm(pick, workspace.FieldAnswer{QuestionID: "where", Text: typedValue})
	oldClient.Legacy = true
	if r := must[Receipt](t)(f.s.Accept(ctx, "phone", "fields", oldClient)); r.Reason != "invalid_form" {
		t.Fatalf("legacy client could submit form fields: %+v", r)
	}
	if q := requestRecord(t, f.s, pick.RequestID); q.State != "open" || q.Rev != pick.RequestRev {
		t.Fatal("a refusal affected the request")
	}
	// Explicit omission is not confirmation of the default.
	w := submitForm(t, f, pickAsForm(pick), true)
	if w.Answers == nil || len(*w.Answers) != 0 || w.ChoiceID != "" {
		t.Fatal("a default was filled in without confirmation")
	}
	noFormRedelivery(t, f.s)
}

func TestRequiredDefaultNeedsAConfirmedFormValue(t *testing.T) {
	f, _, pick, _ := onePickForm(t, false, true, true)
	r := must[Receipt](t)(f.s.Accept(ctx, "desk", "omit", pickAsForm(pick)))
	if r.State != "refused" || r.Reason != "invalid_form" {
		t.Fatalf("a required default was filled in: %+v", r)
	}
	submitForm(t, f, pickAsForm(pick, workspace.FieldAnswer{QuestionID: "where", OptionIDs: []string{"remote"}}), true)
}

func TestLegacyPickAndFormShareOneClaim(t *testing.T) {
	f, _, pick, _ := onePickForm(t, true, true, true)
	type submission struct {
		id      string
		receipt Receipt
		work    Work
		err     error
	}
	start := make(chan struct{})
	done := make(chan submission, 2)
	for id, in := range map[string]Answer{"phone": pick, "desk": pickAsForm(pick)} {
		go func() {
			<-start
			r, w, err := f.s.Admit(ctx, id, id, in, Admission{})
			done <- submission{id, r, w, err}
		}()
	}
	close(start)
	winner, loser := <-done, <-done
	if loser.receipt.State == "accepted" {
		winner, loser = loser, winner
	}
	if winner.err != nil || loser.err != nil || winner.receipt.State != "accepted" || winner.work.EffectID == "" ||
		loser.receipt.Reason != "already_claimed" || loser.work.EffectID != "" || loser.work.Answers != nil {
		t.Fatalf("mixed admission: %s/%v and %s/%v", winner.receipt.State, winner.err, loser.receipt.Reason, loser.err)
	}
	if state, owner := requestState(t, f.s, pick.RequestID); state != "claimed" || owner != winner.id {
		t.Fatalf("request %s by %q, expected %s", state, owner, winner.id)
	}
	if !claim(t, f.s, winner.work.EffectID, f, winner.id).Claimed {
		t.Fatal("winning effect not claimable")
	}
	noFormRedelivery(t, f.s)
}

func TestLegacyFormPickSettlesOnlyOnCompleteEvidence(t *testing.T) {
	for _, tc := range []struct{ observed, want string }{
		{"local", "closed_as_sent"},
		{"remote", "closed_otherwise"},
		{"", "closed_unknown"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			f, _, pick, _ := onePickForm(t, true, true, false)
			r, w, err := f.s.Admit(ctx, "phone", "pick", pick, Admission{})
			if err != nil || r.State != "accepted" || !claim(t, f.s, w.EffectID, f, "pick").Claimed {
				t.Fatalf("could not dispatch legacy pick: %+v, %v", r, err)
			}
			closed := RequestUpdate{RunNative: "u1", Native: "q1", State: "answered"}
			if tc.observed != "" {
				closed.Answers = &[]workspace.FieldAnswer{{QuestionID: "where", OptionIDs: []string{tc.observed}}}
			}
			f.read(t, 1, Reading{Requests: []RequestUpdate{closed}})
			wantReceipt(t, f.s, "pick", "settled", tc.want)
			if state, owner := requestState(t, f.s, pick.RequestID); state != "answered" || owner != "" {
				t.Fatal("a transcript closure cannot credit our submission")
			}
		})
	}
}

func TestLegacyFormPickResolutionStaysScalarAfterRestart(t *testing.T) {
	f, ask, pick, _ := onePickForm(t, true, true, true)
	r, w, err := f.s.Admit(ctx, "phone", "first", pick, Admission{})
	if err != nil || r.State != "accepted" || !claim(t, f.s, w.EffectID, f, "first").Claimed {
		t.Fatalf("could not dispatch legacy pick: %+v, %v", r, err)
	}
	s := reopen(t, f.s)
	recovered(t, s)
	f.s = s
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	decision := uncertainFormDecision(t, s, pick)
	if got := must[Receipt](t)(s.Accept(ctx, "phone", "as-form", decision)); got.Reason != "conflict" {
		t.Fatalf("resolved a scalar claim as a form: %+v", got)
	}
	decision.Form, decision.ChoiceID = false, "remote"
	if got := must[Receipt](t)(s.Accept(ctx, "phone", "wrong-pick", decision)); got.Reason != "conflict" {
		t.Fatalf("resolved with another pick: %+v", got)
	}
	decision.ChoiceID, decision.Decision = pick.ChoiceID, "send_again"
	if got := must[Receipt](t)(s.Accept(ctx, "phone", "again", decision)); got.Reason != "unsafe_retry" {
		t.Fatalf("unexpected retry: %+v", got)
	}
	decision.Decision = "arrived"
	if got := must[Receipt](t)(s.Accept(ctx, "phone", "seen", decision)); got.State != "applied" {
		t.Fatalf("scalar resolution failed: %+v", got)
	}
	got := must[Receipt](t)(s.Accept(ctx, "phone", "first", pick))
	if got.State != "uncertain" || got.Resolution != "arrived" || got.ResolutionCommandID != "seen" {
		t.Fatalf("receipt lost observation or gained false proof: %+v", got)
	}
	noFormRedelivery(t, s)
}

func TestLegacyFormResolutionCannotFollowAChangedScalarAsk(t *testing.T) {
	f, ask, pick, _ := onePickForm(t, false, true, false)
	r, w, err := f.s.Admit(ctx, "phone", "first", pick, Admission{})
	if err != nil || r.State != "accepted" || !claim(t, f.s, w.EffectID, f, "first").Claimed {
		t.Fatalf("could not dispatch legacy pick: %+v, %v", r, err)
	}
	// Dropping the default leaves an ordinary scalar question. Every
	// label and ID on the old stream still looks the same.
	ask.Form = nil
	f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
	q := requestRecord(t, f.s, pick.RequestID)
	first := must[Receipt](t)(f.s.ReadReceipt(ctx, "first"))
	if q.State != "open" || q.Rev == pick.RequestRev || q.CommandID != "" || first.State != "uncertain" {
		t.Fatal("the replacement must reopen without taking over the first attempt")
	}
	decision := Resolve{ConversationID: q.ConversationID, Generation: q.Generation, OriginalCommandID: first.ID,
		ReceiptRev: first.Rev, Decision: "arrived", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: pick.ChoiceID}
	if got := must[Receipt](t)(f.s.Accept(ctx, "phone", "stale", decision)); got.Reason != "conflict" {
		t.Fatalf("an observation crossed to the replacement: %+v", got)
	}
	if got := must[Receipt](t)(f.s.ReadReceipt(ctx, "first")); got != first {
		t.Fatalf("the stale observation changed the old receipt: %+v", got)
	}
}
