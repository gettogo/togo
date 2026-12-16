package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/gettogo/togo/helper/internal/harness"
)

var errKeyTaken = errors.New("the source entry already belongs to another prompt")

// linkPrompt runs only for proven input. The transcript may have arrived
// before proof without a phone ID, for example across a helper restart.
// Keep the command's stable message ID and the transcript's actual order.
func (tx *wtx) linkPrompt(e effectRow, key string) error {
	var linked string
	if err := tx.row(`SELECT COALESCE(source_key,'') FROM message WHERE id=? AND conversation=?`, e.Message, e.Conversation).Scan(&linked); err != nil {
		return err
	}
	if linked == key {
		return nil
	}
	if linked != "" {
		return errKeyTaken
	}
	var old, owner, author, body, item, run string
	var position, revision, at int64
	err := tx.row(`SELECT id,command,author,body,item,run,position,rev,at FROM message
		WHERE conversation=? AND source_key=?`, e.Conversation, key).Scan(&old, &owner, &author, &body, &item, &run, &position, &revision, &at)
	if err == sql.ErrNoRows {
		_, err = tx.exec(`UPDATE message SET source_key=? WHERE id=?`, key, e.Message)
		return err
	}
	if err != nil {
		return err
	}
	if owner != "" || author != "user" {
		return errKeyTaken
	}
	item, err = tx.phoneSpelling(e.Message, item)
	if err != nil {
		return err
	}
	if _, err := tx.exec(`DELETE FROM message WHERE id=?`, old); err != nil {
		return err
	}
	step("proof.removed")
	if tx.removed == nil {
		tx.removed = map[ref]string{}
	}
	tx.removed[ref{kindMessage, old}] = rev(revision + 1)
	tx.touch(kindMessage, old)
	if _, err := tx.exec(`UPDATE message SET source_key=?,body=?,item=?,run=?,position=?,at=?,rev=rev+1 WHERE id=?`, key, body, item, run, position, at, e.Message); err != nil {
		return err
	}
	tx.touch(kindMessage, e.Message)
	return tx.replaceMessageReferences(e.Conversation, old, e.Message)
}

func (tx *wtx) replaceMessageReferences(conv, old, id string) error {
	if _, err := tx.exec(`UPDATE conversation SET
		latest_message=(SELECT id FROM message WHERE conversation=? ORDER BY position DESC LIMIT 1),
		read_through=CASE WHEN read_through=? THEN ? ELSE read_through END WHERE id=?`, conv, old, id, conv); err != nil {
		return err
	}
	if err := tx.bumpConversation(conv); err != nil {
		return err
	}
	if n, err := tx.exec(`UPDATE draft SET reply_to=?,rev=rev+1 WHERE conversation=? AND reply_to=?`, id, conv, old); err != nil {
		return err
	} else if n > 0 {
		tx.touch(kindDraft, conv)
	}
	for _, v := range []struct{ kind, field string }{{kindRun, "cause"}, {kindMessage, "reply_to"}} {
		ids, err := tx.strings("SELECT id FROM "+v.kind+" WHERE conversation=? AND "+v.field+"=?", conv, old)
		if err != nil {
			return err
		}
		for _, row := range ids {
			if _, err := tx.exec("UPDATE "+v.kind+" SET "+v.field+"=?,rev=rev+1 WHERE id=?", id, row); err != nil {
				return err
			}
			tx.touch(v.kind, row)
		}
	}
	return nil
}

// PromptCorrelation groups claims by the exact text the agent will record.
func PromptCorrelation(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// phoneSpelling keeps a proven message's metadata and order but displays
// the sender's own text. Never replace a redaction or another revision:
// only restore when the mapped text matches the claim byte for byte.
func (tx *wtx) phoneSpelling(id, item string) (string, error) {
	if item == "" {
		return item, nil
	}
	var it harness.Item
	if err := json.Unmarshal([]byte(item), &it); err != nil {
		return "", err
	}
	if it.User == nil {
		return item, nil
	}
	var raw string
	err := tx.row(`SELECT e.payload FROM effect e JOIN message m ON m.command=e.command
	 WHERE m.id=? AND e.kind='prompt' AND e.correlation=?`, id, PromptCorrelation(it.User.Text)).Scan(&raw)
	if err == sql.ErrNoRows {
		return item, nil
	}
	if err != nil {
		return "", err
	}
	p, err := decodePayload(raw)
	if err != nil {
		return "", err
	}
	if p.Text == it.User.Text {
		return item, nil
	}
	it.User.Text = p.Text
	return encodeItem(&it)
}
