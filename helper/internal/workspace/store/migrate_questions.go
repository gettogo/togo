package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Migrate one item at a time with exactly the rule used for new history.
// Never print the unfiltered JSON, even if an old record is malformed.
func migrateQuestionItems(ctx context.Context, tx *sql.Tx) error {
	var last int64
	for {
		var id int64
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT rowid, item FROM message WHERE rowid>?
			AND item<>'' AND json_type(item,'$.question.answered')='object' ORDER BY rowid LIMIT 1`, last).Scan(&id, &raw)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		last = id
		var item harness.Item
		if json.Unmarshal([]byte(raw), &item) != nil || item.Question == nil {
			return invalid("malformed question history")
		}
		filtered, err := encodeItem(withoutAnswerText(&item))
		if err != nil {
			return err
		}
		if filtered != raw {
			if _, err := tx.ExecContext(ctx, `UPDATE message SET rev=rev+1,item=? WHERE rowid=?`, filtered, id); err != nil {
				return err
			}
		}
	}
}
