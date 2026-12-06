package bridgelaravel

import (
	"context"
	"encoding/json/v2"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/config"
)

// envelope is how the framework's SQS driver wraps a job's payload in an SQS
// message. The driver keeps it unexported, so this reads the same JSON:
//
//	{"payload":"<the job's payload>","group":"…"}
//	{"payload":"laravel:sqs-payloads:<key>","cached":true}
//	{"payload":"…","available_at":1800000000}
//
// cached says the payload was larger than an SQS message holds and is kept
// in the cache under the key payload holds. available_at is when a job
// delayed past SQS's 15 minutes is due; until then each delivery sends it
// again for the rest of its delay.
type envelope struct {
	Payload     *string `json:"payload"`
	Cached      bool    `json:"cached,omitzero"`
	AvailableAt int64   `json:"available_at,omitzero"`
}

// readEnvelope reads a message body, with encoding/json/v2 as the driver
// does, so field names match exactly. The group the envelope also carries
// is the driver's to read again from the payload when it sends. A body that isn't an envelope, such as
// one another application sent, is the payload itself, as the driver reads
// it.
func readEnvelope(body string) envelope {
	var e envelope
	if json.Unmarshal([]byte(body), &e) != nil || e.Payload == nil {
		return envelope{Payload: &body}
	}
	return e
}

// payload is the job's payload: the envelope's, or the cache's for a cached
// one. A cached payload missing from the cache is empty, and the worker
// fails the job as unreadable, as the driver's does; found says which.
func (e envelope) payload(ctx context.Context, conn config.QueueConnection) (payload []byte, found bool, err error) {
	if !e.Cached {
		return []byte(*e.Payload), true, nil
	}
	cached, ok, err := overflowCache(ctx, conn).Get[string](ctx, *e.Payload)
	if err != nil {
		return nil, false, err
	}
	return []byte(cached), ok, nil
}

// early is how long until the job is due, or 0 when it is.
func (e envelope) early(now time.Time) time.Duration {
	if e.AvailableAt <= now.Unix() {
		return 0
	}
	return time.Unix(e.AvailableAt, 0).Sub(now)
}

// overflowCache is where the connection keeps payloads too large for an
// SQS message: its overflow store, or the application's cache.
func overflowCache(ctx context.Context, conn config.QueueConnection) *cache.Cache {
	if conn.SQS.OverflowStore != "" {
		return cache.Use(conn.SQS.OverflowStore)
	}
	return cache.From(ctx)
}
