package store

import (
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func TestWithdrawnPromptKeepsItsReasonOnFollowSnapshotAndHistory(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	text := strings.Repeat("First line Δ\n", 200) + "Last line. "
	r := send(t, s, "k1", text)
	before, cursor, _ := readAll(t, s, SnapshotRequest{})
	k := "message/" + r.MessageID
	if m := before[k].(*workspace.Message); m.State != "queued" || m.Reason != "" {
		t.Fatalf("queued prompt: %+v", m)
	}
	id := effectOf(t, s, "k1")
	if !claim(t, s, id, newFeed(s, "c1"), "prompt").Claimed {
		t.Fatal("prompt not claimed")
	}
	if err := s.RecordDispatch(ctx, id, EditorFailed); err != nil {
		t.Fatal(err)
	}
	check := func(item workspace.Item) {
		t.Helper()
		m, ok := item.(*workspace.Message)
		if !ok || m.ID != r.MessageID || m.CommandID != r.ID || m.State != "withdrawn" ||
			m.Reason != EditorFailure || m.Body == nil || *m.Body != text {
			t.Fatalf("withdrawn prompt: %+v", item)
		}
	}
	ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: cursor}))
	if ev == nil {
		t.Fatal("missing withdrawal")
	}
	fl := follower{records: before}
	fl.apply(ev.Put)
	check(fl.records[k])

	s = reopen(t, s)
	recovered(t, s)
	after, _, _ := readAll(t, s, SnapshotRequest{})
	check(after[k])
	if after["receipt/k1"] != nil {
		t.Fatal("snapshot included the finished receipt")
	}
	req := HistoryRequest{ConversationID: "c1", Direction: "before"}
	check(must[workspace.Page](t)(s.History(ctx, req)).Items[0])
	req.Inline = 64
	m := must[workspace.Page](t)(s.History(ctx, req)).Items[0].(*workspace.Message)
	if m.BodyRef != r.MessageID || m.Reason != EditorFailure {
		t.Fatalf("withdrawn prompt with a body reference: %+v", m)
	}
	body := must[workspace.Page](t)(s.Body(ctx, BodyRequest{MessageID: m.ID, MessageRev: m.Rev}))
	if body.Items[0].(*workspace.Chunk).Text != text {
		t.Fatal("the prompt text changed")
	}
}

func TestWithdrawnRetryDoesNotLabelTheOriginalPrompt(t *testing.T) {
	s, _, original := uncertainSend(t)
	if !must[bool](t)(s.WithdrawPrompt(ctx, effectOf(t, s, "k7"))) {
		t.Fatal("retry was not withdrawn")
	}
	items, _, _ := readAll(t, s, SnapshotRequest{})
	m := items["message/"+original.MessageID].(*workspace.Message)
	if m.State != "uncertain" || m.CommandID != original.ID || m.Reason != "" {
		t.Fatalf("withdrew the retry, original now %+v", m)
	}
}

func TestUnclaimedNowEndsAtRestart(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	n := nowSend(t, s, "now")
	send(t, s, "later", "wait")
	s = reopen(t, s)
	recovered(t, s)
	if status, reason := receipt(t, s, "now"); status != "withdrawn" || reason != reasonNotSent || messageState(t, s, n.MessageID) != "withdrawn" {
		t.Fatalf("now after recovery: %s %s", status, reason)
	}
	selected := must[[]Work](t)(s.Select(ctx, 10))
	if len(selected) != 1 || selected[0].CommandID != "later" {
		t.Fatalf("work: %+v", selected)
	}
	if claim(t, s, effectOf(t, s, "now"), newFeed(s, "c1"), "x").Claimed {
		t.Fatal("stale now selection claimed")
	}
}

func TestWithdrawAndClaimAreExclusive(t *testing.T) {
	for _, order := range []string{"withdraw", "claim", "race"} {
		t.Run(order, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			r := send(t, s, "k1", "go")
			id := effectOf(t, s, "k1")
			req := ClaimRequest{EffectID: id, Correlation: "go", Mark: newFeed(s, "c1").mark()}
			start, done := make(chan struct{}), make(chan struct{})
			var result ClaimResult
			var err error
			go func() { defer close(done); <-start; result, err = s.Claim(ctx, req) }()
			if order != "withdraw" {
				close(start)
			}
			if order == "claim" {
				<-done
			}
			stopped, stopErr := s.WithdrawPrompt(ctx, id)
			if order == "withdraw" {
				close(start)
			}
			<-done
			if err != nil || stopErr != nil || stopped == result.Claimed {
				t.Fatalf("withdraw=%v %v, claim=%+v %v", stopped, stopErr, result, err)
			}
			if stopped {
				if status, reason := receipt(t, s, "k1"); status != "withdrawn" || reason != reasonNotSent || messageState(t, s, r.MessageID) != "withdrawn" {
					t.Fatalf("receipt %s %s", status, reason)
				}
			} else if effectState(t, s, "k1") != "claimed" {
				t.Fatal("claim lost")
			}
			if must[bool](t)(s.WithdrawPrompt(ctx, id)) {
				t.Fatal("second stop won")
			}
		})
	}
}

func TestWithdrawCannotCancelAnswers(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	q := openRequest(t, newFeed(s, "c1"), "q1")
	answer(t, s, "a1", q, "once")
	if must[bool](t)(s.WithdrawPrompt(ctx, effectOf(t, s, "a1"))) || effectState(t, s, "a1") != "queued" {
		t.Fatal("cancelled an answer")
	}
}
