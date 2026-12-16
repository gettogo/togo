package store

// Words for a person when a conversation does not offer an action.
const (
	notOfferedEnded   = "the agent has ended"
	notOfferedOffline = "the agent is not in its terminal now"
	notOfferedUnknown = "the agent has not been seen yet"
)

// notOffered says why the conversation does not offer the action now, in
// words a person can read, or "" when it does. Only what its source
// declared is offered, and nothing while the agent is not online.
func (tx *wtx) notOffered(conversation, action string) (string, error) {
	var availability, offered string
	if err := tx.row(`SELECT availability, offered FROM conversation WHERE id = ?`, conversation).Scan(&availability, &offered); err != nil {
		return "", err
	}
	switch availability {
	case "online":
	case "ended":
		return notOfferedEnded, nil
	case "offline":
		return notOfferedOffline, nil
	default:
		return notOfferedUnknown, nil
	}
	o, ok := decodeOffers(offered)[action]
	switch {
	case !ok:
		return "nothing has said this agent can " + action + " from here", nil
	case o.Available:
		return "", nil
	case o.Reason != "":
		return o.Reason, nil
	}
	return "this agent cannot " + action + " from here", nil
}

// refuseUnoffered stores a refusal when the action is not offered and
// reports whether it did.
func (tx *wtx) refuseUnoffered(c *command, action string) (bool, error) {
	why, err := tx.notOffered(c.Conversation, action)
	if err != nil || why == "" {
		return false, err
	}
	return true, tx.refuse(c, why, "")
}

// promptAction is the action a prompt in this mode asks for.
func promptAction(mode string) string {
	if mode == "now" {
		return "send"
	}
	return "queue"
}
