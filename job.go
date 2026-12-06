package bridge

import "encoding/json"

// Job is one run of a job, as its handler gets it.
type Job struct {
	// ID is the job's id, made once by Dispatch and the same on every
	// delivery of that dispatch: a job whose effects must happen once can
	// check it before acting.
	ID string
	// Name is the name the job was defined with.
	Name string
	// Attempts is which try this is, from 1.
	Attempts int
	// Payload is the JSON value given to Dispatch.
	Payload json.RawMessage
}

// Decode reads the job's payload into v, as json.Unmarshal does.
func (j Job) Decode(v any) error {
	return json.Unmarshal(j.Payload, v)
}
