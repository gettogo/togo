package preview

// The stories are the demo's script: a test may assert their shape, but
// their words are hand-written prose, not generator output, and mixing
// them into code-generation templates would quietly undo that. These
// checks pin the table itself: the count, the agents, the projects, the
// four states, the spread in time, and the fact that stories.go composes
// its prose from no code at all.

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestStoriesTable(t *testing.T) {
	if len(Stories) != 20 {
		t.Errorf("the plan is twenty jobs, got %d stories", len(Stories))
	}
	if len(DefaultJobs()) != len(Stories) {
		t.Errorf("jobs and stories drifted apart: %d jobs, %d stories", len(DefaultJobs()), len(Stories))
	}
	for i := range Stories {
		if DefaultJobs()[i].Agent != Stories[i].Agent || DefaultJobs()[i].Project != Stories[i].Project {
			t.Errorf("job %d no longer mirrors its story", i)
		}
	}
	seen := map[string]int{}
	titles := map[string]bool{}
	for i, st := range Stories {
		seen[st.Agent]++
		known := false
		for _, p := range ProjectNames {
			if st.Project == p {
				known = true
			}
		}
		if !known {
			t.Errorf("story %d sits on unknown project %q", i, st.Project)
		}
		if st.Title == "" || titles[st.Title] {
			t.Errorf("story %d: title %q empty or duplicated", i, st.Title)
		}
		titles[st.Title] = true
		if st.Began < 1 || st.Began > 4400 {
			t.Errorf("story %d began %d minutes back: outside the minutes-to-days spread", i, st.Began)
		}
		if !validSpecial(st.Special) {
			t.Errorf("story %d: unknown special %q", i, st.Special)
		}
		if st.Special == "" && (len(st.Turns) == 0 || st.Turns[len(st.Turns)-1].Reply == "") {
			t.Errorf("story %d: a plain conversation must end with a reply", i)
		}
		if len(st.Turns) > 0 && st.Turns[0].Prompt == "" {
			t.Errorf("story %d: first turn has no prompt", i)
		}
	}
	for _, want := range []string{"pi", "omp", "opencode"} {
		if seen[want] < 5 {
			t.Errorf("agent %s carries %d rows; the world needs at least five", want, seen[want])
		}
	}
	for _, special := range []string{"question", "long", "failed", "stopped"} {
		n := 0
		for _, st := range Stories {
			if st.Special == special {
				n++
			}
		}
		if n != 1 {
			t.Errorf("state %q appears %d times; the board asks for exactly one", special, n)
		}
	}
	if len(Passages) < 8 {
		t.Errorf("the long row's passages: %d pairs, too few to read as a long history", len(Passages))
	}
}

// TestStoryTextIsHandWritten fails if stories.go ever builds its prose
// in code - a Sprintf, a Join, a strings package: literal text only.
func TestStoryTextIsHandWritten(t *testing.T) {
	raw, err := os.ReadFile("stories.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, banned := range []string{"fmt.Sprintf", "strings.Join", "strings.Repeat", "strings.Title", "gen.", "Text("} {
		if strings.Contains(src, banned) {
			t.Errorf("stories.go composes prose with %s; the texts must be literal", banned)
		}
	}
	calls := regexp.MustCompile(`: *[]?\w*(SeedTurn|JobStory)\{[^}]*\b\w+\(`)
	if calls.MatchString(src) {
		t.Error("a story field is filled by a function call, not a literal")
	}
}
