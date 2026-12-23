package store

import (
	"context"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Work is one effect the dispatcher may try. Its input was frozen when the
// command was accepted.
type Work struct {
	EffectID, CommandID, ConversationID, Generation string
	// Kind is prompt, answer, stop or start. Mode is now or queue for a prompt.
	Kind, Mode string
	// RunID and RequestID name the target of an answer or a stop.
	RunID, RequestID string
	RunNative        string
	// RequestNative is the agent's own ID for the request an answer is for.
	RequestNative, ChoiceID string
	// Answers is handed only to the call that won admission, never to replay.
	Answers       *[]workspace.FieldAnswer
	Text, ReplyTo string
	AttachmentIDs []string
	// Replaces names the preceding attempt at this message.
	Replaces string
}

func decodePayload(s string) (payload, error) {
	var p payload
	err := json.Unmarshal([]byte(s), &p)
	return p, err
}

func (e effectRow) work() (Work, error) {
	p, err := decodePayload(e.Payload)
	return Work{EffectID: e.ID, CommandID: e.Command, ConversationID: e.Conversation, Generation: e.Generation,
		Kind: e.Kind, Mode: e.Mode, RunID: e.Run, RequestID: e.Request, RequestNative: p.RequestNative,
		ChoiceID: p.ChoiceID, Text: p.Text, ReplyTo: p.ReplyTo, AttachmentIDs: p.AttachmentIDs, Replaces: e.Replaces}, err
}

// laneBusy is true when other work in flight keeps effect e waiting. A
// prompt or a start waits for anything in flight in its conversation,
// because evidence for it must not be confused with evidence for another
// input. A stop never waits: it is most needed while a prompt is unproven.
// An answer is proven by the request it closes, so it waits only for
// another answer in the same run, which would share its input line.
const laneBusy = `EXISTS (SELECT 1 FROM effect b WHERE b.conversation = e.conversation AND b.state = 'claimed'
	AND b.id <> e.id AND e.kind <> 'stop' AND (e.kind <> 'answer' OR (b.kind = 'answer' AND b.run = e.run)))`

// Select returns up to limit effects that may be claimed now, at most one
// per conversation. Within a conversation a stop goes first, then answers,
// then prompts, a "now" prompt ahead of queued ones since it may not wait,
// each only if laneBusy allows it. Heads are chosen per conversation before
// the limit applies, so a long held queue in one conversation never delays
// another.
func (s *Store) Select(ctx context.Context, limit int) ([]Work, error) {
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return nil, unavailable("select", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT e.conversation FROM effect e JOIN conversation v ON v.id = e.conversation
		WHERE e.state = 'queued' AND (v.availability = 'online' OR e.kind = 'start')
		GROUP BY e.conversation ORDER BY MIN(e.seq)`)
	if err != nil {
		return nil, unavailable("select", err)
	}
	var lanes []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		lanes = append(lanes, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Work
	for _, lane := range lanes {
		if len(out) >= limit {
			break
		}
		e, err := scanEffect(tx.QueryRowContext(ctx, `SELECT `+effectCols+` FROM effect e JOIN command c ON c.id = e.command
			WHERE e.conversation = ? AND e.state = 'queued' AND e.hold = '' AND NOT `+laneBusy+`
			ORDER BY CASE e.kind WHEN 'stop' THEN 0 WHEN 'answer' THEN 1 ELSE 2 END,
				CASE e.mode WHEN 'now' THEN 0 ELSE 1 END, e.seq LIMIT 1`, lane))
		if err != nil {
			if notFound(err) == ErrNotFound {
				continue
			}
			return nil, err
		}
		w, err := e.work()
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

// Mark is where a source ended when work was claimed: the file or stream
// identity and the position of its actual end, not how far the store has
// read. Evidence counts only if it comes after the mark.
type Mark struct {
	Feed, Identity string
	Position       int64
}

// ClaimRequest asks to dispatch one effect. Correlation is the key under
// which the adapter will report evidence of this effect.
type ClaimRequest struct {
	EffectID    string
	Mark        Mark
	Correlation string
	// Proof is an opaque, path-free anchor for a resumable source reader.
	Proof string
	// A directly verified interrupt does not rely on a source capability.
	LiveStop bool
}

// ClaimResult says whether the effect is now claimed. When it is not,
// Reason says why; Withdrawn means it will never be dispatched.
type ClaimResult struct {
	Claimed   bool
	Withdrawn bool
	Reason    string
	Work      Work
}

// Claim re-checks everything in one transaction and records the claim with
// its evidence mark. Except for Stop, the caller holds the target's lock from before Claim
// until dispatch ends, types or calls only after Claim returns Claimed, and
// takes one last look at the live target first.
func (s *Store) Claim(ctx context.Context, req ClaimRequest) (ClaimResult, error) {
	if !s.recovered.Load() {
		return ClaimResult{}, ErrNotRecovered
	}
	if err := s.recordWorks(ctx); err != nil {
		return ClaimResult{}, err
	}
	if req.EffectID == "" || req.Correlation == "" || req.Mark.Feed == "" || req.Mark.Identity == "" {
		return ClaimResult{}, invalid("a claim needs an effect, a correlation and a source mark")
	}
	var res ClaimResult
	err := s.write(ctx, func(tx *wtx) error {
		tx.flush = true
		e, err := tx.effect(req.EffectID)
		if err != nil {
			return err
		}
		step("claim.loaded")
		if e.State != stateQueued {
			res.Reason = "not_queued"
			return nil
		}
		reason, final, err := tx.claimBlock(e, req.LiveStop)
		if err != nil {
			return err
		}
		if reason != "" {
			res.Reason = reason
			if final || e.Mode == "now" {
				res.Withdrawn = true
				return tx.withdrawEffect(e.ID, reason)
			}
			return tx.refreshHolds(e.Conversation)
		}
		if req.Proof != "" {
			if e.Kind != kindPrompt {
				return invalid("only prompts support a saved proof reader")
			}
			if _, err := tx.exec(`UPDATE effect SET payload=json_set(payload,'$.proof',?) WHERE id=?`, req.Proof, e.ID); err != nil {
				return err
			}
		}
		if _, err := tx.exec(`UPDATE effect SET state = 'claimed', incarnation = ?, claimed_at = ?, mark_feed = ?,
			mark_identity = ?, mark_position = ?, correlation = ?, rev = rev + 1 WHERE id = ?`, s.incarnation, tx.now(),
			req.Mark.Feed, req.Mark.Identity, req.Mark.Position, req.Correlation, e.ID); err != nil {
			return err
		}
		step("claim.written")
		// Work now in flight would hold a waiting "now" send, which may not wait.
		if err := tx.refreshHolds(e.Conversation); err != nil {
			return err
		}
		res.Claimed = true
		res.Work, err = e.work()
		return err
	})
	if err != nil {
		// The claim may have committed without its record; it stays
		// claimed, no dispatch is allowed, and a restart finds it uncertain.
		return ClaimResult{}, err
	}
	return res, nil
}

// claimBlock reports why an effect may not be claimed now. final means the
// reason cannot pass, so the effect is withdrawn rather than kept.
func (tx *wtx) claimBlock(e effectRow, liveStop bool) (reason string, final bool, err error) {
	var generation, availability, active string
	if err := tx.row(`SELECT generation, availability, active_run FROM conversation WHERE id = ?`, e.Conversation).
		Scan(&generation, &availability, &active); err != nil {
		return "", false, err
	}
	if generation != e.Generation {
		return reasonGeneration, true, nil
	}
	var busy bool
	if err := tx.row(`SELECT `+laneBusy+` FROM effect e WHERE e.id = ?`, e.ID).Scan(&busy); err != nil {
		return "", false, err
	}
	if busy {
		return reasonBusy, false, nil
	}
	// Only an agent that is online takes input; a start brings it online.
	switch {
	case e.Kind == kindStart:
	case availability == "ended":
		return reasonRunEnded, true, nil
	case availability != "online":
		return "offline", false, nil
	}
	// Work waits while its action is not offered: the adapter may lose a
	// capability after the command was accepted, and get it back.
	action := map[string]string{kindPrompt: promptAction(e.Mode), kindAnswer: "answer", kindStop: "stop"}[e.Kind]
	if action != "" && !(liveStop && e.Kind == kindStop) {
		if why, err := tx.notOffered(e.Conversation, action); err != nil || why != "" {
			return why, false, err
		}
	}
	switch e.Kind {
	case kindPrompt:
		hold, _, err := tx.promptHold(e.Conversation, e.Mode)
		return hold, false, err
	case kindAnswer:
		r, err := tx.request(e.Request)
		if err == ErrNotFound {
			return reasonRequestClosed, true, nil
		}
		if err != nil {
			return "", false, err
		}
		if r.State != "claimed" || r.Command != e.Command || r.Run != e.Run || r.Generation != e.Generation {
			return reasonRequestClosed, true, nil
		}
		if gone, err := tx.requestGone(r); err != nil || gone != "" {
			return gone, true, err
		}
	case kindStop:
		if active != e.Run {
			return reasonRunEnded, true, nil
		}
		// One stop per run is enough; a second press adds nothing.
		var sent bool
		if err := tx.row(`SELECT EXISTS(SELECT 1 FROM effect WHERE run = ? AND kind = 'stop' AND id <> ?
			AND state IN ('claimed', 'uncertain', 'applied'))`, e.Run, e.ID).Scan(&sent); err != nil {
			return "", false, err
		}
		if sent {
			return reasonAlreadyClaimed, true, nil
		}
	}
	return "", false, nil
}

// EditorFailure is visible on the receipt even after a reconnect.
const EditorFailure = "Not sent. The draft could not be confirmed before Enter. Check the input before trying again."

// What a receipt says of a prompt held back because the agent was working
// once its text was in, or because of the turn before it.
const (
	WorkingTextLeft = "Not sent. The agent started working before Enter was pressed. The text is on the agent's input line in the terminal. Clear it or send it there before you send anything else."
	TurnUnread      = "Not sent. Togo could not read in time whether the agent had finished the prompt before it. Nothing was typed."
	Unconfirmed     = "Togo could not confirm that the agent got an earlier prompt. Check the conversation before you send that one again. New prompts can be sent."
	RecordMissing   = "The chat record was unavailable. Nothing was sent."
	QueueLost       = "The queued prompt could not be restored. Nothing was sent."
	RecordReplaced  = "Not sent. The agent's chat record was replaced before Togo had read the prompt before this one. Nothing was typed."
)

// Outcome is what the dispatcher knows after trying to type or call.
type Outcome int

const (
	// NotSent means the dispatcher can prove nothing reached the target.
	NotSent Outcome = iota
	// Sent means the write completed; proof is still to come from a source.
	Sent
	// Ambiguous means a write may have happened: a timeout, a partial write
	// or an error after the target had the input.
	Ambiguous
	// TerminalSent and TerminalFailed report only the v1 writer result for
	// an operation with no agent receipt, such as a slash command.
	TerminalSent
	TerminalFailed
	// EditorFailed means a claimed prompt stopped before Enter.
	// Do not paste it a second time, even for a queued send.
	EditorFailed
	// WorkingLeft is EditorFailed for an agent that was working by then,
	// with the text still on its input line.
	WorkingLeft
)

const TerminalFeed = "terminal-input"

// RecordDispatch records the outcome of a claim made by this process. A
// claim left by an earlier process is never put back. If this commit
// fails, the effect stays claimed, its lane stays busy, and the next start
// finds it uncertain.
func (s *Store) RecordDispatch(ctx context.Context, effectID string, outcome Outcome) error {
	return s.write(ctx, func(tx *wtx) error {
		e, err := tx.effect(effectID)
		if err != nil {
			return err
		}
		if e.State != stateClaimed || e.Incarnation != s.incarnation {
			return nil
		}
		if outcome == TerminalSent || outcome == TerminalFailed {
			if e.Kind != kindPrompt || e.MarkFeed != TerminalFeed {
				return invalid("terminal result without a terminal claim")
			}
			if outcome == TerminalSent {
				if _, err := tx.exec(`UPDATE effect SET state='settled',hold='',blocking='',rev=rev+1 WHERE id=?`, e.ID); err != nil {
					return err
				}
				if err := tx.setCommand(e.Command, stateSettled, "sent_only"); err != nil {
					return err
				}
				return tx.setMessageState(e.Message, "complete", e.Command)
			}
		}
		switch outcome {
		case Sent:
			p, err := decodePayload(e.Payload)
			if err != nil {
				return err
			}
			if p.Proof != "" {
				if _, err := tx.exec(`UPDATE effect SET payload=json_set(payload,'$.released',json('true')) WHERE id=?`, e.ID); err != nil {
					return err
				}
				if err := tx.setCommand(e.Command, stateAccepted, AwaitingAgent); err != nil {
					return err
				}
				return tx.refreshHolds(e.Conversation)
			}
		case Ambiguous:
			return tx.markUncertain(e.ID, reasonDeliveryUnknown)
		case NotSent, TerminalFailed, EditorFailed, WorkingLeft:
			if _, err := tx.exec(`UPDATE effect SET state = 'queued', incarnation = 0, claimed_at = 0, mark_feed = '', payload=json_remove(payload,'$.proof'),
				mark_identity = '', mark_position = 0, correlation = '', rev = rev + 1 WHERE id = ?`, e.ID); err != nil {
				return err
			}
			if e.Kind == kindStop {
				return tx.withdrawEffect(e.ID, reasonRunEnded)
			}
			switch outcome {
			case EditorFailed:
				return tx.withdrawEffect(e.ID, EditorFailure)
			case WorkingLeft:
				return tx.withdrawEffect(e.ID, WorkingTextLeft)
			}
			if e.Mode == "now" || outcome == TerminalFailed {
				// A "now" send that could not go is not kept for later.
				return tx.withdrawEffect(e.ID, reasonNotSent)
			}
			return tx.refreshHolds(e.Conversation)
		}
		return nil
	})
}

// Recover runs once after Open, after the caller has fenced or drained any
// writer that outlived the last process and read every source to its end.
// Unconfirmed claims left by an earlier process become uncertain: it may or may
// not have been typed, and only evidence or the person can say which.
// Only work explicitly queued for later survives to be checked again.
func (s *Store) Recover(ctx context.Context) (int, error) {
	n := 0
	err := s.write(ctx, func(tx *wtx) error {
		// A confirmed editor release resumes only the evidence reader.
		// Never put it back in the queue, including after another restart.
		if _, err := tx.exec(`UPDATE effect SET incarnation=? WHERE state='claimed'
 AND incarnation < ? AND kind='prompt' AND json_extract(payload,'$.proof') <> ''
 AND command IN (SELECT id FROM command WHERE reason=?)`, s.incarnation, s.incarnation, AwaitingAgent); err != nil {
			return err
		}
		ids, err := tx.effectIDs(`state = 'claimed' AND incarnation < ?`, s.incarnation)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := tx.markUncertain(id, reasonDeliveryUnknown); err != nil {
				return err
			}
		}
		n = len(ids)
		return tx.withdrawOldNow()
	})
	if err == nil {
		s.recovered.Store(true)
	}
	return n, err
}
