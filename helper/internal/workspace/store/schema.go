package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// migrations[i] moves the schema from version i to i+1. Each runs in its own
// transaction, after a copy of the file has been taken.
var migrations = []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8,
	schemaTitles, schemaMarks, schemaStarts, schemaChanges, schemaUnanswerable, schemaPicks}

// latestVersion is the newest layout this helper understands. A file with a
// higher PRAGMA user_version belongs to a newer helper and is never edited.
func latestVersion() int { return len(migrations) }

// Times are Unix milliseconds. Revisions are per record and only compared
// for equality outside this package. Every text column is NOT NULL, and an
// empty string means absent, so scans need no null handling.
const schemaV1 = `
CREATE TABLE meta(name TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;

CREATE TABLE conversation(
  id TEXT PRIMARY KEY,
  project TEXT NOT NULL,
  title TEXT NOT NULL,
  agent TEXT NOT NULL,
  route TEXT NOT NULL,
  generation TEXT NOT NULL,
  availability TEXT NOT NULL,
  session TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT '',
  active_run TEXT NOT NULL DEFAULT '',
  latest_message TEXT NOT NULL DEFAULT '',
  read_through TEXT NOT NULL DEFAULT '',
  next_position INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL,
  rev INTEGER NOT NULL) STRICT;

CREATE TABLE draft(
  conversation TEXT PRIMARY KEY REFERENCES conversation(id),
  text TEXT NOT NULL,
  reply_to TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT '',
  rev INTEGER NOT NULL) STRICT;

CREATE TABLE message(
  id TEXT PRIMARY KEY,
  conversation TEXT NOT NULL REFERENCES conversation(id),
  position INTEGER NOT NULL CHECK(position > 0),
  author TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  item TEXT NOT NULL DEFAULT '',
  request TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL,
  run TEXT NOT NULL DEFAULT '',
  command TEXT NOT NULL DEFAULT '',
  source_key TEXT,
  reply_to TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL,
  rev INTEGER NOT NULL,
  UNIQUE(conversation, position),
  UNIQUE(conversation, source_key)) STRICT;

CREATE TABLE run(
  id TEXT PRIMARY KEY,
  conversation TEXT NOT NULL REFERENCES conversation(id),
  native TEXT NOT NULL,
  generation TEXT NOT NULL,
  phase TEXT NOT NULL,
  cause TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL,
  ended_at INTEGER NOT NULL DEFAULT 0,
  rev INTEGER NOT NULL,
  UNIQUE(conversation, generation, native)) STRICT;

CREATE TABLE request(
  id TEXT PRIMARY KEY,
  conversation TEXT NOT NULL REFERENCES conversation(id),
  generation TEXT NOT NULL,
  run TEXT NOT NULL REFERENCES run(id),
  native TEXT NOT NULL,
  question TEXT NOT NULL,
  action TEXT NOT NULL,
  choices TEXT NOT NULL,
  state TEXT NOT NULL,
  mode TEXT NOT NULL,
  expires TEXT NOT NULL DEFAULT '',
  command TEXT NOT NULL DEFAULT '',
  rev INTEGER NOT NULL,
  UNIQUE(run, native)) STRICT;
CREATE INDEX request_pending ON request(conversation, state);

CREATE TABLE command(
  id TEXT PRIMARY KEY,
  principal TEXT NOT NULL,
  op TEXT NOT NULL,
  intent TEXT NOT NULL,
  state TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  current_rev TEXT NOT NULL DEFAULT '',
  conversation TEXT NOT NULL DEFAULT '',
  generation TEXT NOT NULL DEFAULT '',
  run TEXT NOT NULL DEFAULT '',
  request TEXT NOT NULL DEFAULT '',
  message TEXT NOT NULL DEFAULT '',
  draft TEXT NOT NULL DEFAULT '',
  replaces TEXT NOT NULL DEFAULT '',
  resolution TEXT NOT NULL DEFAULT '',
  resolution_command TEXT NOT NULL DEFAULT '',
  rev INTEGER NOT NULL) STRICT;
CREATE INDEX command_open ON command(state);

CREATE TABLE effect(
  id TEXT PRIMARY KEY,
  command TEXT NOT NULL UNIQUE REFERENCES command(id),
  conversation TEXT NOT NULL REFERENCES conversation(id),
  generation TEXT NOT NULL,
  run TEXT NOT NULL DEFAULT '',
  request TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL,
  mode TEXT NOT NULL DEFAULT '',
  payload TEXT NOT NULL,
  state TEXT NOT NULL,
  seq INTEGER NOT NULL,
  hold TEXT NOT NULL DEFAULT '',
  blocking TEXT NOT NULL DEFAULT '',
  incarnation INTEGER NOT NULL DEFAULT 0,
  claimed_at INTEGER NOT NULL DEFAULT 0,
  mark_feed TEXT NOT NULL DEFAULT '',
  mark_identity TEXT NOT NULL DEFAULT '',
  mark_position INTEGER NOT NULL DEFAULT 0,
  correlation TEXT NOT NULL DEFAULT '',
  proof TEXT UNIQUE,
  stale INTEGER NOT NULL DEFAULT 0,
  rev INTEGER NOT NULL) STRICT;
CREATE INDEX effect_lane ON effect(conversation, state, seq);
CREATE INDEX effect_state ON effect(state, seq);

CREATE TABLE source(
  conversation TEXT NOT NULL REFERENCES conversation(id),
  feed TEXT NOT NULL,
  identity TEXT NOT NULL,
  position INTEGER NOT NULL,
  PRIMARY KEY(conversation, feed)) STRICT;

CREATE TABLE event(
  cursor INTEGER PRIMARY KEY,
  at INTEGER NOT NULL,
  refs TEXT NOT NULL) STRICT;
`

