package rpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// readHook, when set by a test, runs at the start of every read.
var readHook func(p workspace.Read)

const (
	// pageSlack leaves room around a page's items for its cursor and next
	// token, so the first try nearly always fits.
	pageSlack = 1 << 10
	// historyPage is how many messages a history read asks for first.
	historyPage = 50
	// fitTries bounds how often a read is retried smaller to fit a frame.
	fitTries = 6
)

// read serves one view. Every answer is measured as encoded against the
// stream's frame: a page that is too large is read again smaller, and a
// record that cannot fit alone is refused, never clipped.
func (s *Server) read(ctx context.Context, st *stream, db *store.Store, params json.RawMessage) (any, *jsonrpc.Error) {
	var p workspace.Read
	if !presentAndSet(params, "view") || !decodeStrict(params, &p) {
		return nil, invalid("the read does not match workspace.read")
	}
	if reason := checkRead(p); reason != "" {
		return nil, invalid(reason)
	}
	if readHook != nil {
		readHook(p)
	}
	if s.onRead != nil && p.ConversationID != "" {
		s.onRead(p.ConversationID)
	}
	limit := room(ctx, st.frame())
	var out json.RawMessage
	var err error
	slim := false
	switch p.View {
	case "snapshot":
		out, err = snapshot(ctx, db, p.Page, limit, &slim, st.forms, st.place)
	case "messages":
		out, err = history(ctx, db, p, limit, &slim, st.place)
	case "message":
		out, err = message(ctx, db, p, limit, &slim, st.place)
	case "body", "patch":
		out, err = body(ctx, db, p, limit)
	case "receipt":
		var r workspace.Receipt
		if r, err = db.ReadReceipt(ctx, p.CommandID); err == nil {
			out, err = fitting(&r, limit)
		}
	}
	if errors.Is(err, errTooLarge) {
		s.logf("workspace: read %s: one record is larger than the frame", p.View)
		return nil, internal()
	}
	if err != nil {
		return nil, s.storeError("read "+p.View, err)
	}
	if slim {
		s.logf("workspace: read %s: a record over the frame was sent without its pictures or marked unreadable", p.View)
	}
	return out, nil
}

// checkRead enforces the fields each view takes, as the contract lists
// them, and names the view's fields, never their values.
func checkRead(p workspace.Read) string {
	set := map[string]bool{
		"conversationId": p.ConversationID != "", "messageId": p.MessageID != "", "messageRev": p.MessageRev != "",
		"direction": p.Direction != "", "changeId": p.ChangeID != "", "changeRev": p.ChangeRev != "",
		"commandId": p.CommandID != "", "page": p.Page != "",
	}
	var required, optional []string
	switch p.View {
	case "snapshot":
		optional = []string{"page"}
	case "message":
		required = []string{"conversationId", "messageId"}
	case "messages":
		required, optional = []string{"conversationId", "direction"}, []string{"page", "messageId"}
		if p.Direction != "before" && p.Direction != "after" {
			return "direction is before or after"
		}
	case "patch":
		required, optional = []string{"changeId", "changeRev"}, []string{"page"}
	case "body":
		required, optional = []string{"messageId", "messageRev"}, []string{"page"}
	case "receipt":
		required = []string{"commandId"}
	default:
		return "unknown view"
	}
	for _, f := range required {
		if !set[f] {
			return p.View + " needs " + f
		}
		delete(set, f)
	}
	for _, f := range optional {
		delete(set, f)
	}
	for f, on := range set {
		if on {
			return p.View + " does not take " + f
		}
	}
	return ""
}

var errTooLarge = errors.New("record larger than the frame")

// fitting encodes v and checks it against limit.
func fitting(v any, limit int) (json.RawMessage, error) {
	b, err := encoded(v)
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, errTooLarge
	}
	return b, nil
}

// snapshot reads one page, asking the store for less until it fits. The
// store sizes items as it encodes them, so the first try is close.
func snapshot(ctx context.Context, db *store.Store, page string, limit int, slim *bool, forms, place bool) (json.RawMessage, error) {
	req := store.SnapshotRequest{Page: page, Forms: forms, Place: place, MaxBytes: limit - pageSlack}
	for range fitTries {
		if req.MaxBytes < 1 {
			break
		}
		got, err := db.Snapshot(ctx, req)
		if err != nil {
			return nil, err
		}
		b, err := encoded(got)
		if err != nil {
			return nil, err
		}
		if len(b) <= limit {
			return b, nil
		}
		if len(got.Items) <= 1 {
			return slimmed(got, limit, slim)
		}
		req.MaxBytes -= len(b) - limit + pageSlack
	}
	return nil, errTooLarge
}

// historyToken continues a history read where the last page ended. It is
// the edge message's ID, opaque to the client.
type historyToken struct {
	Anchor string `json:"m"`
}

