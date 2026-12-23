package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// command is one receipt row while it is being written.
type command struct {
	effect                                                           string
	ID, Principal, Op, Intent, State, Reason, CurrentRev             string
	Conversation, Generation, Run, Request, Message, Draft, Replaces string
	Resolution, ResolutionCommand                                    string
}

func (tx *wtx) insertCommand(c *command) error {
	_, err := tx.exec(`INSERT INTO command(id, principal, op, intent, state, reason, current_rev, conversation,
		generation, run, request, message, draft, replaces, rev) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`,
		c.ID, c.Principal, c.Op, c.Intent, c.State, c.Reason, c.CurrentRev, c.Conversation, c.Generation,
		c.Run, c.Request, c.Message, c.Draft, c.Replaces)
	if err == nil {
		tx.touch(kindReceipt, c.ID)
	}
	return err
}

// refuse stores a refusal under a fresh command ID, so asking again with
// the same ID returns the same answer instead of trying again.
func (tx *wtx) refuse(c *command, reason, currentRev string) error {
	c.State, c.Reason, c.CurrentRev = stateRefused, reason, currentRev
	return tx.insertCommand(c)
}

// Accept records a command once. The command ID is looked up before any
// condition that can change: the same intent returns the current receipt,
// another intent is ErrCommandReused and writes nothing. A new command is
// checked, applied or refused in one transaction with its receipt and event.
// The caller authenticates and scopes the principal first.
func (s *Store) Accept(ctx context.Context, principal, commandID string, in Intent) (workspace.Receipt, error) {
	r, _, err := s.admit(ctx, principal, commandID, in, nil)
	return r, err
}

func (s *Store) admit(ctx context.Context, principal, commandID string, in Intent, gate *Admission) (workspace.Receipt, Work, error) {
	if commandID == "" || principal == "" || in == nil {
		return workspace.Receipt{}, Work{}, invalid("a command needs an ID, a principal and an intent")
	}
	if a, ok := in.(Answer); ok && a.Answers != nil {
		in = a.frozen()
	}
	if err := in.check(); err != nil {
		return workspace.Receipt{}, Work{}, err
	}
	hash, err := intentHash(principal, in)
	if err != nil {
		return workspace.Receipt{}, Work{}, invalid("intent")
	}
	var receipt workspace.Receipt
	var work Work
	err = s.write(ctx, func(tx *wtx) error {
		var stored string
		err := tx.row(`SELECT intent FROM command WHERE id = ?`, commandID).Scan(&stored)
		step("accept.lookup")
		switch {
		case err == nil && !matchesDigest(stored, hash):
			return ErrCommandReused
		case err == nil:
		case err != sql.ErrNoRows:
			return err
		default:
			if _, ok := in.(Answer); ok {
				hash = saltedDigest(hash)
			}
			c := &command{ID: commandID, Principal: principal, Op: in.op(), Intent: hash, State: stateAccepted}
			if err := s.apply(tx, c, in, gate); err != nil {
				return err
			}
			if gate != nil && c.effect != "" {
				e, err := tx.effect(c.effect)
				if err != nil {
					return err
				}
				work, err = e.work()
				if a, ok := in.(Answer); ok {
					work.Answers, work.Text = a.Answers, a.Text
				}
				if err == nil && e.Kind == kindStop {
					err = tx.row(`SELECT native FROM run WHERE id=?`, e.Run).Scan(&work.RunNative)
				}
				if err != nil {
					return err
				}
			}
			step("accept.written")
		}
		receipt, err = loadReceipt(tx.Tx, tx.ctx, commandID)
		return err
	})
	if err != nil {
		return workspace.Receipt{}, Work{}, err
	}
	return receipt, work, nil
}

