package approval

import (
	"context"
	"os"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// OpenCode's question dialog found on screen offers nothing to press, so
// no answer types a key. Kept over a restart, its request knows again
// which dialog it is once the watcher has read the screen.
func TestQuestionDialogTakesNoKeyAndIsKnownAfterARestart(t *testing.T) {
	b, err := os.ReadFile("../detect/testdata/opencode/v2/question-region.txt")
	if err != nil {
		t.Fatal(err)
	}
	const id = "s_aaaaaaaaaa"
	path := keptPath(t)
	f := &fakeTmux{screen: string(b)}
	p, ok := detect.Detect(f.screen)
	if !ok || p.Form == nil {
		t.Fatal("the capture is not read as the question dialog")
	}
	st := kept(t, Config{Tmux: f, Pub: &fakePub{}, Path: path})
	st.PromptSeen(context.Background(), id, p)
	before := st.Pending(id)[0]
	st.Flush()

	st = kept(t, Config{Tmux: f, Pub: &fakePub{}, Path: path})
	st.PromptSeen(context.Background(), id, p)
	after := st.Pending(id)
	if len(after) != 1 || after[0].RequestID != before.RequestID || after[0].Form == nil || after[0].Form.Question != "Which region?" {
		t.Fatalf("after the restart: %+v", after)
	}
	if err := st.Answer(context.Background(), before.RequestID, "option:2", wire.ByPhone); err == nil || len(f.sent) != 0 {
		t.Fatalf("answer %v, keys %v", err, f.sent)
	}
}
