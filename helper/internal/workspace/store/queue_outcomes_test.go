package store

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// Random outcomes for a queue: each head is proven, or ends in doubt and is
// then settled by hand or sent again, with reopens between. The words must
// leave in the order they were queued, whatever happens on the way.
func TestQueueOrderUnderRandomOutcomes(t *testing.T) {
	for seed := range uint64(25) {
		rnd := rand.New(rand.NewPCG(seed, 7))
		s, _ := openTest(t)
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		const n = 6
		next, tries := 0, 0
		queued := 0
		for queued < 3 {
			send(t, s, fmt.Sprint("k", queued), fmt.Sprint("text", queued))
			queued++
		}
		for step := 0; next < n; step++ {
			if step > 200 {
				t.Fatalf("seed %d stuck at %d", seed, next)
			}
			if queued < n && rnd.IntN(2) == 0 {
				send(t, s, fmt.Sprint("k", queued), fmt.Sprint("text", queued))
				queued++
			}
			if rnd.IntN(4) == 0 {
				s = reopen(t, s)
				f.s = s
				recovered(t, s)
			}
			work := must[[]Work](t)(s.Select(ctx, 4))
			if len(work) == 0 {
				if next == queued {
					continue
				}
				t.Fatalf("seed %d: nothing to send, %d still queued", seed, queued-next)
			}
			w := work[0]
			if w.Text != fmt.Sprint("text", next) {
				t.Fatalf("seed %d: sent %q, want text%d", seed, w.Text, next)
			}
			tries++
			corr := fmt.Sprint("c", tries)
			if !claim(t, s, w.EffectID, f, corr).Claimed {
				t.Fatalf("seed %d: claim of %s refused", seed, w.CommandID)
			}
			switch rnd.IntN(3) {
			case 0:
				if err := s.RecordDispatch(ctx, w.EffectID, Sent); err != nil {
					t.Fatal(err)
				}
				f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: corr, Position: f.pos + 1}}})
				next++
			default:
				if err := s.RecordDispatch(ctx, w.EffectID, Ambiguous); err != nil {
					t.Fatal(err)
				}
				if got := must[[]Work](t)(s.Select(ctx, 4)); len(got) != 0 {
					t.Fatalf("seed %d: %s goes past a message in doubt", seed, got[0].CommandID)
				}
				d := "send_again"
				if rnd.IntN(2) == 0 {
					d = "arrived"
					next++
				}
				r := must[Receipt](t)(s.ReadReceipt(ctx, w.CommandID))
				if got := must[Receipt](t)(s.Accept(ctx, "phone", fmt.Sprint("r", tries), Resolve{ConversationID: "c1", Generation: "g1",
					OriginalCommandID: w.CommandID, ReceiptRev: r.Rev, Decision: d})); got.State == "refused" {
					t.Fatalf("seed %d: %s refused: %+v", seed, d, got)
				}
			}
		}
	}
}

// Each attempt gets its own correlation here so late evidence can
// identify any one of them. Ambiguous evidence still proves nothing.
func TestLateProofStopsTheWaitingRetryAcrossAChain(t *testing.T) {
	for _, proof := range []string{"a", "retry1", "retry2"} {
		t.Run(proof, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			f := newFeed(s, "c1")
			first := send(t, s, "a", "frozen")
			send(t, s, "b", "later")
			front := func(id string) Work {
				t.Helper()
				work := must[[]Work](t)(s.Select(ctx, 2))
				if len(work) != 1 || work[0].CommandID != id {
					t.Fatalf("want %s alone, got %+v", id, work)
				}
				return work[0]
			}
			id := "a"
			for _, next := range []string{"retry1", "retry2", "retry3"} {
				w := front(id)
				if w.Text != "frozen" || !claim(t, s, w.EffectID, f, id).Claimed {
					t.Fatal(w)
				}
				if err := s.RecordDispatch(ctx, w.EffectID, Ambiguous); err != nil {
					t.Fatal(err)
				}
				s = reopen(t, s)
				f.s = s
				recovered(t, s)
				prev := must[Receipt](t)(s.ReadReceipt(ctx, id))
				again := must[Receipt](t)(s.Accept(ctx, "phone", next, Resolve{ConversationID: "c1", Generation: "g1",
					OriginalCommandID: id, ReceiptRev: prev.Rev, Decision: "send_again"}))
				if again.State != "accepted" || again.OriginalCommandID != id || again.MessageID != first.MessageID {
					t.Fatal(again)
				}
				id = next
			}
			s = reopen(t, s)
			f.s = s
			recovered(t, s)
			waiting := front(id)
			f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: proof, Position: f.pos + 1}}})
			if claim(t, s, waiting.EffectID, f, id).Claimed || effectState(t, s, id) != "withdrawn" ||
				messageState(t, s, first.MessageID) != "complete" || effectState(t, s, proof) != "applied" {
				t.Fatal("late proof did not complete the message and retire its waiting attempt")
			}
			for _, prior := range []string{"retry2", "retry1", "a"} {
				r := must[Receipt](t)(s.ReadReceipt(ctx, id))
				if r.OriginalCommandID != prior || r.MessageID != first.MessageID {
					t.Fatal("broken chain", r)
				}
				id = prior
			}
			front("b")
		})
	}
}
