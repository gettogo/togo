package engine

import (
	"regexp"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// phoneWindow is how long a prompt typed from the phone waits to be matched
// with the agent's record of it.
const phoneWindow = 2 * time.Minute

// phoneText is a prompt typed from the phone, waiting for the agent's own
// record of it.
//
// A prompt is noted pending before it is sent, because an agent that keeps
// a file can write its record while the helper still waits for the submit
// to show. A record that arrives then is the proof the prompt was sent: it
// takes the phone item's id and matched is set. settlePhoneLocked ends the
// pending note when sending returns; a conversation start-over drops all
// notes (conversation.go).
type phoneText struct {
	id   string
	text string
	// raw is the prompt as sent, before clipping and redaction: what the
	// screen echoes, so awaitText takes it. Kept in memory only; never
	// published or logged.
	raw string
	// key is the prompt as OMP and Pi would record it (agentText), clipped.
	key     string
	images  []harness.ImageRef
	at      time.Time
	pending bool
	matched bool
	// began is when the send began. moved says the chat started over while
	// the prompt was on its way: only a record made since it began, in the
	// conversation the chat moved to, can be the prompt's (the conversation
	// may hold the same words typed earlier at the desk).
	began time.Time
	moved bool
	// ends is s.turnEnds when the prompt was noted: a turn that ended
	// since did not answer it.
	ends uint64
}

// notePhoneLocked remembers a prompt the helper typed.
func (s *sess) notePhoneLocked(id, text string, images []harness.ImageRef) {
	s.addPhoneLocked(phoneText{id: id, text: text, images: images})
}

// pendPhoneLocked remembers a prompt about to be sent as id. The caller
// settles it with settlePhoneLocked once sending returned.
func (s *sess) pendPhoneLocked(id, text string, images []harness.ImageRef) {
	s.addPhoneLocked(phoneText{id: id, text: text, images: images, pending: true})
}

func (s *sess) addPhoneLocked(p phoneText) {
	// Kept in the form the agent's record is compared in (prepareLocked
	// clips and redacts it first): a prompt over MaxItemText, or one with
	// a key in it, still matches its record.
	p.raw = p.text
	p.ends = s.turnEnds
	red := s.e.red.String(p.text)
	p.text = strings.TrimSpace(clipItemText(red))
	p.key = agentKey(red)
	now := s.e.cfg.Now()
	keep := s.phone[:0]
	for _, q := range s.phone {
		// A pending note waits for its sender, however long typing takes.
		if q.pending || now.Sub(q.at) < phoneWindow {
			keep = append(keep, q)
		}
	}
	p.at, p.began = now, now
	s.phone = append(keep, p)
}

// settlePhoneLocked ends the pending note id once sending returned; sent
// says whether it went. It reports whether the agent's record of the
// prompt already arrived and was published as id, in which case the prompt
// reached the agent whatever sending said. A prompt that was sent and not
// yet recorded stays noted for the record to come; one that failed is
// forgotten, so the same words typed at the desk are not taken for it.
func (s *sess) settlePhoneLocked(id string, sent bool) (recorded bool) {
	for i, p := range s.phone {
		if p.id != id {
			continue
		}
		if p.matched || !sent {
			s.phone = append(s.phone[:i], s.phone[i+1:]...)
			return p.matched
		}
		s.phone[i].pending = false
		s.phone[i].at = s.e.cfg.Now()
		return false
	}
	return false
}

// phoneEndsLocked is the turn ends seen when the prompt id was noted, or
// the count now when no note is left.
func (s *sess) phoneEndsLocked(id string) uint64 {
	for _, p := range s.phone {
		if p.id == id {
			return p.ends
		}
	}
	return s.turnEnds
}

// imagePlaceholder is how an agent writes a pasted picture into the prompt
// text: "[Image #1]" (Claude Code) or "[Image 1]" (OpenCode 2).
var imagePlaceholder = regexp.MustCompile(`\[Image #?\d+\]`)

// matchPhoneLocked finds the phone prompt the agent's record of text is.
// A prompt sent with pictures matches once the pasted paths and the
// agent's [Image #n] placeholders are taken out. Notes are taken oldest
// first, each once, so the same words sent twice are two prompts.
func (s *sess) matchPhoneLocked(self, text, full string, at time.Time) (phoneText, bool) {
	text = strings.TrimSpace(text)
	now := s.e.cfg.Now()
	key := ""
	// The note with the record's exact words wins over an earlier one that
	// only matches once spacing is ignored: "a  b" and "a b" sent one after
	// the other each take their own record, whatever order they arrive in.
	i, near := -1, -1
	for j, p := range s.phone {
		if p.id == self {
			return phoneText{}, false
		}
		if p.matched {
			continue
		}
		// A note whose record never came is forgotten after phoneWindow: the
		// same words typed at the desk later are not the phone's.
		if !p.pending && now.Sub(p.at) >= phoneWindow {
			continue
		}
		// A record replayed from the conversation's past, or one the chat
		// moved to while the prompt travelled, is the prompt's only when it
		// was made since the send began: the past may hold the same words
		// typed earlier at the desk.
		if (p.moved || s.restoring) && (at.IsZero() || at.Before(p.began.Add(-stampSlack))) {
			continue
		}
		if p.text == text || (len(p.images) > 0 && strings.Join(strings.Fields(p.text), " ") == withoutImages(text, p.images)) {
			i = j
			break
		}
		if near < 0 {
			if key == "" {
				key = agentKey(full)
			}
			if p.key == key {
				near = j
			}
		}
	}
	if i < 0 {
		i = near
	}
	if i < 0 {
		return phoneText{}, false
	}
	p := s.phone[i]
	// A known agent item is a replay or revision of an earlier
	// prompt. It cannot claim a new send with the same text.
	// prepareLocked has already applied any existing alias.
	if _, seen := s.e.log.Get(s.id, self); seen {
		return phoneText{}, false
	}
	if p.pending {
		// Recorded while its sender still waits: the sender
		// settles the note. The record is the proof it was sent.
		s.phone[i].matched = true
		s.awaitLocked(p.raw, p.ends)
		return p, true
	}
	s.phone = append(s.phone[:i], s.phone[i+1:]...)
	return p, true
}

// agentKey is a prompt as OMP and Pi record what they are given (Pi's
// pi-tui editor.js, normalizeText and the paste filter): a carriage return
// or CRLF becomes a line feed, a tab four spaces, characters below 32 other
// than the line feed are dropped, and the whole text is trimmed. Nothing
// else changes: spaces inside the text, and around its lines, stay. It is
// clipped as an item is, so a long prompt clips the same on both sides.
func agentKey(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	text = strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' {
			return -1
		}
		return r
	}, text)
	return strings.TrimSpace(clipItemText(strings.TrimSpace(text)))
}

