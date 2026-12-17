package session_test

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
)

// A name a person gave is told from the default by where it was given, not
// by its text: "Shell" typed as the name of a shell session is still given.
func TestNamedIsWhereTheNameWasGiven(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	plain := mustCreate(t, s, session.CreateOpts{})
	typed := mustCreate(t, s, session.CreateOpts{Name: "Shell"})
	other := mustCreate(t, s, session.CreateOpts{Name: "parser fix"})
	for _, c := range []struct {
		id   string
		want bool
	}{{plain.ID, false}, {typed.ID, true}, {other.ID, true}} {
		got, err := s.Resolve(ctx, c.id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Named != c.want {
			t.Errorf("%s %q: Named = %v, want %v", c.id, got.Name, got.Named, c.want)
		}
	}
	renamed, err := s.Rename(ctx, plain.ID, "Shell")
	if err != nil {
		t.Fatal(err)
	}
	if !renamed.Named {
		t.Fatal("a renamed session is not named, though a person named it")
	}
	all, err := s.Manifest.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if e.Named == nil || !*e.Named {
			t.Errorf("record of %s: Named = %v, want true", e.ID, e.Named)
		}
	}
}

// A session started before the option was kept has none: its name counts
// as given unless it is its agent's default.
func TestNamedForOlderSessions(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	plain := mustCreate(t, s, session.CreateOpts{})
	typed := mustCreate(t, s, session.CreateOpts{Name: "api"})
	for _, id := range []string{plain.ID, typed.ID} {
		if err := s.Tmux.UnsetOption(ctx, id, "@togo_named"); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Resolve(ctx, plain.ID); got.Named {
		t.Errorf("older default %q counts as given", got.Name)
	}
	if got, _ := s.Resolve(ctx, typed.ID); !got.Named {
		t.Errorf("older given %q counts as default", got.Name)
	}
}

func TestRestoreKeepsNamed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newService(t)
	plain := mustCreate(t, s, session.CreateOpts{})
	typed := mustCreate(t, s, session.CreateOpts{Name: "Shell"})
	killServer(t, s)
	for _, c := range []struct {
		id   string
		want bool
	}{{plain.ID, false}, {typed.ID, true}} {
		got, err := s.Restore(context.Background(), c.id, false)
		if err != nil {
			t.Fatal(err)
		}
		if got, err = s.Resolve(context.Background(), got.ID); err != nil {
			t.Fatal(err)
		}
		if got.Named != c.want {
			t.Errorf("restored %q: Named = %v, want %v", got.Name, got.Named, c.want)
		}
	}
}
