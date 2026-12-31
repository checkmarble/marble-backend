package engine

import (
	"context"
	"fmt"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"gocloud.dev/blob"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/utils"
)

// TraceStore keeps the trace of a task run (the model conversation, for
// debugging) outside the database. The engine writes it and never reads it
// back: the task row only keeps its key (trace_file).
type TraceStore interface {
	PutTrace(ctx context.Context, key string, trace []byte) error
}

// BlobTraceStore writes the traces to a bucket (SAR_GENERATION_TRACE_BUCKET_URL).
// Their retention is the bucket's: set a lifecycle rule on it, the traces hold
// copies of the organization's data.
type BlobTraceStore struct {
	Blobs     repositories.BlobRepository
	BucketUrl string
}

func (s BlobTraceStore) PutTrace(ctx context.Context, key string, trace []byte) error {
	w, err := s.Blobs.OpenStreamWithOptions(ctx, s.BucketUrl, key, &blob.WriterOptions{ContentType: "application/json"})
	if err != nil {
		return errors.Wrap(err, "cannot open trace file")
	}
	if _, err := w.Write(trace); err != nil {
		_ = w.Close()
		return errors.Wrap(err, "cannot write trace file")
	}
	return errors.Wrap(w.Close(), "cannot close trace file")
}

// traceKey is the key of the trace of one attempt of a task: a later attempt
// never overwrites the trace of an earlier one.
func traceKey(orgId, jobId, taskId uuid.UUID, attempt int) string {
	return fmt.Sprintf("sar-generation/%s/%s/%s-%d.json", orgId, jobId, taskId, attempt)
}

// storeTrace writes the trace of a task run when a store is configured and
// returns its key ("" when nothing was stored). A failed write is logged and
// never fails the task: the trace is only for debugging. Detached: the trace of
// a run cut by a timeout is the one worth keeping.
func (r *jobRun) storeTrace(ctx context.Context, task models.SarGenerationTask, attempt int, trace []byte) string {
	if r.o.traces == nil || len(trace) == 0 {
		return ""
	}
	key := traceKey(r.orgId, r.job.Id, task.Id, attempt)
	dctx, cancel := detached(ctx)
	defer cancel()
	if err := r.o.traces.PutTrace(dctx, key, trace); err != nil {
		utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: cannot store task trace",
			"job_id", r.job.Id, "task_id", task.Id, "error", err.Error())
		return ""
	}
	return key
}
