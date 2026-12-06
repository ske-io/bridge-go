package bridgelaravel

import (
	"encoding/json"
	"strconv"
)

// The queue route's request and answer, as the platform's entry process
// sends and reads them: the same contract as the bridge's own queue route.
//
//	{"source":"sqs","records":[{"message_id":"…","body":"…","queue":"…","attempts":1}],
//	 "options":{"timeout":60,"tries":3,"backoff":5,"deadline_ms":1800000000000}}
//
// Fields are read leniently: a value of the wrong type counts as unset
// rather than failing the batch. Of the options only timeout and
// deadline_ms are used: the framework's worker takes tries and backoff from
// each job's own options, as queue:work does.

// maxBatchBytes bounds a queue request's body: ten messages (the most one
// SQS delivery holds) of 1 MiB each, with room for JSON escaping.
const maxBatchBytes = 16 << 20

// outcome is what the platform does with one delivered message:
//
//   - deleted: the job is done, or was deleted; acknowledge the message.
//   - released: deliver it again after ReleaseDelay seconds. KeepsTries
//     (with no delay) says the job never ran: its batch ran out of time.
//   - failed: the job failed for good, and the framework ran its Failed
//     hooks. DeadLetter is set when the application keeps no failed_jobs
//     record, so the platform keeps the message instead.
type outcome struct {
	MessageID    string  `json:"message_id"`
	Deleted      bool    `json:"deleted"`
	Released     bool    `json:"released"`
	ReleaseDelay *int    `json:"release_delay"`
	Failed       bool    `json:"failed"`
	DeadLetter   bool    `json:"dead_letter"`
	Attempts     int     `json:"attempts"`
	Error        *string `json:"error"`
	KeepsTries   bool    `json:"keeps_tries,omitempty"`
}

type queueAnswer struct {
	Processed int       `json:"processed"`
	Outcomes  []outcome `json:"outcomes"`
}

func deleted(id string, attempts int) outcome {
	return outcome{MessageID: id, Deleted: true, Attempts: attempts}
}

func released(id string, attempts, delay int) outcome {
	return outcome{MessageID: id, Released: true, ReleaseDelay: &delay, Attempts: attempts}
}

func releasedForTime(id string, attempts int, reason string) outcome {
	return outcome{MessageID: id, Released: true, Attempts: attempts, Error: &reason, KeepsTries: true}
}

func failed(id string, attempts int, reason string, deadLetter bool) outcome {
	return outcome{MessageID: id, Failed: true, DeadLetter: deadLetter, Attempts: attempts, Error: &reason}
}

// positiveInt reads a JSON whole number above zero, or def.
func positiveInt(raw json.RawMessage, def int) int {
	var n json.Number
	if len(raw) == 0 || raw[0] == '"' || json.Unmarshal(raw, &n) != nil {
		return def
	}
	i, err := strconv.ParseInt(n.String(), 10, 64)
	if err != nil {
		f, ferr := n.Float64()
		if ferr != nil || f != float64(int64(f)) {
			return def
		}
		i = int64(f)
	}
	if i <= 0 {
		return def
	}
	return int(i)
}

// jsonString is a JSON string's value, or "" for any other value.
func jsonString(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}
