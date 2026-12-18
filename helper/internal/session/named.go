package session

import (
	"time"

	"github.com/gettogo/togo/helper/internal/agents"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/wire"
)

// optionNamed records whether a person gave the session its name ("1") or
// it took its agent's default ("0"). The default is the agent's display
// name, which a person may type as well, so the name alone cannot tell.
const optionNamed = "@togo_named"

func namedValue(given bool) string {
	if given {
		return "1"
	}
	return "0"
}

// withNamed sets sess.Named from its optionNamed value. A session started
// before the option was kept has none: its name counts as given unless it
// is the default its agent and command would have had.
func withNamed(sess Session, raw string) Session {
	switch raw {
	case "1":
		sess.Named = true
	case "0":
		sess.Named = false
	default:
		sess.Named = sess.Name != defaultName(sess.Agent, sess.Command)
	}
	return sess
}

// defaultName is the name Create gives a session of agent with argv when
// none is asked for.
func defaultName(agent string, argv []string) string {
	if agent == wire.AgentCustom {
		if len(argv) > 0 {
			return programDisplayName(argv[0])
		}
		return wire.AgentCustom
	}
	if a, ok := agents.Lookup(agent); ok {
		return a.Name
	}
	return ""
}

func managedSession(info tmux.SessionInfo) Session {
	created := info.Created.UTC()
	if t, err := time.Parse(time.RFC3339, info.CreatedTag); err == nil {
		created = t.UTC()
	}
	bib := info.Bib
	return Session{
		ID:              info.Name,
		Bib:             &bib,
		Name:            info.Title,
		Agent:           info.Agent,
		Cwd:             info.Path,
		CreatedAt:       created,
		Status:          status(info),
		AttachedClients: info.Attached,
		Managed:         true,
		Muted:           info.Muted,
		Run:             runOf(info.Run),
	}
}

func unmanagedSession(info tmux.SessionInfo) Session {
	return Session{
		ID:              unmanagedID(info.Name),
		Name:            info.Name,
		Agent:           "shell",
		Cwd:             info.Path,
		CreatedAt:       info.Created.UTC(),
		Status:          status(info),
		AttachedClients: info.Attached,
		Named:           true,
	}
}

func status(info tmux.SessionInfo) string {
	if info.Dead {
		return statusExited
	}
	return statusIdle
}
