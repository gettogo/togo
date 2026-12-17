package push

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

const (
	screenID = "r_abcdefghij"
	hookID   = "r_bbbbbbbbbb"
)

func upgradeEvents() (wire.Event, wire.Event, wire.Event) {
	makeOpen := func(id, source, replaces string) wire.Event {
		ev := approvalOpen(id)
		pl := ev.Payload.(wire.ApprovalOpenEvent)
		pl.Approval.Source = source
		pl.Approval.Inspection = &wire.Inspection{Kind: wire.SubjectCommand, Source: source, Text: "npm test"}
		pl.Replaces = replaces
		ev.Payload = pl
		return ev
	}
	closeOld := approvalClosed(screenID)
	closeOld.Payload = wire.ApprovalClosedEvent{RequestID: screenID, Resolution: wire.ResolutionGone, Replaced: true}
	return makeOpen(screenID, wire.SourceScreen, ""), closeOld, makeOpen(hookID, wire.SourceHook, screenID)
}

func TestHookWinsPreviewGrace(t *testing.T) {
	e := newEnv(t, 1)
	e.sender.init()
	preview, closeOld, hook := upgradeEvents()
	// Advance only the hub callback's clock. The sender then consumes
	// the queued events in order, including the expired preview timer.
	synctest.Test(t, func(t *testing.T) {
		e.sender.enqueue(preview)
		e.sender.enqueue(closeOld)
		e.sender.enqueue(hook)
		if len(e.sender.queue) != 2 {
			t.Fatal("expected the preview alone to wait")
		}
		time.Sleep(time.Second)
	})
	if len(e.sender.queue) != 3 {
		t.Fatal("preview was lost")
	}
	for range 3 {
		e.handle(<-e.sender.queue)
	}
	got := e.relay.received()
	if len(got) != 2 || got[0].Kind != relayBackground || got[1].Kind != relayAlert ||
		got[1].CollapseID != hookID || e.sender.Live.Shows(wire.PushNeedsYou, screenID, "") {
		t.Fatal("only the hook should ring and remain open")
	}
}

func TestLateHookKeepsThePhoneAlertAndRefreshesTheWatch(t *testing.T) {
	e := newRemindEnv(t)
	e.pairWith(t, "w_watch", func(p *wire.PairParams) { p.Platform = wire.PlatformWatch })
	preview, closeOld, hook := upgradeEvents()
	e.handle(preview)
	e.pending[screenID], e.pending[hookID] = false, true
	e.handle(closeOld)
	e.handle(hook)
	e.fire()

	alerts, updates, reminders := 0, 0, 0
	for _, p := range e.relay.received() {
		id := e.opener(t, p.Ciphertext)
		msg := e.open(t, p.Ciphertext, id)
		switch {
		case msg.Kind == wire.PushClear && id == "dev_a":
			t.Fatal("cleared the only delivered alert while the request was still open")
		case msg.Reminder:
			if id == "dev_a" && p.CollapseID != screenID {
				t.Fatal("reminder would stack with the old notification")
			}
			if msg.RequestID != hookID || (p.Kind == relayAlert) != (id == "dev_a") {
				t.Fatal("reminder lost the new request or its alert")
			}
			reminders++
		case p.Kind == relayAlert:
			if msg.RequestID != screenID || id != "dev_a" {
				t.Fatal("unexpected second alert")
			}
			alerts++
		case msg.Kind == wire.PushNeedsYou && msg.RequestID == hookID:
			if p.Kind != relayBackground || msg.Body != "npm test" || len(msg.Options) == 0 || id != "w_watch" {
				t.Fatal("silent update must keep the command and only arm the Watch")
			}
			updates++
		}
	}
	if alerts != 1 || updates != 1 || reminders != 2 {
		t.Fatalf("alerts %d, updates %d, reminders %d", alerts, updates, reminders)
	}
}

func TestLateHookDoesNotStartAnotherLiveActivity(t *testing.T) {
	e := newEnv(t, 0)
	e.pairWith(t, "dev_a", func(p *wire.PairParams) { p.LiveActivityStartToken = startToken })
	preview, closeOld, hook := upgradeEvents()
	e.handle(preview)
	e.handle(closeOld)
	e.handle(hook)
	if la, _ := e.livePushes(); len(la) != 1 || la[0].LiveActivity.Event != liveStart {
		t.Fatal("expected just the original start")
	}
	for _, p := range e.relay.received() {
		if p.Kind == relayAlert {
			t.Fatal("a second alert followed the Live Activity start")
		}
	}
}

func TestRealCloseClearsTheRetainedPhoneNotification(t *testing.T) {
	for _, restart := range []bool{false, true} {
		e := newEnv(t, 1)
		preview, closeOld, hook := upgradeEvents()
		if !restart {
			e.handle(preview)
			e.handle(closeOld)
			e.handle(hook)
			got := e.relay.received()
			if len(got) != 1 || got[0].Kind != relayAlert || got[0].CollapseID != screenID {
				t.Fatal("expected the one original alert until the real close")
			}
		}
		final := approvalClosed(hookID)
		final.Payload = wire.ApprovalClosedEvent{RequestID: hookID, Resolution: wire.ResolutionDesk, Retired: []string{screenID}}
		e.handle(final)
		cleared := map[string]bool{}
		for _, p := range e.relay.received() {
			msg := e.open(t, p.Ciphertext, "dev_a")
			if msg.Kind == wire.PushClear {
				cleared[msg.RequestID] = true
			}
		}
		if !cleared[screenID] || !cleared[hookID] {
			t.Fatal("final close left an alert behind")
		}
	}
}
