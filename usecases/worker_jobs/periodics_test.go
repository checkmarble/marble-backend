package worker_jobs

import (
	"encoding/binary"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Builds a UUIDv7 for a given creation time (the real ones start with a millisecond timestamp, which is what a
// naive hash of the first bytes would cluster on).
func uuidV7At(rng *rand.Rand, at time.Time) uuid.UUID {
	var id uuid.UUID
	binary.BigEndian.PutUint64(id[:8], rng.Uint64())
	binary.BigEndian.PutUint64(id[8:], rng.Uint64())

	ms := uint64(at.UnixMilli())
	for i := range 6 {
		id[i] = byte(ms >> (8 * (5 - i)))
	}
	id[6] = 0x70 | id[6]&0x0f
	id[8] = 0x80 | id[8]&0x3f

	return id
}

func plausibleOrgIds(rng *rand.Rand) []uuid.UUID {
	ids := make([]uuid.UUID, 0, 200)

	// Oldest organizations have random UUIDv4.
	for range 40 {
		var id uuid.UUID
		binary.BigEndian.PutUint64(id[:8], rng.Uint64())
		binary.BigEndian.PutUint64(id[8:], rng.Uint64())
		id[6] = 0x40 | id[6]&0x0f
		id[8] = 0x80 | id[8]&0x3f
		ids = append(ids, id)
	}

	// Then UUIDv7 created over time.
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	span := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC).Sub(from)
	for range 120 {
		ids = append(ids, uuidV7At(rng, from.Add(time.Duration(rng.Int64N(int64(span))))))
	}

	// And a batch of organizations sharing the same timestamp (e.g. a seeding script): only the random part differs.
	batch := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	for range 40 {
		ids = append(ids, uuidV7At(rng, batch))
	}

	return ids
}

func TestStaggeredScheduleNext(t *testing.T) {
	orgId := uuid.MustParse("019e41c7-1570-7619-bf5f-382dcc880655")

	for _, interval := range []time.Duration{5 * time.Minute, time.Hour, 8 * time.Hour, 24 * time.Hour} {
		s := newStaggeredSchedule(orgId, "kind", interval)
		require.Less(t, s.offset, interval)

		start := time.Date(2026, 12, 14, 15, 34, 13, 0, time.UTC)
		prev := start
		for range 5 {
			next := s.Next(prev)
			assert.True(t, next.After(prev))
			assert.LessOrEqual(t, next.Sub(prev), interval)
			assert.Equal(t, s.offset, next.Sub(next.Truncate(interval)), "slot must stay at the same position in its period")
			prev = next
		}

		// A run scheduled exactly on its slot moves to the next period, never repeats.
		slot := s.Next(start)
		assert.Equal(t, slot.Add(interval), s.Next(slot))
	}
}

func TestStaggeredScheduleOffsets(t *testing.T) {
	orgA := uuid.MustParse("019e41c7-1570-7619-bf5f-382dcc880655")
	orgB := uuid.MustParse("019e41c7-1571-7619-bf5f-382dcc880655")

	base := newStaggeredSchedule(orgA, "index_cleanup", time.Hour)

	assert.Equal(t, base, newStaggeredSchedule(orgA, "index_cleanup", time.Hour))
	assert.NotEqual(t, base.offset, newStaggeredSchedule(orgA, "score_computation", time.Hour).offset)
	assert.NotEqual(t, base.offset, newStaggeredSchedule(orgB, "index_cleanup", time.Hour).offset)
}

func TestStaggeredScheduleInvalidInterval(t *testing.T) {
	s := newStaggeredSchedule(uuid.New(), "kind", 0)
	now := time.Now()

	assert.NotPanics(t, func() { s.Next(now) })
	assert.True(t, s.Next(now).After(now))
}

// Checks that, with realistic organization ids and the real per-organization job kinds, slots are spread out: no
// burst of jobs (the problem this schedule fixes) and no kind concentrated on a part of its interval.
func TestStaggeredScheduleDistribution(t *testing.T) {
	jobs := []struct {
		kind     string
		interval time.Duration
	}{
		{models.TestRunSummaryArgs{}.Kind(), TEST_RUN_SUMMARY_WORKER_INTERVAL},
		{models.ScheduledScenarioArgs{}.Kind(), SCHEDULED_SCENARIO_INTERVAL},
		{models.IndexDeletionArgs{}.Kind(), INDEX_DELETION_WORKER_INTERVAL},
		{models.OffloadingArgs{}.Kind(), 30 * time.Minute},
		{models.IndexCleanupArgs{}.Kind(), INDEX_CLEANUP_WORKER_INTERVAL},
		{models.ClientDataPurgeArgs{}.Kind(), CLIENT_DATA_PURGE_INTERVAL},
		{models.AnalyticsExportArgs{}.Kind(), time.Hour},
		{models.ScoreComputationArgs{}.Kind(), time.Hour},
		{models.ScoringInitialInsertionArgs{}.Kind(), time.Hour},
		{models.ScoringInitialComputationArgs{}.Kind(), time.Hour},
	}

	const (
		orgCount       = 200
		burstWindow    = 10 // seconds
		maxBurst       = 45 // ~16 expected on average, ~30 for random offsets, 5600 before staggering
		slices         = 10
		minPerSlice    = 5  // 20 expected
		maxPerSlice    = 40 //
		simulatedHours = 1  // every interval divides one hour
	)

	rng := rand.New(rand.NewPCG(1, 2))
	orgIds := plausibleOrgIds(rng)
	require.Len(t, orgIds, orgCount)

	start := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	end := start.Add(simulatedHours * time.Hour)

	startsPerSecond := make([]int, int(end.Sub(start).Seconds()))

	for _, job := range jobs {
		perSlice := make([]int, slices)

		for _, orgId := range orgIds {
			s := newStaggeredSchedule(orgId, job.kind, job.interval)
			perSlice[int(s.offset*slices/job.interval)]++

			for next := s.Next(start.Add(-time.Nanosecond)); next.Before(end); next = s.Next(next) {
				startsPerSecond[int(next.Sub(start).Seconds())]++
			}
		}

		for slice, count := range perSlice {
			assert.GreaterOrEqual(t, count, minPerSlice, "%s: too few organizations in slice %d/%d: %v", job.kind, slice, slices, perSlice)
			assert.LessOrEqual(t, count, maxPerSlice, "%s: too many organizations in slice %d/%d: %v", job.kind, slice, slices, perSlice)
		}
	}

	window, busiest := 0, 0
	for i, n := range startsPerSecond {
		window += n
		if i >= burstWindow {
			window -= startsPerSecond[i-burstWindow]
		}
		busiest = max(busiest, window)
	}

	assert.LessOrEqual(t, busiest, maxBurst, "jobs started within %d seconds", burstWindow)
	t.Logf("busiest %ds window: %d jobs", burstWindow, busiest)
}
