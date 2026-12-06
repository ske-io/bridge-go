package bridge

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

// maxBatchBytes bounds a queue request's body: a batch of 10 messages (the
// most one SQS delivery holds) of 1 MiB each (SQS's largest message), with
// room for the JSON escaping of their bodies and the batch's envelope. A
// larger body is refused with 413, and the platform delivers the batch again.
const maxBatchBytes = 16 << 20

// queueRequest is what the platform posts to the queue route:
//
//	{"source":"sqs","records":[{"message_id":"…","body":"…","attempts":1}],
//	 "options":{"timeout":60,"tries":3,"backoff":5,"deadline_ms":1800000000000}}
//
// Fields are read leniently, as raw JSON: a value of the wrong type counts
// as unset rather than failing the whole batch.
type queueRequest struct {
	Records []json.RawMessage `json:"records"`
	Options json.RawMessage   `json:"options"`
}

// queueAnswer is the answer: one outcome per delivered record.
type queueAnswer struct {
	Processed int            `json:"processed"`
	Outcomes  []queueOutcome `json:"outcomes"`
}

func (c *handlerConfig) serveQueue(w http.ResponseWriter, r *http.Request) {
	received := time.Now()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBatchBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, r, http.StatusRequestEntityTooLarge, map[string]string{"error": "the queue payload is too large"})
			return
		}
		writeJSON(w, r, http.StatusBadRequest, map[string]string{"error": "the queue payload could not be read"})
		return
	}
	var payload map[string]json.RawMessage
	if len(body) == 0 {
		body = []byte("{}")
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
		writeJSON(w, r, http.StatusBadRequest, map[string]string{"error": "the queue payload is not a JSON object"})
		return
	}
	var req queueRequest
	_ = json.Unmarshal(payload["records"], &req.Records)
	req.Options = payload["options"]

	outcomes, answered := c.runBatch(r.Context(), req.Records, req.Options, received)
	if !answered {
		// The process is ending (see the runner), or the platform gave up
		// on the request: nothing of the batch is answered, so nothing in
		// it is settled.
		return
	}
	writeJSON(w, r, http.StatusOK, queueAnswer{Processed: len(outcomes), Outcomes: outcomes})
}
