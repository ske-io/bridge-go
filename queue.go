package bridge

import (
	"encoding/json"
	"io"
	"net/http"
	"time"
)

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

func (o *options) serveQueue(w http.ResponseWriter, r *http.Request) {
	received := time.Now()
	body, err := io.ReadAll(r.Body)
	if err != nil {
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

	outcomes := o.runBatch(r.Context(), req.Records, req.Options, received)
	writeJSON(w, r, http.StatusOK, queueAnswer{Processed: len(outcomes), Outcomes: outcomes})
}
