package standin

import (
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/standin/ctl"
)

// storyContent is the long turn STORY plays: reasoning, three tool steps and
// a reply with every kind of block a chat has to lay out. The project is
// invented. total is the time the turn takes at real speed.
func storyContent(total time.Duration) sessiongen.Story {
	return sessiongen.Story{
		Total:     total,
		Reasoning: storyReasoning,
		Tools: []sessiongen.StoryTool{
			{Kind: "read", Path: "internal/queue/worker.go", Output: storySource},
			{Kind: "shell", Command: "go test ./internal/queue/...", Output: storyTests},
			{Kind: "edit", Path: "internal/queue/worker.go", Old: storyOld, New: storyNew, Output: storyDiff},
		},
		Reply: storyReply,
	}
}

const storyReasoning = "The retry loop in the job queue waits a fixed second between attempts, so a burst of failures " +
	"sends every job back to the backend at the same moment. I should read the worker first and see where the delay " +
	"comes from, run the package tests to know they pass before I touch anything, and then replace the fixed wait " +
	"with a delay that grows with each attempt and carries a little random spread. The change should stay small."

const storySource = `package queue

import (
	"context"
	"errors"
	"math/rand"
	"time"
)

type Config struct {
	MaxAttempts int
	RetryBase   time.Duration
}

type Job struct {
	ID  string
	Run func(ctx context.Context) error
}

type Worker struct {
	cfg Config
	rnd *rand.Rand
}

func (w *Worker) run(ctx context.Context, j Job) error {
	var err error
	for attempt := 1; attempt <= w.cfg.MaxAttempts; attempt++ {
		if err = j.Run(ctx); err == nil {
			return nil
		}
		if attempt == w.cfg.MaxAttempts {
			break
		}
		time.Sleep(time.Second)
	}
	return errors.Join(errors.New("retries used up"), err)
}
`

const storyTests = `=== RUN   TestWorkerRunsAJob
--- PASS: TestWorkerRunsAJob (0.00s)
=== RUN   TestWorkerRetriesAFailingJob
--- PASS: TestWorkerRetriesAFailingJob (2.00s)
=== RUN   TestWorkerStopsAtTheLimit
--- PASS: TestWorkerStopsAtTheLimit (2.00s)
=== RUN   TestWorkerReportsTheLastError
--- PASS: TestWorkerReportsTheLastError (1.00s)
PASS
ok  	example.test/jobs/internal/queue	5.012s`

const storyOld = "\t\ttime.Sleep(time.Second)\n"

const storyNew = "\t\ttime.Sleep(retryDelay(w.cfg, attempt, w.rnd))\n"

const storyDiff = `--- a/internal/queue/worker.go
+++ b/internal/queue/worker.go
@@ -31,7 +31,20 @@ func (w *Worker) run(ctx context.Context, j Job) error {
 		if attempt == w.cfg.MaxAttempts {
 			break
 		}
-		time.Sleep(time.Second)
+		time.Sleep(retryDelay(w.cfg, attempt, w.rnd))
 	}
 	return errors.Join(errors.New("retries used up"), err)
 }
+
+const maxRetryDelay = 30 * time.Second
+
+// retryDelay is how long to wait after the given failed attempt
+// (counting from 1): base, doubled each time, capped, plus spread.
+func retryDelay(cfg Config, attempt int, rnd *rand.Rand) time.Duration {
+	d := cfg.RetryBase << (attempt - 1)
+	if d <= 0 || d > maxRetryDelay {
+		d = maxRetryDelay
+	}
+	spread := time.Duration(rnd.Int63n(int64(d)/4 + 1))
+	return d + spread
+}
`

var storyReply = strings.Join([]string{
	"I changed how the worker waits between retries. Before, every failed job slept for the same second, so a burst of failures came back to the backend together and kept it busy. Now the wait doubles with each attempt, stops growing at thirty seconds, and gets a random share of up to a quarter of itself added, so jobs that failed together no longer retry together.",
	"The edit is limited to one new function and the single line in run that calls it. The existing tests passed before the change, and none of them depended on the old fixed interval, so they should pass after it. A few things are worth knowing before you merge:",
	"- The base delay is one second and comes from Config.RetryBase, so a test can set it to a few milliseconds.\n- The cap of thirty seconds applies before the spread is added, so the longest wait is just under thirty-eight seconds.\n- The spread uses the worker's own random source, which keeps a run repeatable when that source is seeded.\n- After the last attempt the worker returns the final error at once and does not wait again.",
	"Here is the new function:",
	"```go\n" + strings.Join([]string{
		"const maxRetryDelay = 30 * time.Second",
		"",
		"// retryDelay is how long to wait after the given failed attempt",
		"// (counting from 1): base, doubled each time, capped, plus spread.",
		"func retryDelay(cfg Config, attempt int, rnd *rand.Rand) time.Duration {",
		"\td := cfg.RetryBase << (attempt - 1)",
		"\tif d <= 0 || d > maxRetryDelay {",
		"\t\td = maxRetryDelay",
		"\t}",
		"\tspread := time.Duration(rnd.Int63n(int64(d)/4 + 1))",
		"\treturn d + spread",
		"}",
	}, "\n") + "\n```",
	"For the default base, the waits come out like this:",
	strings.Join([]string{
		"| Retry | Base delay | Longest wait |",
		"| ----- | ---------- | ------------ |",
		"| 1 | 1s | 1.25s |",
		"| 2 | 2s | 2.5s |",
		"| 3 | 4s | 5s |",
		"| 4 | 8s | 10s |",
	}, "\n"),
	"I did not touch the tests. Run the package once more with the race detector, and tell me if you want the cap in Config too.",
}, "\n\n")

