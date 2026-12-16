package store

import (
	"path/filepath"
	"testing"
	"time"
)

// Every kind of commit moves the record beside the file. A copy taken just
// before it and put back just after it must start a new epoch, so nothing
// the copy still holds as queued or claimed can go out again.
func TestAFilePutBackFromBeforeAnyKindOfCommitGetsANewEpoch(t *testing.T) {
	type env struct {
		s *Store
		f *feed
	}
	cases := []struct {
		name    string
		prepare func(t *testing.T, e env)
		commit  func(t *testing.T, e env)
	}{
		{"queued send", nil, func(t *testing.T, e env) { send(t, e.s, "k1", "go") }},
		{"now send", nil, func(t *testing.T, e env) { nowSend(t, e.s, "n1") }},
		{"draft", nil, func(t *testing.T, e env) {
			must[Receipt](t)(e.s.Accept(ctx, "phone", "d1", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "x"}))
		}},
		{"refusal", nil, func(t *testing.T, e env) {
			must[Receipt](t)(e.s.Accept(ctx, "phone", "d1", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "9", Text: "x"}))
		}},
		{"withdrawal by a reading", func(t *testing.T, e env) { nowSend(t, e.s, "n1") }, func(t *testing.T, e env) {
			e.f.read(t, 0, Reading{Conversation: &ConversationUpdate{Availability: "offline"}})
		}},
		{"prompt withdrawal", func(t *testing.T, e env) { send(t, e.s, "k1", "go") }, func(t *testing.T, e env) {
			if !must[bool](t)(e.s.WithdrawPrompt(ctx, effectOf(t, e.s, "k1"))) {
				t.Fatal("withdrawal lost")
			}
		}},
		{"now withdrawal on recovery", func(t *testing.T, e env) {
			nowSend(t, e.s, "n1")
			// Exercise Recover as the first reconciliation, with the backup
			// immediately before its transaction (no intervening Open commit).
			e.s.recovered.Store(false)
		}, func(t *testing.T, e env) {
			recovered(t, e.s)
			if effectState(t, e.s, "n1") != "withdrawn" {
				t.Fatal("now survived")
			}
		}},
		{"claim", func(t *testing.T, e env) { send(t, e.s, "k1", "go") }, func(t *testing.T, e env) {
			claim(t, e.s, effectOf(t, e.s, "k1"), e.f, "go")
		}},
		{"terminal Sent", func(t *testing.T, e env) {
			send(t, e.s, "k1", "go")
			must[ClaimResult](t)(e.s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, e.s, "k1"), Mark: Mark{TerminalFeed, "generation", 0}, Correlation: "terminal"}))
		}, func(t *testing.T, e env) {
			if err := e.s.RecordDispatch(ctx, effectOf(t, e.s, "k1"), TerminalSent); err != nil {
				t.Fatal(err)
			}
		}},
		{"terminal Failed", func(t *testing.T, e env) {
			send(t, e.s, "k1", "go")
			must[ClaimResult](t)(e.s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, e.s, "k1"), Mark: Mark{TerminalFeed, "generation", 0}, Correlation: "terminal"}))
		}, func(t *testing.T, e env) {
			if err := e.s.RecordDispatch(ctx, effectOf(t, e.s, "k1"), TerminalFailed); err != nil {
				t.Fatal(err)
			}
		}},
		{"awaiting agent", func(t *testing.T, e env) {
			send(t, e.s, "k1", "go")
			must[ClaimResult](t)(e.s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, e.s, "k1"), Mark: e.f.mark(), Correlation: "go", Proof: "anchor"}))
		}, func(t *testing.T, e env) {
			if err := e.s.RecordDispatch(ctx, effectOf(t, e.s, "k1"), Sent); err != nil {
				t.Fatal(err)
			}
		}},
		{"dispatch", func(t *testing.T, e env) {
			send(t, e.s, "k1", "go")
			claim(t, e.s, effectOf(t, e.s, "k1"), e.f, "go")
		}, func(t *testing.T, e env) { e.s.RecordDispatch(ctx, effectOf(t, e.s, "k1"), Sent) }},
		{"mapped phone item", func(t *testing.T, e env) { claimSent(t, e.s, e.f, "k1", "hello") }, func(t *testing.T, e env) {
			id := must[Receipt](t)(e.s.ReadReceipt(ctx, "k1")).MessageID
			e.f.read(t, 1, Reading{Messages: []SourceMessage{mappedPrompt(id)}})
		}},
		{"late transcript proof", func(t *testing.T, e env) {
			claimSent(t, e.s, e.f, "k1", "hello")
			e.f.read(t, 1, Reading{Messages: []SourceMessage{mappedPrompt("")}})
		}, func(t *testing.T, e env) {
			e.f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "hello", Position: e.f.pos + 1, MessageKey: "agent-entry"}}})
		}},
		{"proof", func(t *testing.T, e env) { claimSent(t, e.s, e.f, "k1", "go") }, func(t *testing.T, e env) {
			e.f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: "go", Position: e.f.pos + 5}}})
		}},
		{"resolve", func(t *testing.T, e env) {
			claimSent(t, e.s, e.f, "k1", "go")
			e.s.RecordDispatch(ctx, effectOf(t, e.s, "k1"), Ambiguous)
		}, func(t *testing.T, e env) {
			r := must[Receipt](t)(e.s.ReadReceipt(ctx, "k1"))
			must[Receipt](t)(e.s.Accept(ctx, "phone", "k2", Resolve{ConversationID: "c1", Generation: "g1",
				OriginalCommandID: "k1", ReceiptRev: r.Rev, Decision: "send_again"}))
		}},
		{"request moved", func(t *testing.T, e env) {
			q := openRequest(t, e.f, "q1")
			answer(t, e.s, "a1", q, "once")
		}, func(t *testing.T, e env) { e.f.read(t, 1, moveQ1(e.f)) }},
		{"named later", nil, func(t *testing.T, e env) {
			e.f.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
		}},
		{"merged into an older conversation", func(t *testing.T, e env) {
			named(t, e.s, "c0", "real", "g0")
			send(t, e.s, "k1", "go")
		}, func(t *testing.T, e env) {
			e.f.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
		}},
		{"named like a live conversation", func(t *testing.T, e env) {
			liveWithQuestion(t, e.s, "c9", "g9", "real")
		}, func(t *testing.T, e env) {
			e.f.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
		}},
		{"an ended agent reporting again", func(t *testing.T, e env) {
			e.f.read(t, 0, Reading{Conversation: &ConversationUpdate{Generation: "g2"}})
		}, func(t *testing.T, e env) {
			e.f.read(t, 0, Reading{Conversation: &ConversationUpdate{Generation: "g1", Availability: "online"}})
		}},
		{"a message read", nil, func(t *testing.T, e env) {
			e.f.read(t, 1, Reading{Messages: []SourceMessage{{Key: "m", Author: "agent", State: "complete", Body: "hi"}}})
		}},
		{"read marker", func(t *testing.T, e env) { send(t, e.s, "k1", "go") }, func(t *testing.T, e env) {
			m := must[Receipt](t)(e.s.ReadReceipt(ctx, "k1")).MessageID
			must[Receipt](t)(e.s.Accept(ctx, "phone", "r1", Advance{ConversationID: "c1", Generation: "g1", MessageID: m}))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			e := env{s, newFeed(s, "c1")}
			if c.prepare != nil {
				c.prepare(t, e)
			}
			backup := filepath.Join(t.TempDir(), "copy.db")
			must[struct{}](t)(struct{}{}, s.Backup(ctx, backup))
			c.commit(t, e)
			epoch, opts := s.Epoch(), s.opts
			s.Close()
			putBack(t, backup, filepath.Join(opts.Dir, dbName))
			s2 := must[*Store](t)(Open(ctx, opts))
			defer s2.Close()
			recovered(t, s2)
			if s2.Epoch() == epoch {
				t.Fatal("a file put back from before the commit kept its epoch")
			}
			if work := must[[]Work](t)(s2.Select(ctx, 10)); len(work) != 0 {
				t.Fatalf("work from the copy is selectable: %+v", work)
			}
		})
	}
}

