package worker_jobs

import (
	"hash/fnv"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
)

// Helper function wrapping NewPeriodicJob so we don't forget to set RunOnStart to true, which is what we want for all our periodic
// jobs so we don't have to wait for AT LEAST one full interval before the first run (even if they are already due).
func NewPeriodicJob(
	scheduleFunc river.PeriodicSchedule,
	constructorFunc river.PeriodicJobConstructor,
) *river.PeriodicJob {
	return river.NewPeriodicJob(scheduleFunc, constructorFunc, &river.PeriodicJobOpts{
		RunOnStart: true,
	})
}

// NewOrgPeriodicJob runs an organization-scoped job once per interval, at a wall-clock offset derived from the org id
// and the job kind, so the jobs of all organizations do not fire at once and a new River leader does not move them.
// RunOnStart is off on purpose: it would enqueue the jobs of every organization at once on each leader election.
func NewOrgPeriodicJob(
	orgId uuid.UUID,
	kind string,
	interval time.Duration,
	constructorFunc river.PeriodicJobConstructor,
) *river.PeriodicJob {
	return river.NewPeriodicJob(newStaggeredSchedule(orgId, kind, interval), constructorFunc, &river.PeriodicJobOpts{})
}

type staggeredSchedule struct {
	interval time.Duration
	offset   time.Duration
}

func newStaggeredSchedule(orgId uuid.UUID, kind string, interval time.Duration) staggeredSchedule {
	if interval <= 0 {
		return staggeredSchedule{interval: interval}
	}

	h := fnv.New64a()
	_, _ = h.Write(orgId[:])
	_, _ = h.Write([]byte(kind))

	return staggeredSchedule{interval: interval, offset: time.Duration(h.Sum64() % uint64(interval))}
}

func (s staggeredSchedule) Next(t time.Time) time.Time {
	if s.interval <= 0 {
		return t.Add(time.Hour)
	}

	next := t.Truncate(s.interval).Add(s.offset)
	if !next.After(t) {
		next = next.Add(s.interval)
	}

	return next
}
