package codex

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The request usually names the waiting item without repeating its input.
// A tool subject has already lost the shell wrapper and may be clipped.
// Keep the masked, bounded target only while this exact call is live.
type permissionTarget struct {
	thread, turn, method string
	value                *wire.Inspection
	commandHash          [sha256.Size]byte
}

func (a *AppServer) trackTarget(p itemParams, params json.RawMessage, final bool) {
	delete(a.targets, p.Item.ID)
	if final || p.ThreadID == "" || p.TurnID == "" {
		return
	}
	var target *wire.Inspection
	switch p.Item.Type {
	case "commandExecution":
		target = inspection.New(wire.SubjectCommand, p.Item.Command, wire.SourceHook)
	case "fileChange":
		var raw struct {
			Item struct {
				Changes json.RawMessage `json:"changes"`
			} `json:"item"`
		}
		if len(p.Item.Changes) > 0 && json.Unmarshal(params, &raw) == nil {
			target = structuredTarget(raw.Item.Changes)
		}
	}
	if target == nil {
		return
	}
	if a.targets == nil {
		a.targets = make(map[string]permissionTarget)
	}
	a.targets[p.Item.ID] = permissionTarget{
		thread: p.ThreadID, turn: p.TurnID, method: "item/" + p.Item.Type + "/requestApproval", value: target,
		commandHash: sha256.Sum256([]byte(p.Item.Command)),
	}
}

func (a *AppServer) clearTargets(thread, turn string) {
	for id, t := range a.targets {
		if t.thread == thread && t.turn == turn {
			delete(a.targets, id)
		}
	}
}

func (a *AppServer) targetFor(thread, turn, id, method string, params json.RawMessage) *wire.Inspection {
	t, ok := a.targets[id]
	if !ok || t.thread != thread || t.turn != turn || t.method != method {
		return nil
	}
	var extra struct {
		Command                                       *string
		GrantRoot                                     *string
		AdditionalPermissions, NetworkApprovalContext any
	}
	if json.Unmarshal(params, &extra) != nil || extra.GrantRoot != nil || extra.AdditionalPermissions != nil || extra.NetworkApprovalContext != nil ||
		extra.Command != nil && (t.value.Kind != wire.SubjectCommand || sha256.Sum256([]byte(*extra.Command)) != t.commandHash) {
		return nil
	}
	return t.value
}

// A sandbox decision grants the complete profile, including fields this
// version does not know. Do not substitute the list of known permissions.
func profileInspection(params json.RawMessage) *wire.Inspection {
	var p struct{ Permissions json.RawMessage }
	if json.Unmarshal(params, &p) != nil {
		return nil
	}
	return structuredTarget(p.Permissions)
}

func structuredTarget(raw json.RawMessage) *wire.Inspection {
	safe := string(redact.JSON(raw))
	if safe == "" || safe == "null" {
		return nil
	}
	return inspection.New(wire.SubjectText, safe, wire.SourceHook)
}