// A seeded earlier turn: the prompt, the agent's short reply and, for a few,
// one tool step.
type seedTemplate struct {
	prompt, reply string
	tool          *sessiongen.StoryTool
}

var seedModules = []string{"cache", "parser", "scheduler", "config loader", "metrics", "router", "session store", "exporter"}

var seedTemplates = []func(m string) seedTemplate{
	func(m string) seedTemplate {
		return seedTemplate{prompt: "Where does the " + m + " get its defaults?",
			reply: "The defaults are set in one place, the constructor of the " + m + ".\nEverything else reads them through that struct, so there is no second source.\nChanging a default means editing that constructor and its test."}
	},
	func(m string) seedTemplate {
		return seedTemplate{prompt: "Add a test for the " + m + " with an empty input.",
			reply: "Added a table test with an empty input and a nil input.\nBoth return the zero value and no error, which matches how callers use it.\nThe package tests pass."}
	},
	func(m string) seedTemplate {
		return seedTemplate{prompt: "Is the " + m + " safe to call from two goroutines?",
			reply: "Not as it stands: the " + m + " keeps a map that is written without a lock.\nA mutex around the two writers is enough, and reads can share a read lock.\nI can make that change if you want it."}
	},
	func(m string) seedTemplate {
		return seedTemplate{prompt: "Rename the helper in the " + m + " so it says what it does.",
			reply: "Renamed it to describe the result, not the steps, and updated its three callers.\nNo other package imports it.\nThe build and the tests are clean.\nThe old name is gone from the comments too.",
			tool:  &sessiongen.StoryTool{Kind: "shell", Command: "go build ./...", Output: "(no output)"}}
	},
	func(m string) seedTemplate {
		return seedTemplate{prompt: "Why is the " + m + " slow on large inputs?",
			reply: "It copies the whole input on every call, so the cost grows with the square of the size.\nPassing a slice and an offset removes the copy.\nA benchmark with ten thousand items went from 41 ms to 3 ms in my run.\nThe change is small and I can apply it next."}
	},
	func(m string) seedTemplate {
		return seedTemplate{prompt: "Log the failure in the " + m + " with the request id.",
			reply: "The failure is logged once, at the point it is handled, with the request id as a field.\nIt is not logged again by the caller."}
	},
	func(m string) seedTemplate {
		return seedTemplate{prompt: "What does the " + m + " do when its file is missing?",
			reply: "It returns a typed error that names the path, and the caller falls back to defaults.\nThat path has a test.\nThe message does not include the file's contents.",
			tool: &sessiongen.StoryTool{Kind: "read", Path: "internal/" + strings.ReplaceAll(m, " ", "") + "/load.go",
				Output: "func load(path string) (Settings, error) {\n\tb, err := os.ReadFile(path)\n\tif errors.Is(err, fs.ErrNotExist) {\n\t\treturn Settings{}, &MissingError{Path: path}\n\t}\n\tif err != nil {\n\t\treturn Settings{}, err\n\t}\n\treturn parse(b)\n}"}}
	},
	func(m string) seedTemplate {
		return seedTemplate{prompt: "Document the " + m + " in the readme.",
			reply: "Added a short section: what the " + m + " is for, how to configure it, and one example.\nThe example is the same one the test uses, so it stays correct.\nI left the rest of the readme as it was."}
	},
}

// seedContent is n finished earlier turns, the same ones in the same order
// every time, so a longer seed starts with a shorter one.
func seedContent(n int) []sessiongen.SeedTurn {
	out := make([]sessiongen.SeedTurn, n)
	for i := range out {
		t := seedTemplates[i%len(seedTemplates)](seedModules[(3*i+i/len(seedTemplates))%len(seedModules)])
		out[i] = sessiongen.SeedTurn{Prompt: t.prompt, Reply: t.reply, Tool: t.tool}
	}
	return out
}

// seedTurns are the turns a request asks for: its own story, or the stock.
func seedTurns(s ctl.Seed) []sessiongen.SeedTurn {
	if len(s.Story) == 0 {
		return seedContent(s.Turns)
	}
	out := make([]sessiongen.SeedTurn, len(s.Story))
	for i, t := range s.Story {
		out[i] = sessiongen.SeedTurn{Prompt: t.Prompt, Reply: t.Reply, End: t.End}
		if c := t.Tool; c != nil {
			out[i].Tool = &sessiongen.StoryTool{Kind: c.Kind, Path: c.Path, Command: c.Command, Old: c.Old, New: c.New, Output: c.Output}
		}
	}
	return out
}

// SeedPrompts are the prompts of the first n seeded turns, for a test that
// checks the history the agent was given.
func SeedPrompts(n int) []string {
	var out []string
	for _, t := range seedContent(n) {
		out = append(out, t.Prompt)
	}
	return out
}
