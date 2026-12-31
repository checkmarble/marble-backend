package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// memTraces is a TraceStore in memory; Err makes every write fail.
type memTraces struct {
	mu    sync.Mutex
	Files map[string][]byte
	Err   error
}

func (m *memTraces) PutTrace(_ context.Context, key string, trace []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	if m.Files == nil {
		m.Files = map[string][]byte{}
	}
	m.Files[key] = append([]byte(nil), trace...)
	return nil
}

func traceOutput(trace string, fills ...core.Fill) core.TaskOutput {
	out := outputWith(fills...)
	out.Trace = []byte(trace)
	return out
}

func TestRunJob_TraceStoredAndItsKeyKept(t *testing.T) {
	o, f := newTestOrchestrator(t)
	traces := &memTraces{}
	o.traces = traces
	seedDocument(t, f, withTwoPersons)
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Out: traceOutput(`[{"type":"final"}]`, Fill(pathNomPP1, "DUPONT"))})

	require.NoError(t, o.RunJob(context.Background(), f.JobId))

	task := f.Repo.Task(t, "a", tgtPP1)
	want := traceKey(f.OrgId, f.JobId, task.Id, 1)
	require.Equal(t, want, task.TraceFile)
	require.Equal(t, `[{"type":"final"}]`, string(traces.Files[want]))
}

// A failed run keeps its trace; the next attempt writes its own file.
func TestRunJob_FailedRunTraceKeptPerAttempt(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	traces := &memTraces{}
	o.traces = traces
	seedDocument(t, f, withTwoPersons)
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1,
		Step{Out: traceOutput(`["first"]`), Err: errProvider},
		Step{Out: traceOutput(`["second"]`, Fill(pathNomPP1, "DUPONT"))},
	)

	require.ErrorIs(t, o.RunJob(ctx, f.JobId), errProvider)
	task := f.Repo.Task(t, "a", tgtPP1)
	first := traceKey(f.OrgId, f.JobId, task.Id, 1)
	require.Equal(t, models.SarJobStatusFailed, task.Status)
	require.Equal(t, first, task.TraceFile)

	require.NoError(t, o.RunJob(ctx, f.JobId))
	task = f.Repo.Task(t, "a", tgtPP1)
	second := traceKey(f.OrgId, f.JobId, task.Id, 2)
	require.Equal(t, second, task.TraceFile)
	require.Equal(t, `["first"]`, string(traces.Files[first]))
	require.Equal(t, `["second"]`, string(traces.Files[second]))
}

func TestRunJob_NoTraceStoreKeepsNoTrace(t *testing.T) {
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Out: traceOutput(`["t"]`, Fill(pathNomPP1, "DUPONT"))})

	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	require.Empty(t, f.Repo.Task(t, "a", tgtPP1).TraceFile)
}

// The trace is only for debugging: a failed write never fails the task.
func TestRunJob_TraceWriteErrorDoesNotFailTask(t *testing.T) {
	o, f := newTestOrchestrator(t)
	o.traces = &memTraces{Err: errors.New("bucket down")}
	seedDocument(t, f, withTwoPersons)
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Out: traceOutput(`["t"]`, Fill(pathNomPP1, "DUPONT"))})

	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	task := f.Repo.Task(t, "a", tgtPP1)
	require.Equal(t, models.SarJobStatusDone, task.Status)
	require.Empty(t, task.TraceFile)
	v, ok := valueOf(t, f, pathNomPP1)
	require.True(t, ok)
	require.Equal(t, "DUPONT", v.Value)
}

func TestBlobTraceStore_WritesTheFile(t *testing.T) {
	dir := t.TempDir()
	blobs := repositories.NewBlobRepository(infra.GcpConfig{})
	store := BlobTraceStore{Blobs: blobs, BucketUrl: "file://" + dir + "?create_dir=true"}
	key := "sar-generation/org/job/task-1.json"

	require.NoError(t, store.PutTrace(context.Background(), key, []byte(`[{"type":"final"}]`)))

	f, err := os.Open(filepath.Join(dir, filepath.FromSlash(key)))
	require.NoError(t, err)
	defer f.Close()
	b, err := io.ReadAll(f)
	require.NoError(t, err)
	require.Equal(t, `[{"type":"final"}]`, string(b))
}
