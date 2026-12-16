package engine

import (
	"context"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/panelock"
)

// A source publishes the same question again, with the same body, while
// an answer reads it from the log: the log's item is never changed in
// place, so the read and the publish share nothing (run with -race).
func TestPublishingAndReadingAQuestionShareNothing(t *testing.T) {
	r := newMemoryRig(t, "call", "s_shareitem1")
	it := question(r.target, asked, false)
	r.publish(it)
	ctx, release, err := panelock.AcquireAnswers(context.Background(), r.id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 200 {
			r.publish(it)
		}
	}()
	go func() {
		defer wg.Done()
		for range 200 {
			if q, ok := r.e.QuestionAt(ctx, r.id, r.target); !ok || q.Print == "" {
				t.Error("no question read")
				return
			}
		}
	}()
	wg.Wait()
	if it.Question.Questions[0].Prompt != "Overwrite?" {
		t.Fatal("publishing changed the source's own item")
	}
}