func (s *Store) apply(tx *wtx, c *command, in Intent, gate *Admission) error {
	if stop, ok := in.(Stop); ok {
		return s.stop(tx, c, stop, gate)
	}
	if a, ok := in.(Answer); ok {
		return s.answer(tx, c, a, gate)
	}
	if gate != nil && gate.Refuse != "" {
		if gate.ConversationID != "" {
			if ok, err := tx.conversationFor(c, gate.ConversationID, gate.Generation); !ok {
				return err
			}
		}
		return tx.refuse(c, gate.Refuse, "")
	}
	switch in := in.(type) {
	case Start:
		return s.startConversation(tx, c, in)
	case DraftPut:
		return s.draftPut(tx, c, in)
	case Send:
		return s.send(tx, c, in, gate)
	case Resolve:
		return s.resolve(tx, c, in, gate)
	case Advance:
		return s.advance(tx, c, in)
	case SetMark:
		return s.setMark(tx, c, in)
	}
	return invalid("unknown operation")
}

// conversationFor checks the generation the client saw. It returns false
// after storing a refusal.
func (tx *wtx) conversationFor(c *command, id, generation string) (bool, error) {
	c.Conversation = id
	var current, superseded string
	err := tx.row(`SELECT generation, superseded_by FROM conversation WHERE id = ?`, id).Scan(&current, &superseded)
	if err == sql.ErrNoRows {
		return false, tx.refuse(c, reasonNotFound, "")
	}
	if err != nil {
		return false, err
	}
	if superseded != "" {
		// Its receipt names the conversation to repeat the command in.
		return false, tx.refuse(c, reasonMerged, "")
	}
	c.Generation = current
	if current != generation {
		return false, tx.refuse(c, reasonGeneration, current)
	}
	return true, nil
}

func (tx *wtx) newEffect(c *command, kind, mode, run, request string, p payload) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var seq int64
	if err := tx.row(`SELECT COALESCE(MAX(seq), 0) + 1 FROM effect`).Scan(&seq); err != nil {
		return err
	}
	c.effect = tx.s.opts.NewID()
	_, err = tx.exec(`INSERT INTO effect(id, command, conversation, generation, run, request, kind, mode, payload,
		state, seq, rev) VALUES(?,?,?,?,?,?,?,?,?,'queued',?,1)`,
		c.effect, c.ID, c.Conversation, c.Generation, run, request, kind, mode, string(b), seq)
	return err
}

func (s *Store) startConversation(tx *wtx, c *command, in Start) error {
	c.Conversation, c.Generation = s.opts.NewID(), s.opts.NewID()
	now := tx.now()
	if err := tx.giveMark(in.ProjectID); err != nil {
		return err
	}
	if _, err := tx.exec(`INSERT INTO conversation(id, project, title, agent, route, generation, availability,
		updated_at, rev) VALUES(?,?,'',?,?,?,'unknown',?,1)`, c.Conversation, in.ProjectID, in.Agent, in.Route, c.Generation, now); err != nil {
		return err
	}
	if _, err := tx.exec(`INSERT INTO draft(conversation, text, rev) VALUES(?, '', 1)`, c.Conversation); err != nil {
		return err
	}
	tx.touch(kindConversation, c.Conversation)
	tx.touch(kindDraft, c.Conversation)
	if err := tx.insertCommand(c); err != nil {
		return err
	}
	return tx.newEffect(c, kindStart, "", "", "", payload{})
}

func (s *Store) draftPut(tx *wtx, c *command, in DraftPut) error {
	if ok, err := tx.conversationFor(c, in.ConversationID, in.Generation); !ok {
		return err
	}
	c.Draft = in.ConversationID
	var rev int64
	if err := tx.row(`SELECT rev FROM draft WHERE conversation = ?`, in.ConversationID).Scan(&rev); err != nil {
		return err
	}
	if strconv.FormatInt(rev, 10) != in.DraftRev {
		return tx.refuse(c, reasonConflict, strconv.FormatInt(rev, 10))
	}
	if _, err := tx.exec(`UPDATE draft SET text = ?, reply_to = ?, attachments = ?, rev = rev + 1 WHERE conversation = ?`,
		in.Text, in.ReplyTo, joinIDs(in.AttachmentIDs), in.ConversationID); err != nil {
		return err
	}
	tx.touch(kindDraft, in.ConversationID)
	c.State = stateApplied
	return tx.insertCommand(c)
}

