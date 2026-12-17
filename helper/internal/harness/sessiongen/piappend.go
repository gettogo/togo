package sessiongen

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"time"
)

// AppendPiJournal continues a journal file a live pi desk already
// opened: the helper starts the desk with "pi --session <file>", the
// desk wrote the header and the model records into that exact file, and
// the engine follows it - a journal beside it is read by nobody. The
// story records are appended to the file itself, carrying their own
// older timestamps, chained to the file's last record. The first record
// comes after start (or the file's last record, if that is older), each
// one gap to one and a half gaps after the one before.
func AppendPiJournal(file string, seed int64, start time.Time, gap time.Duration, turns []SeedTurn) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	lines := 0
	lastID := ""
	var lastAt time.Time
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		lines++
		var e struct {
			ID        string `json:"id"`
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(line, &e) == nil {
			lastID = e.ID
			if at, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
				lastAt = at
			}
		}
	}
	if lines == 0 {
		return fmt.Errorf("sessiongen: %s holds no records to continue", file)
	}
	if gap <= 0 {
		gap = 2 * time.Second
	}
	rnd := rand.New(rand.NewPCG(uint64(seed), uint64(seed)^0x9e3779b97f4a7c15))
	at := lastAt
	if at.IsZero() || start.Before(at) {
		at = start
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	seq := 0
	next := func() (string, time.Time) {
		seq++
		id := fmt.Sprintf("%08x%08x", rnd.Uint32(), rnd.Uint32()&0xffffff00|uint32(seq))
		at = at.Add(gap + time.Duration(rnd.Int64N(int64(gap)/2+1)))
		return id, at
	}
	write := func(e map[string]any) error {
		id, when := next()
		e["id"] = id
		e["parentId"] = lastID
		e["timestamp"] = stamp(when)
		lastID = id
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		_, err = out.Write(append(raw, '\n'))
		return err
	}
	for _, t := range turns {
		if err := write(map[string]any{
			"type": "message", "message": map[string]any{"role": "user", "content": t.Prompt},
		}); err != nil {
			return err
		}
		if t.Tool != nil {
			id := fmt.Sprintf("call_%08x", rnd.Uint32())
			if err := write(map[string]any{
				"type": "message", "message": map[string]any{
					"role": "assistant",
					"content": []any{map[string]any{"type": "toolCall", "id": id, "name": t.Tool.Kind,
						"arguments": map[string]any{"path": t.Tool.Path}}},
					"stopReason": "toolUse",
				},
			}); err != nil {
				return err
			}
			if err := write(map[string]any{
				"type": "message", "message": map[string]any{
					"role": "toolResult", "toolCallId": id, "toolName": t.Tool.Kind,
					"content": textBlock(t.Tool.Output), "isError": false,
				},
			}); err != nil {
				return err
			}
		}
		if err := write(map[string]any{
			"type": "message", "message": map[string]any{
				"role": "assistant", "content": textBlock(t.Reply), "stopReason": "stop",
			},
		}); err != nil {
			return err
		}
	}
	return nil
}
