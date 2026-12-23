package engine

import (
	"fmt"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// feedTrust is how long a turn end the feed reported outweighs the hub's
// lingering "working" (the pane settles 6-10 s after a turn ends).
const feedTrust = 20 * time.Second

// turnSettle is how long after a turn ends its done push and its
// missing-reply check wait: the pane can say idle seconds before the
// feed's records of the reply arrive (omp writes its session file late).
var turnSettle = 6 * time.Second

// afterTurnLocked runs the done push and the missing-reply check once
// the turn's records had time to arrive, unless a new turn began.
func (s *sess) afterTurnLocked() {
	if s.e.cfg.Done == nil && !s.awaitReply {
		return
	}
	// A prompt sent after this turn ended (one queued behind it) starts a
	// turn of its own, and that turn's end judges it.
	ends := s.turnEnds
	time.AfterFunc(s.e.scaled(turnSettle), func() {
		// The screen is read before the lock: it may say why no reply came.
		screen := s.screenNow()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.working || s.said.adrift || s.ctx == nil || s.ctx.Err() != nil {
			return
		}
		s.doneLocked()
		if s.awaitEnds < ends {
			s.replyMissingLocked(screen)
		}
	})
}

// doneLocked reports a finished turn with the last reply's text, unless
// the session's hooks are delivering (they send their own Stop "done").
// An adapter's hook feed alone is not enough: Codex 0.167 runs hooks only
// once the user trusts them, and hooks may not be installed at all.
func (s *sess) doneLocked() {
	if agentGone(s.hubStatus()) {
		return
	}
	s.finishedLocked()
}

// finishedLocked sends the done push; doneLocked decides whether the turn
// finished, or keepEndedLocked for a turn whose end came after the exit.
func (s *sess) finishedLocked() {
	if s.e.cfg.Done == nil || s.needsOpenLocked() {
		// A turn that "ended" while a question or approval waits is
		// waiting on the user, not done.
		return
	}
	for name, f := range s.ad.Feeds {
		if f.Hook != nil && s.last[name] != nil {
			return
		}
	}
	if !s.sayDoneLocked() {
		return
	}
	recent, _, _ := s.e.log.Since(s.id, 0, 50)
	body := ""
	for i := len(recent) - 1; i >= 0; i-- {
		it := recent[i]
		if it.Kind == harness.KindUser {
			break // only this turn's reply
		}
		if it.Kind == harness.KindAssistant && it.Assistant != nil && it.Parent == "" {
			body = clipRunes(strings.TrimSpace(it.Assistant.Text), wire.MaxBody)
			break
		}
	}
	id, title := s.id, s.ad.Name+" finished"
	go s.e.cfg.Done(id, title, body)
}

// replyMissingLocked runs when a turn ends: if the phone's prompt got
// nothing back (no reply, tool, notice or question), say so in the chat.
// Seen on OpenCode with its model server down and on Vibe: the turn ran,
// ended, and the chat showed the prompt and nothing else.
//
// When the pane shows an error the agent printed ("litellm.APIConnectionError:
// …", "Please answer with one of: …"), the notice carries it and its reason.
func (s *sess) replyMissingLocked(screen string) {
	if !s.awaitReply || !harness.Has(s.ad.Capabilities, harness.CapChat) || agentGone(s.hubStatus()) {
		return
	}
	s.awaitReply = false
	now := s.e.cfg.Now()
	notice := &harness.NoticeBody{Level: "error", Code: harness.NoticeError,
		Text: s.ad.Name + " ended the turn without a reply. The terminal may show why."}
	if line, ok := screenError(screen, s.awaitText); ok {
		notice = harness.ErrorNotice(harness.ClassifyError(line), line)
	}
	s.publishLocked([]harness.Item{{ID: fmt.Sprintf("noreply-%d", now.UnixMilli()), TurnID: s.turn, Kind: harness.KindNotice, At: now,
		Notice: notice}}, nil)
}

func (s *sess) setWorkingLocked(w bool) {
	was := s.working
	s.working = w
	if d := s.mission.setWorking(w); d != nil {
		s.missionDeltaLocked(d)
	}
	if was && !w && !s.restoring {
		s.turnEnds++
		s.closeIdleLocked()
		if !agentGone(s.hubStatus()) {
			// An agent that exited did not finish: no done push.
			s.afterTurnLocked()
		}
		s.e.turnEnded(s)
		s.drainLocked()
		go s.seedFromScreen(seedSettle)
	}
}