// send freezes the text it will type. With a draft revision it sends that
// revision's text and nothing else; a newer draft refuses the send and is
// kept for the person to look at.
func (s *Store) send(tx *wtx, c *command, in Send, gate *Admission) error {
	if ok, err := tx.conversationFor(c, in.ConversationID, in.Generation); !ok {
		return err
	}
	if refused, err := tx.refuseUnoffered(c, promptAction(in.Mode)); refused || err != nil {
		return err
	}
	var p payload
	if in.Content != nil {
		p = payload{Text: in.Content.Text, ReplyTo: in.Content.ReplyTo, AttachmentIDs: in.Content.AttachmentIDs}
	} else {
		var rev int64
		var attachments string
		if err := tx.row(`SELECT text, reply_to, attachments, rev FROM draft WHERE conversation = ?`, in.ConversationID).
			Scan(&p.Text, &p.ReplyTo, &attachments, &rev); err != nil {
			return err
		}
		if strconv.FormatInt(rev, 10) != in.DraftRev {
			return tx.refuse(c, reasonConflict, strconv.FormatInt(rev, 10))
		}
		p.AttachmentIDs = splitIDs(attachments)
		c.Draft = in.ConversationID
	}
	if gate != nil && gate.CheckPrompt != nil {
		if reason := gate.CheckPrompt(in.Mode, p.Text, p.AttachmentIDs); reason != "" {
			return tx.refuse(c, reason, "")
		}
	}
	p.QueueOwner = in.QueueOwner
	if p.Text == "" && len(p.AttachmentIDs) == 0 {
		return tx.refuse(c, reasonEmpty, "")
	}
	if in.Mode == "now" {
		if hold, err := tx.nowBlock(in.ConversationID, ""); err != nil || hold != "" {
			if err != nil {
				return err
			}
			return tx.refuse(c, hold, "")
		}
	}
	if c.Draft != "" {
		if _, err := tx.exec(`UPDATE draft SET text = '', reply_to = '', attachments = '', rev = rev + 1 WHERE conversation = ?`, c.Draft); err != nil {
			return err
		}
		tx.touch(kindDraft, c.Draft)
	}
	id, err := tx.addMessage(in.ConversationID, message{Author: "user", Body: p.Text, State: stateQueued,
		Command: c.ID, ReplyTo: p.ReplyTo, Attachments: joinIDs(p.AttachmentIDs)})
	if err != nil {
		return err
	}
	c.Message = id
	if err := tx.insertCommand(c); err != nil {
		return err
	}
	if err := tx.newEffect(c, kindPrompt, in.Mode, "", "", p); err != nil {
		return err
	}
	return tx.refreshHolds(in.ConversationID)
}

// answer claims the request for this command alone. A second answer to the
// same request is refused, whatever its choice. What the store knows of
// the request decides first; then whether the conversation offers answers;
// then the caller's look at the live request (gate).
func (s *Store) answer(tx *wtx, c *command, in Answer, gate *Admission) error {
	if ok, err := tx.conversationFor(c, in.ConversationID, in.Generation); !ok {
		return err
	}
	c.Run, c.Request = in.RunID, in.RequestID
	r, err := tx.request(in.RequestID)
	if err == ErrNotFound || (err == nil && (r.Conversation != in.ConversationID || r.Run != in.RunID)) {
		return tx.refuse(c, reasonNotFound, "")
	}
	if err != nil {
		return err
	}
	rev := strconv.FormatInt(r.Rev, 10)
	switch {
	case r.State == "claimed":
		return tx.refuse(c, reasonAlreadyClaimed, rev)
	case r.State == stateUncertain:
		return tx.refuse(c, reasonAnswerUncertain, rev)
	case r.State != "open" || r.Generation != c.Generation:
		return tx.refuse(c, reasonRequestClosed, rev)
	case rev != in.RequestRev:
		return tx.refuse(c, reasonConflict, rev)
	case r.Mode == "terminal":
		return tx.refuse(c, reasonTerminalOnly, rev)
	case !r.mayAnswer(in):
		return tx.refuse(c, reasonIncomplete, rev)
	case !r.takesPick(in):
		return tx.refuse(c, PickOne, rev)
	case r.Form != "" && in.Legacy:
		picks := r.legacyPicks()
		if len(picks) == 0 {
			return tx.refuse(c, reasonTerminalOnly, rev)
		}
		if in.Answers != nil || in.Text != "" {
			return tx.refuse(c, "invalid_form", rev)
		}
		if !slices.ContainsFunc(picks, func(c workspace.Choice) bool { return c.ID == in.ChoiceID }) {
			return tx.refuse(c, reasonUnknownChoice, "")
		}
	case r.Form != "" || in.Answers != nil:
		if !r.acceptsForm(in.Answers) {
			return tx.refuse(c, "invalid_form", rev)
		}
	case !r.hasChoice(in.ChoiceID):
		return tx.refuse(c, reasonUnknownChoice, "")
	}
	if gone, err := tx.requestGone(r); err != nil || gone != "" {
		if err != nil {
			return err
		}
		return tx.refuse(c, gone, rev)
	}
	if refused, err := tx.refuseUnoffered(c, "answer"); refused || err != nil {
		return err
	}
	if gate != nil && gate.Refuse != "" {
		return tx.refuse(c, gate.Refuse, rev)
	}
	if err := tx.setRequestState(r.ID, "claimed", c.ID); err != nil {
		return err
	}
	if err := tx.insertCommand(c); err != nil {
		return err
	}
	p := payload{RequestNative: r.Native, ChoiceID: in.ChoiceID, Typed: in.Text != ""}
	if in.Answers != nil {
		p.FormDigest = saltedDigest(formHash(*in.Answers))
		p.HookProofOnly = gate != nil && gate.HookProofOnly
	}
	return tx.newEffect(c, kindAnswer, "", r.Run, r.ID, p)
}