// Version 2 keeps, for each source, the generation it was read under and
// the order sources were written in, so delivery can tell the current one;
// and for each conversation the actions its source declared, with reasons.
const schemaV2 = `
ALTER TABLE source ADD COLUMN generation TEXT NOT NULL DEFAULT '';
ALTER TABLE source ADD COLUMN serial INTEGER NOT NULL DEFAULT 0;
ALTER TABLE conversation ADD COLUMN offered TEXT NOT NULL DEFAULT '';
`

// Version 3 keeps the agent's own name for each conversation, the
// conversation one was merged into, the agent processes known to be over,
// and the conversation an agent reporting again after its end was given.
// Names are not unique: two live agents may serve one conversation.
const schemaV3 = `
ALTER TABLE conversation ADD COLUMN native TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation ADD COLUMN superseded_by TEXT NOT NULL DEFAULT '';
CREATE INDEX conversation_native ON conversation(agent, native) WHERE native <> '';
CREATE TABLE generation_end(
  conversation TEXT NOT NULL,
  generation TEXT NOT NULL,
  PRIMARY KEY(conversation, generation)) STRICT;
CREATE TABLE split(
  conversation TEXT NOT NULL,
  generation TEXT NOT NULL,
  target TEXT NOT NULL REFERENCES conversation(id),
  PRIMARY KEY(conversation, generation)) STRICT;
`

// Version 4 keeps how far each conversation's history is read, and why
// it cannot be when it cannot.
const schemaV4 = `
ALTER TABLE conversation ADD COLUMN history TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation ADD COLUMN history_reason TEXT NOT NULL DEFAULT '';
`

// Version 5 keeps how an answered request ended, as far as the agent's
// record or an acknowledgement says: the decision and the choice taken.
const schemaV5 = `
ALTER TABLE request ADD COLUMN decision TEXT NOT NULL DEFAULT '';
ALTER TABLE request ADD COLUMN choice TEXT NOT NULL DEFAULT '';
`

// The only choices the route to the agent takes, a JSON list of their ids,
// for a request it takes less for than its question allows.
const schemaPicks = `
ALTER TABLE request ADD COLUMN picks TEXT NOT NULL DEFAULT '';
`

// Why an open request cannot be answered from here, for a person to read.
const schemaUnanswerable = `
ALTER TABLE request ADD COLUMN unanswerable TEXT NOT NULL DEFAULT '';
`

// The project key already identifies one directory on one host. Store
// only the display name. A snapshot needs one indexed lookup per chat.
const schemaV6 = `
CREATE TABLE project_name(project TEXT PRIMARY KEY, name TEXT NOT NULL) STRICT;
CREATE INDEX last_ended ON run(conversation, ended_at DESC, started_at DESC, id DESC)
    WHERE ended_at <> 0;
`

// Older helpers stored scalar answer text in the delivery effect. An
// answer is never dispatched from disk, even after recovery.
const schemaV7 = `
ALTER TABLE request ADD COLUMN form TEXT NOT NULL DEFAULT '';
ALTER TABLE request ADD COLUMN occurrence TEXT NOT NULL DEFAULT '';
CREATE TABLE past_ask(request TEXT NOT NULL REFERENCES request(id) ON DELETE CASCADE,
    occurrence TEXT NOT NULL, PRIMARY KEY(request, occurrence)) STRICT;
UPDATE effect SET payload = json_set(json_remove(payload, '$.text'), '$.typed', json('true'))
 WHERE kind = 'answer' AND json_type(payload, '$.text') IS NOT NULL;
`

