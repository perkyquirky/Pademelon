package schedule

import "time"

// Run is the record of one run of a task that Pademelon runs.
type Run struct {
	When   time.Time // when the run started
	State  string    // FINISHED, ERROR or SKIPPED
	Error  string    // the reason for ERROR or SKIPPED
	Detail string    // what the run did, for example "2 snapshots, 1 pruned"
}
