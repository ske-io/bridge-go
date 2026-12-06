package bridge

import (
	"encoding/json"
	"errors"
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

// isUUID reports whether s is a UUID in its canonical text form, any
// version, either case.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}
	return true
}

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
	if err := json.Unmarshal(fields["id"], &m.ID); err != nil || !isUUID(m.ID) {
		return message{}, errors.New(`"id" is not a UUID`)
	}
	return m, nil
}
