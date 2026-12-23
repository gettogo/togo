package approval

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Words go into no approval dialog whose empty field, its own row and
// cursor, and how words look in it were not all recorded (screenwords.go).
// Goose's line field as recorded, and a sign-in's secret, get no key.
func TestNoWordsIntoAnUnrecordedField(t *testing.T) {
	for _, screen := range []string{recordedScreen(t, "goose/real-elicit-text"),
		"Please visit the following URL to authorize the application:\n" +
			"https://accounts.google.com/o/oauth2/v2/auth?redirect_uri=https%3A%2F%2Fcodeassist.google.com%2Fauthcode&client_id=x\n" +
			"Enter the authorization code: \n"} {
		tm := &typedTmux{screen: screen}
		p, ok := detect.Detect(screen)
		if !ok {
			t.Fatal("not detected")
		}
		st := New(Config{Tmux: tm, Pub: &fakePub{}})
		st.PromptSeen(context.Background(), typedSession, p)
		a := st.Pending(typedSession)[0]
		if err := st.Answer(context.Background(), a.RequestID, "text:example", wire.ByPhone); err == nil {
			t.Fatal("answered")
		}
		wantKeys(t, tm.keys())
		if len(st.Pending(typedSession)) != 1 {
			t.Fatal("the request closed")
		}
	}
}
