package terminal

// maxPrompts bounds the turns whose first prompt is kept.
const maxPrompts = 32

// notePrompt keeps the first prompt given turn: an agent can give later
// prompts the id of the turn that runs (OpenCode 2 does for a prompt
// queued behind it), and those never take its place.
func (c *conv) notePrompt(turn, id string) {
	if _, ok := c.prompts[turn]; ok {
		return
	}
	if c.prompts == nil {
		c.prompts = map[string]string{}
	}
	c.prompts[turn] = id
	c.promptOrder = append(c.promptOrder, turn)
	if len(c.promptOrder) > maxPrompts {
		delete(c.prompts, c.promptOrder[0])
		c.promptOrder = c.promptOrder[1:]
	}
	if c.last.Native == turn && c.last.Prompt == "" {
		c.last.Prompt = id
	}
}