// A session's terminal shows one conversation at a time (leave.go). Older
// helpers could leave a session with more than one online: which one it
// shows is not known, so none of them is online until the next one shown
// says so. The index then holds it for good. When it changed any, a follower
// cannot be told what: the history it follows ends, its cursor expires and
// it reads a snapshot.
const schemaV8 = `
CREATE TEMP VIEW doubles AS SELECT session FROM conversation WHERE availability = 'online' AND route = 'terminal'
 AND session <> '' AND superseded_by = '' GROUP BY session HAVING COUNT(*) > 1;
DELETE FROM event WHERE EXISTS (SELECT 1 FROM doubles);
INSERT INTO meta(name, value) SELECT 'head', '1' WHERE EXISTS (SELECT 1 FROM doubles)
 ON CONFLICT(name) DO UPDATE SET value = CAST(value AS INTEGER) + 1;
UPDATE conversation SET availability = 'unknown', rev = rev + 1
 WHERE availability = 'online' AND route = 'terminal' AND session <> '' AND superseded_by = ''
   AND session IN (SELECT session FROM doubles);
DROP VIEW doubles;
CREATE UNIQUE INDEX one_online ON conversation(session)
 WHERE availability = 'online' AND route = 'terminal' AND session <> '' AND superseded_by = '';
`

// schemaTitles keeps where each conversation's title came from (TitleGiven and
// the rest), so a later title of a lower kind leaves it as it is, also
// after a restart, and the subject of the first prompt read, and whether
// it was read from the beginning of the history: the title of that kind,
// kept for itself while another kind wins.
// Conversations from before start with no source, so a name a person gave
// earlier can be replaced once; no released helper wrote this store.
// It is the migration to version 9 (migrations).
const schemaTitles = `
ALTER TABLE conversation ADD COLUMN title_source TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation ADD COLUMN subject TEXT NOT NULL DEFAULT '';
ALTER TABLE conversation ADD COLUMN subject_first INTEGER NOT NULL DEFAULT 0;
`

// schemaMarks keeps each project's mark and colour (marks.go), given once
// when the project is first recorded. Projects already recorded get theirs
// in the same step, in the order they were first recorded (markExisting).
const schemaMarks = `
CREATE TABLE project_mark(project TEXT PRIMARY KEY, mark TEXT NOT NULL, tint TEXT NOT NULL) STRICT;
`

// schemaStarts records on each run and request the session it belongs to
// and the start of that session (session.Session.Run), when it is first
// recorded: what has the same session and a lower start is of a process
// that went, however often the helper restarted since. Rows from before
// have neither and count as start 0 of the session their conversation
// shows.
// It is the migration to version 11 (migrations).
const schemaStarts = `
ALTER TABLE run ADD COLUMN session TEXT NOT NULL DEFAULT '';
ALTER TABLE run ADD COLUMN start INTEGER NOT NULL DEFAULT 0;
ALTER TABLE request ADD COLUMN session TEXT NOT NULL DEFAULT '';
ALTER TABLE request ADD COLUMN start INTEGER NOT NULL DEFAULT 0;
`

// schemaVersionOf waits for locks but stays read-only: switching a newer
// file to WAL would already be an edit.
func (opts Options) schemaVersionOf(ctx context.Context, path string) (int, error) {
	db, err := sql.Open("sqlite", opts.databaseURI(path)+"&mode=ro")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var v int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

// migrate brings the file forward one version at a time. A file that
// already holds data is copied first, with SQLite's own VACUUM INTO and not
// a byte copy of a live file.
func (s *Store) migrate(ctx context.Context, from int) error {
	return s.migrateFile(ctx, from, true)
}

// migrateFile runs the migrations. A staged restore needs no copy first:
// the backup it came from is left as it was.
func (s *Store) migrateFile(ctx context.Context, from int, copyFirst bool) error {
	if copyFirst && from > 0 && from < latestVersion() {
		copyPath := filepath.Join(s.opts.Dir, dbName+".v"+strconv.Itoa(from)+".bak")
		if _, err := os.Stat(copyPath); err == nil {
			copyPath += "." + s.opts.Now().UTC().Format("20060102T150405")
		}
		if err := s.backupTo(ctx, copyPath); err != nil {
			return fmt.Errorf("copy before migration: %w", err)
		}
	}
	for v := from; v < latestVersion(); v++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return unavailable("migrate", err)
		}
		if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate to version %d: %w", v+1, err)
		}
		if v+1 == 7 {
			if err := migrateQuestionItems(ctx, tx); err != nil {
				tx.Rollback()
				return fmt.Errorf("migrate question items: %w", err)
			}
		}
		if migrations[v] == schemaMarks {
			if err := markExisting(ctx, tx); err != nil {
				tx.Rollback()
				return fmt.Errorf("give existing projects their marks: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `PRAGMA user_version=`+strconv.Itoa(v+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate to version %d: %w", v+1, err)
		}
		if err := tx.Commit(); err != nil {
			return unavailable("migrate", err)
		}
	}
	return nil
}

// SchemaVersion is the newest layout this helper writes.
func SchemaVersion() int { return latestVersion() }
