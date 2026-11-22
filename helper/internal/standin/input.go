package standin

import (
	"strings"
	"unicode/utf8"
)

// EventKind is what a key means to the input line.
type EventKind int

const (
	EvText      EventKind = iota // typed or pasted text
	EvSubmit                     // Enter
	EvBackspace                  // delete the last character
	EvClear                      // C-u or C-c: empty the line
	EvEnd                        // End: moves the cursor, which this line does not have
	EvEscape                     // a lone Escape
)

// Event is one decoded key.
type Event struct {
	Kind EventKind
	Text string // for EvText
}

type parseState int

const (
	stGround parseState = iota
	stEsc               // after ESC
	stCSI               // after ESC [
	stSS3               // after ESC O
	stPaste             // inside a bracketed paste
)

const (
	pasteEnd = "\x1b[201~"
)

// Parser turns the bytes read from a terminal into events. It keeps an
// unfinished escape sequence, character or paste between calls.
type Parser struct {
	state parseState
	csi   []byte
	rune_ []byte
	paste []byte
}

// Feed decodes b.
func (p *Parser) Feed(b []byte) []Event {
	var out []Event
	for _, c := range b {
		out = p.step(c, out)
	}
	return out
}

func (p *Parser) step(c byte, out []Event) []Event {
	switch p.state {
	case stPaste:
		p.paste = append(p.paste, c)
		if strings.HasSuffix(string(p.paste), pasteEnd) {
			text := string(p.paste[:len(p.paste)-len(pasteEnd)])
			text = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(text)
			p.paste, p.state = nil, stGround
			if text != "" {
				out = append(out, Event{Kind: EvText, Text: text})
			}
		}
		return out
	case stEsc:
		switch c {
		case '[':
			p.state, p.csi = stCSI, p.csi[:0]
			return out
		case 'O':
			p.state = stSS3
			return out
		}
		// ESC was a key of its own; c is the next one.
		p.state = stGround
		out = append(out, Event{Kind: EvEscape})
		return p.step(c, out)
	case stCSI:
		if c >= 0x40 && c <= 0x7e {
			p.state = stGround
			params := string(p.csi)
			switch {
			case c == '~' && params == "200":
				p.state, p.paste = stPaste, nil
			case c == 'F', c == '~' && (params == "4" || params == "8"):
				out = append(out, Event{Kind: EvEnd})
			}
			return out
		}
		p.csi = append(p.csi, c)
		return out
	case stSS3:
		p.state = stGround
		if c == 'F' {
			out = append(out, Event{Kind: EvEnd})
		}
		return out
	}
	// Ground.
	if len(p.rune_) > 0 || c >= 0x80 {
		p.rune_ = append(p.rune_, c)
		if utf8.FullRune(p.rune_) {
			r, _ := utf8.DecodeRune(p.rune_)
			p.rune_ = p.rune_[:0]
			out = append(out, Event{Kind: EvText, Text: string(r)})
		}
		return out
	}
	switch c {
	case 0x1b:
		p.state = stEsc
	case '\r', '\n':
		out = append(out, Event{Kind: EvSubmit})
	case 0x7f, 0x08:
		out = append(out, Event{Kind: EvBackspace})
	case 0x15, 0x03:
		out = append(out, Event{Kind: EvClear})
	default:
		if c >= 0x20 {
			out = append(out, Event{Kind: EvText, Text: string(rune(c))})
		}
	}
	return out
}

// Editor is the input line's text.
type Editor struct{ buf []rune }

// Apply changes the line as ev says. Submit leaves it for Take.
func (e *Editor) Apply(ev Event) {
	switch ev.Kind {
	case EvText:
		e.buf = append(e.buf, []rune(ev.Text)...)
	case EvBackspace:
		if len(e.buf) > 0 {
			e.buf = e.buf[:len(e.buf)-1]
		}
	case EvClear:
		e.buf = e.buf[:0]
	}
}

// Text is what the line holds.
func (e *Editor) Text() string { return string(e.buf) }

// Take returns the line's text and empties it.
func (e *Editor) Take() string {
	s := string(e.buf)
	e.buf = e.buf[:0]
	return s
}