func withoutImages(text string, images []harness.ImageRef) string {
	for _, r := range images {
		if r.Path != "" {
			text = strings.ReplaceAll(text, harness.QuotePath(r.Path), "")
			text = strings.ReplaceAll(text, r.Path, "")
		}
	}
	text = imagePlaceholder.ReplaceAllString(text, "")
	return strings.Join(strings.Fields(text), " ")
}

// carryInFlightLocked is what a conversation start-over keeps of the phone
// prompts: the ones still on their way and not yet recorded, and the ones
// sent in the last movedWait whose record has not arrived, once. The
// conversation the agent moved to may begin with such a prompt (a /new typed
// at the desk makes the conversation with the next prompt, which can be the
// phone's, and the agent's first event of it can come before or after the
// typing returns); the sender settles the note either way. Every other note
// is the old conversation's.
func (s *sess) carryInFlightLocked() []phoneText {
	var keep []phoneText
	now := s.e.cfg.Now()
	for _, p := range s.phone {
		if p.matched || p.moved {
			continue
		}
		if p.pending || now.Sub(p.at) < movedWait {
			p.moved = true
			keep = append(keep, p)
		}
	}
	return keep
}

// stampSlack allows for agents that stamp their records to the whole
// second: a record made just after a send began can carry a time up to a
// second before it.
const stampSlack = time.Second

// movedWait is how long a send that saw the chat start over waits for the
// agent's record of its prompt in the new conversation. Without the record
// the prompt is refused, as it may not have arrived.
const movedWait = 5 * time.Second

// matchedLocked reports whether the agent's record of prompt id arrived.
func (s *sess) matchedLocked(id string) bool {
	for _, p := range s.phone {
		if p.id == id {
			return p.matched
		}
	}
	return false
}
