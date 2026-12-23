package rpc

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// minFrame is the smallest frame a stream may open with: a reply holding
// the largest record the engine's limits allow. A record cannot be split,
// so a smaller frame could leave a client unable to read its workspace.
var minFrame = largestReply()

// idAllowance is the longest call ID, as encoded, the floor allows for:
// the rpc layer refuses a longer one on this stream.
const idAllowance = jsonrpc.MaxOptionalID

// largestRecord is a prompt at every bound the engine enforces: the most
// text, all of it escaped to six bytes on the wire, and the most inline
// pictures at full size, each with the longest path. Every other item kind
// is bounded below it.
func largestRecord() *workspace.Message {
	id := strings.Repeat("i", 64)
	item := &harness.Item{ID: id, Seq: 1 << 62, TurnID: id, At: time.Now(), Kind: "user",
		User: &harness.UserBody{Text: strings.Repeat("<", harness.MaxItemText), Queued: true, Withdrawn: true, Source: "unknown"}}
	for range harness.MaxImagesPerItem {
		item.User.Images = append(item.User.Images, harness.ImageRef{Path: "/" + strings.Repeat("<", 1023),
			MediaType: "image/jpeg", Bytes: harness.MaxInlineImage, Data: strings.Repeat("A", (harness.MaxInlineImage*4+2)/3)})
	}
	ids := []string{id}
	return &workspace.Message{At: time.Now(), Item: item, RequestID: id,
		Identity: workspace.Identity{Kind: "message", ID: id, Rev: strings.Repeat("9", 19)}, ConversationID: id,
		Position: workspace.Position(strings.Repeat("9", 19)), Author: "assistant", State: "interrupted", RunID: id,
		CommandID: id, AttachmentIDs: &ids}
}

// largestRequest is a request at the bounds of what it asks about: a
// command, and where it runs with all it sets, every byte escaped to six.
func largestRequest() *workspace.Request {
	id := strings.Repeat("i", 64)
	vars := make([]wire.CallVar, inspection.MaxPlaceVars)
	for i := range vars {
		vars[i] = wire.CallVar{Name: strings.Repeat("<", inspection.MaxPlaceName), Value: strings.Repeat("<", inspection.MaxPlaceText)}
	}
	place := inspection.PlaceOf(wire.ShellCall{Cwd: strings.Repeat("<", inspection.MaxPlaceText), Env: vars})
	text := strings.Repeat("<", wire.MaxInspectionBytes)
	return &workspace.Request{Identity: workspace.Identity{Kind: "request", ID: id, Rev: strings.Repeat("9", 19)},
		ConversationID: id, Generation: id, RunID: id, Question: text, State: "open", ResponseMode: "live", ExpiresAt: id, CommandID: id,
		Action:  workspace.Action{Kind: wire.SubjectCommand, Target: strings.Repeat("<", 255), Command: text, Source: wire.SourceDialog, Redacted: true, Place: place},
		Choices: []workspace.Choice{{ID: id, Label: strings.Repeat("<", wire.MaxOptionLabel)}}}
}

func largestReply() int {
	most := 0
	for _, record := range []workspace.Item{largestRecord(), largestRequest()} {
		b, err := json.Marshal(workspace.Page{Items: workspace.Items{record}, Cursor: strings.Repeat("c", 128), Next: strings.Repeat("n", 512)})
		if err != nil {
			panic(err)
		}
		most = max(most, len(b))
	}
	return most + replyWrap + idAllowance
}

// withoutPictures returns page with the inline picture data of its
// messages left out, their type, size and path kept, and whether
// anything was left out. It is the last resort for a record past the
// engine's limits: the client sees the message and that a picture was
// there, and the page and the stream go on.
func withoutPictures(page workspace.Page) (workspace.Page, bool) {
	out := page
	out.Items = make(workspace.Items, len(page.Items))
	slim := false
	for i, item := range page.Items {
		out.Items[i] = item
		m, ok := item.(*workspace.Message)
		if !ok || m.Item == nil {
			continue
		}
		copied := *m
		it := *m.Item
		if it.User != nil && hasData(it.User.Images) {
			user := *it.User
			user.Images = dropData(user.Images)
			it.User = &user
			slim = true
		}
		if it.Tool != nil && hasData(it.Tool.Images) {
			tool := *it.Tool
			tool.Images = dropData(tool.Images)
			it.Tool = &tool
			slim = true
		}
		copied.Item = &it
		out.Items[i] = &copied
	}
	return out, slim
}

func hasData(images []harness.ImageRef) bool {
	for _, img := range images {
		if img.Data != "" {
			return true
		}
	}
	return false
}

func dropData(images []harness.ImageRef) []harness.ImageRef {
	out := make([]harness.ImageRef, len(images))
	for i, img := range images {
		img.Data = ""
		out[i] = img
	}
	return out
}

// recordOverhead is what a stored record adds around the strings a command
// gave it: field names, revisions, times, positions and IDs the store
// makes. It is generous; the record schema bounds none of these tightly.
const recordOverhead = 4 << 10

// maxRecord is the largest encoded record a reply at the smallest frame
// still carries, with its page, its envelope and a call id.
var maxRecord = minFrame - largestPageWrap() - replyWrap - idAllowance

func largestPageWrap() int {
	b, err := json.Marshal(workspace.Page{Items: workspace.Items{}, Cursor: strings.Repeat("c", 128), Next: strings.Repeat("n", 512)})
	if err != nil {
		panic(err)
	}
	return len(b)
}

// tooLarge reports whether a record this command could store might not fit
// the smallest frame. A record holds the command's text at most once and
// each other string it carries at most twice (a draft's conversation is its
// ID and its conversationId), all escaped as encoding/json writes them.
func tooLarge(c workspace.Command) bool {
	// Form values are bounded by their incoming frame and per-value
	// limits. Only IDs can be copied into a receipt.
	c.Answers = nil
	all, err := json.Marshal(c)
	if err != nil {
		return true
	}
	text := ""
	switch {
	case c.Text != nil:
		text = *c.Text
	case c.Content != nil:
		text = c.Content.Text
	}
	t, _ := json.Marshal(text)
	return 2*len(all)-len(t)+recordOverhead > maxRecord
}

// unreadable stands in for a record that cannot fit a frame even without
// its pictures. Clients keep a record that does not decode as an
// unreadable placeholder with its identity, which disables any decision
// on it; shortened text, by contrast, could be edited and saved over the
// real draft.
func unreadable(item workspace.Item) workspace.Item {
	b, _ := json.Marshal(item)
	var id workspace.Identity
	json.Unmarshal(b, &id)
	return &workspace.Unreadable{Identity: id, Unreadable: true}
}
