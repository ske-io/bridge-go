package bridge

// queueOutcome is what the platform should do with one delivered message now
// that its job has run, or could not. Deleting, releasing and failing all
// need the queue's receipt for the delivery, which only the platform holds,
// so the bridge states the decision and the platform carries it out:
//
//   - deleted: the job is done; the message is acknowledged.
//   - released: deliver it again, after ReleaseDelay seconds. The release
//     uses one of the job's tries, unless KeepsTries is set (with no
//     delay): the job was not started, or was cut short, because its batch
//     ran out of time.
//   - failed: the job failed for good. The package keeps no record of
//     failed jobs, so every failure is also a dead letter: the platform
//     keeps the message where it keeps failed messages.
type queueOutcome struct {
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

func deleted(id string, attempts int) queueOutcome {
	return queueOutcome{MessageID: id, Deleted: true, Attempts: attempts}
}

// released is a release that uses one of the job's tries.
func released(id string, attempts, delay int, reason string) queueOutcome {
	return queueOutcome{MessageID: id, Released: true, ReleaseDelay: &delay, Attempts: attempts, Error: &reason}
}

// releasedForTime is a release that keeps the job's tries: its batch ran out
// of time before it started, or cut it short. It is delivered again at once.
func releasedForTime(id string, attempts int, reason string) queueOutcome {
	return queueOutcome{MessageID: id, Released: true, Attempts: attempts, Error: &reason, KeepsTries: true}
}

func failed(id string, attempts int, reason string) queueOutcome {
	return queueOutcome{MessageID: id, Failed: true, DeadLetter: true, Attempts: attempts, Error: &reason}
}
