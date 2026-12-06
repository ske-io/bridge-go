package bridge

import (
	"encoding/json"
	"errors"
	"regexp"
)

// message is the body of one queued job, UTF-8 JSON:
//
//	{"job":"send-welcome-mail","payload":{...},"id":"<uuid>"}
//
// job is the name the handler was defined with, payload the JSON value
// given to Dispatch, and id a UUID made once by Dispatch and kept on every
// delivery of the message.
type message struct {
	Job     string          `json:"job"`
	Payload json.RawMessage `json:"payload"`
	ID      string          `json:"id"`
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// decodeMessage reads the message a delivered body holds, or says why it
// holds none.
func decodeMessage(body json.RawMessage) (message, error) {
	var text string
	if err := json.Unmarshal(body, &text); err != nil {
		return message{}, errors.New("the body is not text")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &fields); err != nil {
		return message{}, errors.New("the body is not a JSON object")
	}
	var m message
	if err := json.Unmarshal(fields["job"], &m.Job); err != nil || m.Job == "" {
		return message{}, errors.New(`"job" is not a job name`)
	}
	payload, ok := fields["payload"]
	if !ok {
		return message{}, errors.New(`"payload" is missing`)
	}
	m.Payload = payload
	if err := json.Unmarshal(fields["id"], &m.ID); err != nil || !uuidPattern.MatchString(m.ID) {
		return message{}, errors.New(`"id" is not a UUID`)
	}
	return m, nil
}
