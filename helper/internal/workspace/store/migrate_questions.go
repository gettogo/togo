package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Migrate one item at a time with exactly the rule used for new history.
// A broken item must not keep the whole database from opening.
func migrateQuestionItems(ctx context.Context, tx *sql.Tx) error {
	var last int64
	damaged := 0
	for {
		var id int64
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT rowid, item FROM message WHERE rowid>?
			AND item<>'' AND CASE WHEN json_valid(item) THEN json_type(item,'$.question.answered') IS NOT NULL
			ELSE 1 END ORDER BY rowid LIMIT 1`, last).Scan(&id, &raw)
		if err == sql.ErrNoRows {
			if damaged > 0 {
				slog.Warn("workspace migration omitted damaged question answers", "count", damaged)
			}
			return nil
		}
		if err != nil {
			return err
		}
		last = id
		filtered, ok := filterPastItem(raw)
		if !ok {
			damaged++
			// Preserve the prompt and mark it read-only if removing just
			// the damaged answer makes this record readable.
			filtered = ""
			var stripped string
			err = tx.QueryRowContext(ctx, `SELECT CASE WHEN json_valid(?1) THEN
				json_remove(?1,'$.question.answered','$.question.answeredInWords') ELSE '' END`, raw).Scan(&stripped)
			if err != nil {
				return err
			}
			var item harness.Item
			if json.Unmarshal([]byte(stripped), &item) == nil && item.Question != nil {
				no := false
				item.Question.Answerable = &no
				filtered, err = encodeItem(withoutAnswerText(&item))
				if err != nil {
					return err
				}
			}
		}
		if filtered != raw {
			if _, err := tx.ExecContext(ctx, `UPDATE message SET rev=rev+1,item=? WHERE rowid=?`, filtered, id); err != nil {
				return err
			}
		}
	}
}

func filterPastItem(raw string) (string, bool) {
	var item harness.Item
	if json.Unmarshal([]byte(raw), &item) != nil || item.Question == nil {
		return "", false
	}
	out, err := encodeItem(withoutAnswerText(&item))
	return out, err == nil
}
