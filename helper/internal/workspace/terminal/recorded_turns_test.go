package terminal

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/claude"
	"github.com/gettogo/togo/helper/internal/harness/adapters/opencode"
	"github.com/gettogo/togo/helper/internal/harness/adapters/pi"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
)

// recording is one recorded session of an agent the workspace sends to
// (dispatch.Serves): Pi, Claude Code and OpenCode 2.
type recording struct {
	agent, mapper, source, path string
	sse                         bool
}

func recordings(t *testing.T) []recording {
	adapters := "../../harness/adapters/"
	var out []recording
	add := func(agent, mapper, source, glob string, sse bool) {
		paths, err := filepath.Glob(adapters + glob)
		if err != nil || len(paths) == 0 {
			t.Fatalf("no recordings for %s at %s", agent, glob)
		}
		for _, p := range paths {
			out = append(out, recording{agent, mapper, source, p, sse})
		}
	}
	add("pi", pi.MapperSession, "", "pisession/testdata/*.jsonl", false)
	add("claude", claude.MapperTranscript, "transcript", "claude/testdata/transcript-*.jsonl", false)
	add("claude", claude.MapperTranscript, "transcript", "claude/testdata/subagent-real.jsonl", false)
	add("opencode2", opencode.MapperEvents2, "events", "opencode/testdata/v2/*.sse", true)
	return out
}

// batches maps a recording record by record, as the engine publishes it.
func (r recording) batches(t *testing.T) [][]harness.Item {
	f, err := os.Open(r.path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var raws []json.RawMessage
	if r.sse {
		p := httpsrc.NewParser(f)
		for {
			ev, err := p.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			raws = append(raws, httpsrc.Scrub(json.RawMessage(ev.Data)))
		}
	} else {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<22)
		for sc.Scan() {
			raws = append(raws, json.RawMessage(slices.Clone(sc.Bytes())))
		}
	}
	factory, ok := harness.LookupMapper(r.mapper)
	if !ok {
		t.Fatalf("no mapper %s", r.mapper)
	}
	m := factory(harness.Env{SessionID: "s_recorded0", Cwd: "/Users/user/proj", Vars: map[string]string{}})
	var out [][]harness.Item
	for i, raw := range raws {
		items, _ := m.Map(harness.Record{Source: r.source, At: time.Unix(int64(i), 0), Data: raw})
		out = append(out, items)
	}
	return out
}

// Every recorded turn a prompt began is counted with that prompt, the
// first one of its turn, as soon as both are known: whether the two come
// in one batch or apart, and in either order. A later prompt given the
// same turn never takes its place.
func TestRecordedTurnsAreCountedWithTheirPrompt(t *testing.T) {
	type tally struct{ turns, prompted, unprompted, noTurnID int }
	seen := map[string]*tally{}
	for _, r := range recordings(t) {
		batches := r.batches(t)
		k := seen[r.agent]
		if k == nil {
			k = &tally{}
			seen[r.agent] = k
		}
		// The first top-level prompt of each turn, in the record's order.
		first := map[string]string{}
		turns := map[string]bool{}
		for _, b := range batches {
			for _, it := range b {
				if it.Parent != "" {
					continue
				}
				switch {
				case it.Kind == harness.KindUser && it.TurnID == "":
					k.noTurnID++
				case it.Kind == harness.KindUser && first[it.TurnID] == "":
					first[it.TurnID] = it.ID
				case it.Kind == harness.KindTurn && !turns[cmpOr(it.TurnID, it.ID)]:
					turns[cmpOr(it.TurnID, it.ID)] = true
					k.turns++
				}
			}
		}
		for turn := range turns {
			if first[turn] != "" {
				k.prompted++
			} else {
				k.unprompted++
				t.Logf("%s %s: turn %s has no prompt", r.agent, filepath.Base(r.path), turn)
			}
		}
		for _, mode := range []string{"per record", "per item", "per item, reversed"} {
			var split [][]harness.Item
			for _, b := range batches {
				switch mode {
				case "per record":
					split = append(split, b)
				default:
					items := slices.Clone(b)
					if mode == "per item, reversed" {
						slices.Reverse(items)
					}
					for _, it := range items {
						split = append(split, []harness.Item{it})
					}
				}
			}
			c := newConv("c", "s", r.agent, "feed")
			known := map[string]bool{}
			for n, b := range split {
				c.apply(engine.Published{Mapped: true, Items: b}, nil, 1000, func(string, ...any) {})
				for _, it := range b {
					if it.Parent == "" && it.Kind == harness.KindUser {
						known[it.ID] = true
					}
				}
				last := (&Terminal{}).bindingOf(c).LastTurn
				want := first[last.Native]
				if last.Native == "" || want == "" || !known[want] {
					continue
				}
				if last.Prompt != want {
					t.Fatalf("%s %s, %s, batch %d: turn %s counted with prompt %q, want %q",
						r.agent, filepath.Base(r.path), mode, n, last.Native, last.Prompt, want)
				}
			}
		}
	}
	for _, agent := range []string{"pi", "claude", "opencode2"} {
		k := seen[agent]
		t.Logf("%s: %d turns, %d began by a prompt, %d without one; %d prompts without a turn id",
			agent, k.turns, k.prompted, k.unprompted, k.noTurnID)
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