func (s *Store) stop(tx *wtx, c *command, in Stop, gate *Admission) error {
	if ok, err := tx.conversationFor(c, in.ConversationID, in.Generation); !ok {
		return err
	}
	c.Run = in.RunID
	var ended int64
	var conversation, active, native string
	err := tx.row(`SELECT r.ended_at, r.conversation, c.active_run, r.native FROM run r JOIN conversation c ON c.id = r.conversation
		WHERE r.id = ?`, in.RunID).Scan(&ended, &conversation, &active, &native)
	if err == sql.ErrNoRows || (err == nil && conversation != in.ConversationID) {
		return tx.refuse(c, reasonNotFound, "")
	}
	if err != nil {
		return err
	}
	// The revision records what the person saw. Running and waiting
	// are phases of the same run. Only its identity may authorize Stop.
	if ended != 0 || active != in.RunID || (gate != nil && gate.Refuse == "" && gate.RunNative != "" && !RunStands(native, gate.RunNative, gate.OpenRequests)) {
		c.State, c.Reason = stateApplied, reasonRunEnded
		return tx.insertCommand(c)
	}
	if gate != nil && gate.Refuse != "" {
		return tx.refuse(c, gate.Refuse, "")
	}
	if gate == nil || !gate.LiveStop {
		if refused, err := tx.refuseUnoffered(c, "stop"); refused || err != nil {
			return err
		}
	}
	if err := tx.insertCommand(c); err != nil {
		return err
	}
	return tx.newEffect(c, kindStop, "now", in.RunID, "", payload{})
}

// advance never moves the read marker backwards, so two devices reading at
// different speeds cannot undo each other.
func (s *Store) advance(tx *wtx, c *command, in Advance) error {
	if ok, err := tx.conversationFor(c, in.ConversationID, in.Generation); !ok {
		return err
	}
	c.Message = in.MessageID
	var position, current int64
	err := tx.row(`SELECT m.position, COALESCE((SELECT position FROM message WHERE id = v.read_through), 0)
		FROM message m JOIN conversation v ON v.id = m.conversation WHERE m.id = ? AND m.conversation = ?`,
		in.MessageID, in.ConversationID).Scan(&position, &current)
	if err == sql.ErrNoRows {
		return tx.refuse(c, reasonNotFound, "")
	}
	if err != nil {
		return err
	}
	if position > current {
		if _, err := tx.exec(`UPDATE conversation SET read_through = ?, rev = rev + 1 WHERE id = ?`, in.MessageID, in.ConversationID); err != nil {
			return err
		}
		tx.touch(kindConversation, in.ConversationID)
	}
	c.State = stateApplied
	return tx.insertCommand(c)
}