// history pages through a conversation. The store returns no token, so
// one is added here whenever the page may have stopped short, including
// when it was read smaller to fit, and nothing is skipped without a way
// to fetch it.
func history(ctx context.Context, db *store.Store, p workspace.Read, limit int, slim *bool, place bool) (json.RawMessage, error) {
	anchor := p.MessageID
	if p.Page != "" {
		var tok historyToken
		raw, err := base64.RawURLEncoding.DecodeString(p.Page)
		if err != nil || json.Unmarshal(raw, &tok) != nil || tok.Anchor == "" {
			return nil, store.ErrPageExpired
		}
		anchor = tok.Anchor
	}
	for n := historyPage; n >= 1; n /= 2 {
		got, err := db.History(ctx, store.HistoryRequest{ConversationID: p.ConversationID, Direction: p.Direction, MessageID: anchor, Limit: n, Place: place})
		if errors.Is(err, store.ErrNotFound) && p.Page != "" {
			return nil, store.ErrPageExpired
		}
		if err != nil {
			return nil, err
		}
		if len(got.Items) == n {
			edge := got.Items[len(got.Items)-1]
			if p.Direction == "before" {
				edge = got.Items[0]
			}
			if m, ok := edge.(*workspace.Message); ok {
				tok, _ := json.Marshal(historyToken{Anchor: m.ID})
				got.Next = base64.RawURLEncoding.EncodeToString(tok)
			}
		}
		b, err := encoded(got)
		if err != nil {
			return nil, err
		}
		if len(b) <= limit {
			return b, nil
		}
		if n == 1 {
			return slimmed(got, limit, slim)
		}
	}
	return nil, errTooLarge
}

// slimmed is a one-record page that did not fit: sent without its inline
// pictures when that is enough, and otherwise with the record marked
// unreadable, so one record never stops a client from reading the rest.
func slimmed(page workspace.Page, limit int, slim *bool) (json.RawMessage, error) {
	*slim = true
	if thin, ok := withoutPictures(page); ok {
		if b, err := encoded(thin); err == nil && len(b) <= limit {
			return b, nil
		}
	}
	marked := page
	marked.Items = make(workspace.Items, len(page.Items))
	for i, item := range page.Items {
		marked.Items[i] = unreadable(item)
	}
	b, err := encoded(marked)
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, errTooLarge
	}
	return b, nil
}

// message reads one current record. The store has no point read, so it is
// the one message after its predecessor in the same conversation, checked
// by ID: a race with a new message can only miss, never return another.
func message(ctx context.Context, db *store.Store, p workspace.Read, limit int, slim *bool, place bool) (json.RawMessage, error) {
	prev, err := db.History(ctx, store.HistoryRequest{ConversationID: p.ConversationID, Direction: "before", MessageID: p.MessageID, Limit: 1})
	if err != nil {
		return nil, err
	}
	req := store.HistoryRequest{ConversationID: p.ConversationID, Direction: "after", Limit: 1, Place: place}
	if len(prev.Items) == 1 {
		m, ok := prev.Items[0].(*workspace.Message)
		if !ok {
			return nil, store.ErrNotFound
		}
		req.MessageID = m.ID
	}
	got, err := db.History(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(got.Items) != 1 {
		return nil, store.ErrNotFound
	}
	if m, ok := got.Items[0].(*workspace.Message); !ok || m.ID != p.MessageID {
		return nil, store.ErrNotFound
	}
	b, err := fitting(got, limit)
	if errors.Is(err, errTooLarge) {
		return slimmed(got, limit, slim)
	}
	return b, err
}

// body reads one chunk of a long body or patch. JSON escaping can make a chunk up
// to six times its size, so a chunk that does not fit is read again at
// the size that would have, and finally at the size that always does.
func body(ctx context.Context, db *store.Store, p workspace.Read, limit int) (json.RawMessage, error) {
	chunk := limit - pageSlack
	for try := range fitTries {
		if try == fitTries-1 {
			chunk = (limit - pageSlack) / 6
		}
		if chunk < 4 {
			break
		}
		var got workspace.Page
		var err error
		if p.View == "patch" {
			got, err = db.Patch(ctx, store.PatchRequest{ChangeID: p.ChangeID, ChangeRev: p.ChangeRev, Page: p.Page, ChunkBytes: chunk})
		} else {
			got, err = db.Body(ctx, store.BodyRequest{MessageID: p.MessageID, MessageRev: p.MessageRev, Page: p.Page, ChunkBytes: chunk})
		}
		if err != nil {
			return nil, err
		}
		b, err := encoded(got)
		if err != nil {
			return nil, err
		}
		if len(b) <= limit {
			return b, nil
		}
		chunk = chunk*(limit-pageSlack)/len(b) - pageSlack
	}
	return nil, errTooLarge
}
