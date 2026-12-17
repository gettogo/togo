package store

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Write the v6 columns and the exact old intent bytes. Deriving the hash
// from today's Answer would hide a change in how old retries are compared.
func seedTypedAnswerV6(t *testing.T, opts Options) {
	t.Helper()
	all := migrations
	migrations = all[:6]
	defer func() { migrations = all }()
	old := must[*Store](t)(Open(ctx, opts))
	defer old.Close()
	const intent = `{"Principal":"phone","Op":"answer","Intent":{"ConversationID":"c1","Generation":"g1","RunID":"r","RequestID":"q","RequestRev":"1","ChoiceID":"other","Text":"v6 typed reply "}}`
	hash := sha256.Sum256([]byte(intent))
	echo := harness.Item{ID: "q1", Seq: 1, TurnID: "u1", Kind: harness.KindQuestion, At: time1,
		Question: &harness.QuestionBody{
			Questions: []harness.Question{{ID: "name", Prompt: "Name?", AllowText: true, Options: []harness.Choice{}},
				{ID: "where", Prompt: "Where?", Multi: true, AllowText: true, Options: []harness.Choice{{ID: "home", Label: "Home"}}}},
			Answered: map[string][]string{"name": {"v6 typed reply "}, "where": {"home", "v6 typed reply "}},
		}}
	item := must[[]byte](t)(json.Marshal(echo))
	_, err := old.db.Exec(`
		INSERT INTO conversation(id,project,title,agent,route,generation,availability,active_run,latest_message,next_position,updated_at,rev)
			VALUES('c1','p','Project','pi','terminal','g1','online','r','m',3,1000,1);
		INSERT INTO draft(conversation,text,rev) VALUES('c1','',1);
		INSERT INTO run(id,conversation,native,generation,phase,started_at,rev)
			VALUES('r','c1','u1','g1','waiting',1000,1);
		INSERT INTO request(id,conversation,generation,run,native,question,action,choices,state,mode,command,rev)
			VALUES('q','c1','g1','r','q1','Name?','{"kind":"question","target":"shop"}',
				'[{"id":"other","label":"Other","acceptsText":true}]','claimed','live','k',2);
		INSERT INTO message(id,conversation,position,author,body,state,at,rev)
			VALUES('plain','c1',1,'agent','Choose a name','complete',1000,1);`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`INSERT INTO message(id,conversation,position,author,item,request,state,run,source_key,at,rev)
		VALUES('m','c1',2,'agent',?,'q','complete','r','q1',1000,1)`, string(item)); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`INSERT INTO command(id,principal,op,intent,state,conversation,generation,run,request,rev)
		VALUES('k','phone','answer',?,'accepted','c1','g1','r','q',1)`, hex.EncodeToString(hash[:])); err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`INSERT INTO effect(id,command,conversation,generation,run,request,kind,payload,state,seq,incarnation,rev)
		VALUES('e','k','c1','g1','r','q','answer','{"text":"v6 typed reply ","requestNative":"q1","choiceId":"other"}',
			'claimed',1,?,2)`, old.incarnation); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateTypedAnswerFromV6(t *testing.T) {
	opts, _ := testOptions(t.TempDir())
	seedTypedAnswerV6(t, opts)
	s := must[*Store](t)(Open(ctx, opts))
	defer s.Close()
	if v := must[int](t)(opts.schemaVersionOf(ctx, filepath.Join(opts.Dir, dbName+".v6.bak"))); v != 6 {
		t.Fatalf("pre-migration copy is version %d", v)
	}

	// Check the stored columns, even if readers also redact their output.
	var raw, transcript, plain string
	var removed bool
	if err := s.read.QueryRow(`SELECT payload, json_type(payload,'$.text') IS NULL FROM effect WHERE id='e'`).Scan(&raw, &removed); err != nil {
		t.Fatal(err)
	}
	p := must[payload](t)(decodePayload(raw))
	if !removed || !p.Typed || p.ChoiceID != "other" || p.RequestNative != "q1" || strings.Contains(raw, "v6 typed reply") {
		t.Fatal("the migrated effect must keep the typed marker and choice without the input")
	}
	if err := s.read.QueryRow(`SELECT item FROM message WHERE id='m'`).Scan(&transcript); err != nil {
		t.Fatal(err)
	}
	var item harness.Item
	if err := json.Unmarshal([]byte(transcript), &item); err != nil || item.Question == nil ||
		len(item.Question.Questions) != 2 || item.Question.Questions[0].Prompt != "Name?" ||
		strings.Contains(transcript, "v6 typed reply") {
		t.Fatal("the migrated transcript must keep the question without its typed answer")
	}
	if values := item.Question.Answered["name"]; values == nil || len(values) != 0 {
		t.Fatal("the closed field must retain only its empty answer marker")
	}
	if got := item.Question.Answered["where"]; len(got) != 1 || got[0] != "home" || strings.Join(item.Question.AnsweredInWords, ",") != "name,where" {
		t.Fatal("lost selected option or omitted text marker")
	}
	if err := s.read.QueryRow(`SELECT body FROM message WHERE id='plain'`).Scan(&plain); err != nil || plain != "Choose a name" {
		t.Fatal("migration changed an unrelated message")
	}

	recovered(t, s)
	wantReceipt(t, s, "k", "uncertain", "delivery_unknown")
	in := Answer{ConversationID: "c1", Generation: "g1", RunID: "r", RequestID: "q",
		RequestRev: "1", ChoiceID: "other", Text: "v6 typed reply "}
	original := must[Receipt](t)(s.ReadReceipt(ctx, "k"))
	replay, work, err := s.Admit(ctx, "phone", "k", in, Admission{})
	if err != nil || replay != original || work.EffectID != "" || work.Text != "" {
		t.Fatalf("legacy replay did not return only the original receipt: %v", err)
	}
	in.Text = "v6 typed reply"
	if _, err := s.Accept(ctx, "phone", "k", in); !errors.Is(err, ErrCommandReused) {
		t.Fatalf("changed legacy reply: %v", err)
	}

	// "Other" alone does not identify the words typed alongside it.
	newFeed(s, "c1").read(t, 10, closure("answered", "answered", "other"))
	wantReceipt(t, s, "k", "settled", "closed_unknown")
}

func TestDamagedQuestionDoesNotBlockMigration(t *testing.T) {
	opts, _ := testOptions(t.TempDir())
	seedTypedAnswerV6(t, opts)
	db := must[*sql.DB](t)(sql.Open("sqlite", fileURI(filepath.Join(opts.Dir, dbName))))
	_, err := db.Exec(`INSERT INTO message(id,conversation,position,author,item,state,at,rev)
		VALUES('broken','c1',3,'agent','{"question":{"answered":"omit-this","questions":[{"prompt":"Keep?"}]}}','complete',1010,1),
		('unreadable','c1',4,'agent','{broken omit-this','complete',1020,1)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(old)
	s := must[*Store](t)(Open(ctx, opts))
	defer s.Close()
	var broken, unreadable string
	if err := s.read.QueryRow(`SELECT item,(SELECT item FROM message WHERE id='unreadable') FROM message WHERE id='broken'`).Scan(&broken, &unreadable); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(broken, "Keep?") || strings.Contains(broken, "omit-this") || unreadable != "" {
		t.Fatal("damaged row leaked input or lost recoverable prompt")
	}
	if !strings.Contains(log.String(), "count=2") || strings.Contains(log.String(), "omit-this") {
		t.Fatal("expected a count with no item text")
	}
	readAll(t, s, SnapshotRequest{})
}
