package rpc

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// minFrame is the smallest frame a stream may open with: a reply holding
// the largest record the engine's limits allow. A record cannot be split,
// so a smaller frame could leave a client unable to read its workspace.
var minFrame = largestReply()

// idAllowance is the call ID length the floor allows for; the app's IDs are
// small integers.
const idAllowance = 32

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

func largestReply() int {
	page := workspace.Page{Items: workspace.Items{largestRecord()}, Cursor: strings.Repeat("c", 128), Next: strings.Repeat("n", 512)}
	b, err := json.Marshal(page)
	if err != nil {
		panic(err)
	}
	return len(b) + replyWrap + idAllowance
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
