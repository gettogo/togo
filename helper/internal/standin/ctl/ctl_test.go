package ctl

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestTimeScaleDefaultsToRealTime(t *testing.T) {
	home := t.TempDir()
	if got := TimeScale(home); got != 1 {
		t.Fatalf("no file: %v", got)
	}
	for _, bad := range []string{"", "fast", "0", "-3", "NaN", "100000", "2\n3"} {
		os.WriteFile(scalePath(home), []byte(bad), 0o600)
		if got := TimeScale(home); got != 1 {
			t.Errorf("%q: %v, want 1", bad, got)
		}
	}
}

func TestTimeScaleRoundTrip(t *testing.T) {
	home := t.TempDir()
	if err := WriteTimeScale(home, 40); err != nil {
		t.Fatal(err)
	}
	if got := TimeScale(home); got != 40 {
		t.Errorf("got %v", got)
	}
	if err := WriteTimeScale(home, 0.5); err == nil {
		t.Error("a scale under 1 would slow a test down; want an error")
	}
	if err := WriteTimeScale(home, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scalePath(home)); !os.IsNotExist(err) {
		t.Error("a scale of 1 leaves no file")
	}
}

func TestSeedRequestIsTakenOnceAndAnswered(t *testing.T) {
	home := t.TempDir()
	if _, ok := TakeSeed(home, "s_abc"); ok {
		t.Fatal("a request from nowhere")
	}
	done := make(chan error, 1)
	go func() { done <- RequestSeed(t.Context(), home, "s_abc", 7) }()
	var seed Seed
	deadline := time.Now().Add(5 * time.Second)
	for {
		var ok bool
		if seed, ok = TakeSeed(home, "s_abc"); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the request never appeared")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if seed.Turns != 7 || seed.Story != nil {
		t.Errorf("seed = %+v", seed)
	}
	if _, ok := TakeSeed(home, "s_abc"); ok {
		t.Error("a request is taken once")
	}
	FinishSeed(home, "s_abc", nil)
	if err := <-done; err != nil {
		t.Errorf("RequestSeed: %v", err)
	}
}

// A story arrives word for word; one that says nothing is refused before
// any agent sees it.
func TestSeedStoryReachesTheAgent(t *testing.T) {
	home := t.TempDir()
	story := []Turn{
		{Prompt: "Why is it slow?", Reply: "It formats each row twice.", Tool: &Tool{Kind: "shell", Command: "go test ./...", Output: "ok"}},
		{Prompt: "Fix it.", Reply: "Done.", End: "stopped"},
	}
	done := make(chan error, 1)
	go func() { done <- RequestSeedTurns(t.Context(), home, "s_abc", story) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if seed, ok := TakeSeed(home, "s_abc"); ok {
			if seed.Turns != 2 || !reflect.DeepEqual(seed.Story, story) {
				t.Errorf("seed = %+v", seed)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the request never appeared")
		}
	}
	FinishSeed(home, "s_abc", nil)
	if err := <-done; err != nil {
		t.Error(err)
	}
	for _, bad := range [][]Turn{nil, {{Prompt: "a"}}, {{Reply: "b"}}, {{Prompt: "a", Reply: "b", Tool: &Tool{Kind: "dance"}}}, {{Prompt: "a", Reply: "b", End: "lost"}}} {
		if err := RequestSeedTurns(t.Context(), home, "s_abc", bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestSeedFailureReachesTheRequester(t *testing.T) {
	home := t.TempDir()
	done := make(chan error, 1)
	go func() { done <- RequestSeed(t.Context(), home, "s_abc", 3) }()
	for {
		if _, ok := TakeSeed(home, "s_abc"); ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	FinishSeed(home, "s_abc", os.ErrPermission)
	if err := <-done; err == nil {
		t.Error("want the agent's error")
	}
}

func TestSeedRequestGivesUpWhenNoAgentTakesIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := RequestSeed(ctx, t.TempDir(), "s_abc", 3); err == nil {
		t.Error("want an error")
	}
}

func TestSeedBounds(t *testing.T) {
	for _, n := range []int{0, -1, MaxSeedTurns + 1} {
		if err := RequestSeed(t.Context(), t.TempDir(), "s_abc", n); err == nil {
			t.Errorf("%d turns accepted", n)
		}
	}
	for _, id := range []string{"", "../x", "a/b", "-x"} {
		if err := RequestSeed(t.Context(), t.TempDir(), id, 3); err == nil {
			t.Errorf("session %q accepted", id)
		}
	}
}
