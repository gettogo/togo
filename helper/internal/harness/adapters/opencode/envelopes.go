package opencode

import "encoding/json"

type event struct {
	Type       string          `json:"type"`
	Properties json.RawMessage `json:"properties"`
	// A past message, read from the conversation (history1.go): its type
	// is historyMessage, and Data is {info, parts}.
	Conversation string          `json:"conversation"`
	Data         json.RawMessage `json:"data"`
}

type event2 struct {
	ID      string          `json:"id"`
	Created int64           `json:"created"`
	Type    string          `json:"type"`
	Data    json.RawMessage `json:"data"`
	// Conversation is the session a loaded past message belongs to
	// (history2.go).
	Conversation string `json:"conversation"`
	// Location is the folder the event happened in (needs2.go reads it).
	Location *location2 `json:"location"`
}

// ev2 is the union of the data fields the mapper reads.
type ev2 struct {
	SessionID   string          `json:"sessionID"`
	ParentID    string          `json:"parentID"`
	Title       string          `json:"title"`
	Agent       string          `json:"agent"`
	Model       *modelRef2      `json:"model"`
	MessageID   string          `json:"assistantMessageID"`
	Ordinal     int             `json:"ordinal"`
	Delta       string          `json:"delta"`
	Text        string          `json:"text"`
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Input       json.RawMessage `json:"input"`
	Content     []content2      `json:"content"`
	Metadata    json.RawMessage `json:"metadata"`
	Error       *error2         `json:"error"`
	InboxID     string          `json:"inboxID"`
	Item        *inboxItem2     `json:"item"`
	Reason      string          `json:"reason"`
	Attempt     int             `json:"attempt"`
	RequestID   string          `json:"requestID"`
	Reply       string          `json:"reply"`
	Action      string          `json:"action"`
	Save        []string        `json:"save"`
	Resources   []string        `json:"resources"`
	Source      *source2        `json:"source"`
	Form        *form2          `json:"form"`
	Answer      map[string]any  `json:"answer"`
	ContextUsed *int            `json:"contextUsed"`
	Tokens      json.RawMessage `json:"tokens"`
	Location    *location2      `json:"location"`
	Revert      *revert2        `json:"revert"`
	Info        *shell2         `json:"info"`
}

type location2 struct {
	Directory string `json:"directory"`
}

type modelRef2 struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Variant    string `json:"variant"`
}

type content2 struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type error2 struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

type inboxItem2 struct {
	Type    string `json:"type"`
	Payload struct {
		Text string `json:"text"`
	} `json:"payload"`
}

type source2 struct {
	Type      string `json:"type"`
	MessageID string `json:"messageID"`
	ID        string `json:"id"`
}
