package store

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func TestQueuedRetryKeepsItsPlaceAfterReopen(t *testing.T) {
	for _, mode := range []string{"retry", "late proof"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			f := newFeed(s, "c1")
			a := send(t, s, "a", "first")
			send(t, s, "b", "second")
			if !claim(t, s, effectOf(t, s, "a"), f, "first").Claimed {
				t.Fatal("first claim failed")
			}
			if err := s.RecordDispatch(ctx, effectOf(t, s, "a"), Ambiguous); err != nil {
				t.Fatal(err)
			}
			draft := must[Receipt](t)(s.Accept(ctx, "phone", "edit", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "next draft"}))
			if draft.State != "applied" {
				t.Fatal(draft)
			}
			prior := must[Receipt](t)(s.ReadReceipt(ctx, "a"))
			again := must[Receipt](t)(s.Accept(ctx, "phone", "retry", Resolve{ConversationID: "c1", Generation: "g1", OriginalCommandID: "a", ReceiptRev: prior.Rev, Decision: "send_again"}))
			if again.State != "accepted" || again.MessageID != a.MessageID || again.OriginalCommandID != "a" {
				t.Fatal(again)
			}
			s = reopen(t, s)
			f.s = s
			recovered(t, s)
			head := func(id string) Work {
				t.Helper()
				work := must[[]Work](t)(s.Select(ctx, 1))
				if len(work) != 1 || work[0].CommandID != id {
					t.Fatalf("want %s, selected %+v", id, work)
				}
				return work[0]
			}
			w := head("retry")
			if w.Text != "first" {
				t.Fatal(w)
			}
			if mode == "late proof" {
				f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "first", Position: 1}}})
				if claim(t, s, w.EffectID, f, "first").Claimed || effectState(t, s, "retry") != "withdrawn" {
					t.Fatal("late proof left the replacement eligible")
				}
			} else {
				// Use a source with distinct correlation IDs so proof can name the retry.
				if !claim(t, s, w.EffectID, f, "second-attempt").Claimed {
					t.Fatal("replacement refused")
				}
				f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "second-attempt", Position: 1}}})
				if effectState(t, s, "retry") != "applied" {
					t.Fatal("replacement not applied")
				}
			}
			items, _, _ := readAll(t, s, SnapshotRequest{})
			if items["draft/c1"].(*workspace.Draft).Text != "next draft" || items["message/"+a.MessageID] == nil {
				t.Fatal("lost draft or message")
			}
			var messages int
			for _, item := range items {
				if _, ok := item.(*workspace.Message); ok {
					messages++
				}
			}
			if messages != 2 {
				t.Fatal("expected one message each for A and B", messages)
			}
			if got := must[Receipt](t)(s.ReadReceipt(ctx, "a")); got.ResolutionCommandID != "retry" {
				t.Fatal(got)
			}
			head("b")
		})
	}
}

func TestWaitingReceiptExplainsChangesOnFollowAndSnapshot(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	first := claimSent(t, s, f, "a", "first")
	previous := send(t, s, "b", "second")
	cursor := must[string](t)(s.Head(ctx))
	check := func(want string) {
		t.Helper()
		all, head, _ := readAll(t, s, SnapshotRequest{})
		got := all["receipt/b"].(*Receipt)
		if got.State != "accepted" || got.HoldReason != want || got.BlockingRequestID != "" || got.Rev == previous.Rev {
			t.Fatalf("want revised hold %q, got %+v after %+v", want, got, previous)
		}
		ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: cursor}))
		if ev == nil || ev.Cursor != head {
			t.Fatal("hold missing from the same commit")
		}
		for _, put := range ev.Put {
			if r, ok := put.(*Receipt); ok && r.ID == "b" && r.Rev == got.Rev && r.HoldReason == want {
				cursor, previous = head, *got
				return
			}
		}
		t.Fatal("follow omitted waiting receipt")
	}
	if err := s.RecordDispatch(ctx, first, Ambiguous); err != nil {
		t.Fatal(err)
	}
	check("delivery_unknown")
	if selected := must[[]Work](t)(s.Select(ctx, 1)); len(selected) != 0 {
		t.Fatal(selected)
	}
	r := must[Receipt](t)(s.ReadReceipt(ctx, "a"))
	must[Receipt](t)(s.Accept(ctx, "desk", "resolve", Resolve{ConversationID: "c1", Generation: "g1", OriginalCommandID: "a", ReceiptRev: r.Rev, Decision: "arrived"}))
	check("")
	for _, offers := range []map[string]Offer{
		{"send": {Reason: "desk draft"}, "queue": {Available: true}},
		{"send": {Reason: "menu"}, "queue": {Reason: "menu"}},
	} {
		f.read(t, 0, Reading{Conversation: &ConversationUpdate{Actions: offers}})
		check("input_unavailable")
		if claim(t, s, effectOf(t, s, "b"), f, "second").Claimed {
			t.Fatal("typed into blocked input")
		}
		f.read(t, 0, Reading{Conversation: &ConversationUpdate{Actions: allOffered}})
		check("")
	}
	if !claim(t, s, effectOf(t, s, "b"), f, "second").Claimed {
		t.Fatal("queue never released")
	}
}

func TestQueueWaitsForProofAcrossRestart(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	send(t, s, "a", "first")
	send(t, s, "b", "second")
	id := effectOf(t, s, "a")
	res := must[ClaimResult](t)(s.Claim(ctx, ClaimRequest{EffectID: id, Mark: f.mark(), Correlation: "first", Proof: "anchor"}))
	if !res.Claimed {
		t.Fatal(res)
	}
	if err := s.RecordDispatch(ctx, id, Sent); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	f.s = s
	recovered(t, s)
	held := must[Receipt](t)(s.ReadReceipt(ctx, "b"))
	if held.HoldReason != "delivery_unknown" {
		t.Fatal(held)
	}
	f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "first", Position: 1}}})
	ready := must[Receipt](t)(s.ReadReceipt(ctx, "b"))
	if ready.HoldReason != "" || ready.Rev == held.Rev || !claim(t, s, effectOf(t, s, "b"), f, "second").Claimed {
		t.Fatal(ready)
	}
}