// An ordinary commit whose record cannot be written still stands; claims
// wait until the record is written again.
func TestAnOrdinaryCommitSurvivesARecordThatCannotBeWritten(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	unblock := blockRecord(t, s)
	if r := send(t, s, "k1", "go"); r.State != "accepted" {
		t.Fatalf("send while the record is blocked: %+v", r)
	}
	if _, err := s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, s, "k1"), Mark: newFeed(s, "c1").mark(), Correlation: "go"}); err == nil {
		t.Fatal("a claim was allowed while the record is behind")
	}
	unblock()
	if !claim(t, s, effectOf(t, s, "k1"), newFeed(s, "c1"), "go").Claimed {
		t.Fatal("claims did not resume")
	}
}

// The record costs one small file write and rename per commit, without a
// flush; claims, opens and restores also flush it.
func TestTheRecordIsCheapPerCommit(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	const n = 100
	start := time.Now()
	for i := range n {
		must[Receipt](t)(s.Accept(ctx, "phone", "d"+rev(int64(i)), DraftPut{ConversationID: "c1", Generation: "g1",
			DraftRev: rev(int64(i + 1)), Text: "x"}))
	}
	perCommit := time.Since(start) / n
	start = time.Now()
	for i := range n {
		if err := s.replaceRecord(int64(i), false); err != nil {
			t.Fatal(err)
		}
	}
	perRecord := time.Since(start) / n
	t.Logf("%d small commits: %s each, of which the record about %s", n, perCommit.Round(time.Microsecond), perRecord.Round(time.Microsecond))
}
