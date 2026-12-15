package worker_jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// METRICS_MAX_PER_REQUEST is the maximum number of metrics sent in one ingestion request. It matches the number of rows
// the ingestion endpoint inserts at once, for two reasons:
//   - a request is a single insert, so a failed request does not leave a part of its metrics inserted, which a retry
//     would duplicate;
//   - the endpoint times out after 5s by default. 500 metrics are about 100 KB, and in production requests of 45 KB and
//     159 KB took about 100 ms and 200 ms.
const METRICS_MAX_PER_REQUEST = repositories.METRICS_INSERT_BATCH_SIZE

func NewMetricsCollectionPeriodicJob(config infra.MetricCollectionConfig) *river.PeriodicJob {
	return NewPeriodicJob(
		river.PeriodicInterval(config.JobInterval),
		func() (river.JobArgs, *river.InsertOpts) {
			return models.MetricsCollectionArgs{}, &river.InsertOpts{
				Queue: models.METRICS_QUEUE_NAME,
				UniqueOpts: river.UniqueOpts{
					ByQueue: true,
					// Unique across unfinished states only: a finished run must not block the next one,
					// but a pending or running one must (a leadership change would otherwise start an overlapping run).
					ByState: []rivertype.JobState{
						rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
						rivertype.JobStateRunning, rivertype.JobStateScheduled,
					},
				},
				MaxAttempts: 1, // No retries
			}
		},
	)
}

type MetricsCollectionUsecase interface {
	CounterCollectorNames() []string
	CollectMetrics(ctx context.Context, req models.MetricsCollectionRequest) (models.MetricsCollectionResult, error)
}

type WatermarkRepository interface {
	GetWatermark(ctx context.Context, exec repositories.Executor, orgId *uuid.UUID,
		watermarkType models.WatermarkType) (*models.Watermark, error)
	SaveWatermark(ctx context.Context, exec repositories.Executor,
		orgId *uuid.UUID, watermarkType models.WatermarkType, watermarkId *string,
		watermarkTime time.Time, params json.RawMessage) error
}

// metricsBatch is the content of one ingestion request, with the watermarks to save once it has been accepted.
type metricsBatch struct {
	metrics    []models.MetricData
	watermarks map[models.WatermarkType]time.Time
}

type MetricCollectionWorker struct {
	river.WorkerDefaults[models.MetricsCollectionArgs]

	collectors         MetricsCollectionUsecase
	repository         WatermarkRepository
	executorFactory    executor_factory.ExecutorFactory
	transactionFactory executor_factory.TransactionFactory
	config             infra.MetricCollectionConfig
	now                func() time.Time
}

func NewMetricCollectionWorker(
	collectors MetricsCollectionUsecase,
	repository WatermarkRepository,
	executorFactory executor_factory.ExecutorFactory,
	transactionFactory executor_factory.TransactionFactory,
	config infra.MetricCollectionConfig,
) MetricCollectionWorker {
	return MetricCollectionWorker{
		collectors:         collectors,
		repository:         repository,
		executorFactory:    executorFactory,
		transactionFactory: transactionFactory,
		config:             config,
		now:                time.Now,
	}
}

func (w MetricCollectionWorker) Timeout(job *river.Job[models.MetricsCollectionArgs]) time.Duration {
	return w.config.JobTimeout
}

// Work collects metrics for each counter collector from its own watermark (the global and snapshot collectors share
// the snapshot watermark), then sends them to the ingestion endpoint in small requests, saving the watermarks as the requests
// are accepted. A collector failure does not fail the job: its watermark simply stops at the last completed period.
func (w MetricCollectionWorker) Work(ctx context.Context, job *river.Job[models.MetricsCollectionArgs]) error {
	logger := utils.LoggerFromContext(ctx)
	logger.DebugContext(ctx, "Starting metrics collection job")

	// Sending can use all the time left by the collection, except what is reserved for the last save
	sendDeadline := time.Now().Add(w.config.JobTimeout - infra.METRICS_SAVE_TIMEOUT)
	now := w.now().UTC()

	snapshotFrom, counterFrom, err := w.resolveWatermarks(ctx, now)
	if err != nil {
		return err
	}

	collectCtx, cancel := context.WithTimeout(ctx, w.config.CollectionBudget())
	result, err := w.collectors.CollectMetrics(collectCtx, models.MetricsCollectionRequest{
		Now:              now,
		SnapshotFrom:     snapshotFrom,
		CounterFrom:      counterFrom,
		CollectorTimeout: w.config.CollectorTimeout,
	})
	cancel()
	if err != nil {
		return err
	}

	for _, p := range result.Progress {
		if p.Err != nil {
			logger.WarnContext(ctx, "metrics collector did not complete",
				"collector", p.CollectorName,
				"from", p.From,
				"completed_until", p.CompletedUntil(),
				"error", p.Err.Error())
			if !p.CompletedUntil().After(p.From) {
				// Stuck: no progress this run. errors.Handled hides the context.DeadlineExceeded/Canceled cause,
				// which LogAndReportSentryError would otherwise drop at Debug level.
				utils.LogAndReportSentryError(ctx, errors.Wrapf(errors.Handled(p.Err),
					"metrics collector %s stuck: made no progress", p.CollectorName))
			}
			continue
		}
		logger.InfoContext(ctx, "metrics collector progress",
			"collector", p.CollectorName,
			"from", p.From,
			"completed_until", p.CompletedUntil())
	}

	return w.sendBatches(ctx, sendDeadline, result.Collection, buildMetricsBatches(result, counterFrom, now))
}

// buildMetricsBatches splits the result of a collection into batches, to be sent in order and stopping at the first
// failure: the watermarks of a batch assume that all the previous batches were accepted.
//
// The global and snapshot metrics come first, with the snapshot watermark. The periods of the counter collectors follow.
// They are grouped, and a period is only split when it does not fit in a batch on its own: its watermark then goes with
// its last batch.
//
// There is always at least one batch. The first one also carries the starting point of every requested counter, so that
// a counter without progress still gets a watermark, instead of a fallback that moves forward at each run.
func buildMetricsBatches(result models.MetricsCollectionResult, counterFrom map[string]time.Time, now time.Time) []*metricsBatch {
	var batches []*metricsBatch
	var current *metricsBatch
	startBatch := func() {
		current = &metricsBatch{watermarks: make(map[models.WatermarkType]time.Time)}
		batches = append(batches, current)
	}

	startBatch()
	for name, from := range counterFrom {
		current.watermarks[models.SpecializedWatermark(models.WatermarkTypeMetrics, name)] = from
	}

	add := func(metrics []models.MetricData, watermarkType models.WatermarkType, until time.Time) {
		for chunk := range slices.Chunk(metrics, METRICS_MAX_PER_REQUEST) {
			if len(current.metrics)+len(chunk) > METRICS_MAX_PER_REQUEST {
				startBatch()
			}
			current.metrics = append(current.metrics, chunk...)
		}
		current.watermarks[watermarkType] = until
	}

	add(result.Collection.Metrics, models.WatermarkTypeMetrics, now)
	for _, p := range result.Progress {
		for _, period := range p.Periods {
			add(period.Metrics, models.SpecializedWatermark(models.WatermarkTypeMetrics, p.CollectorName), period.To)
		}
	}

	return batches
}

// sendBatches sends the batches in order and saves the watermarks of each one as soon as it is accepted. It stops at the
// first failure: what was accepted until then is not sent again by the next run, except the beginning of a period that
// was split over several batches.
//
// When the job is cancelled (the worker is stopping), the current batch is still sent and saved, and the next ones are
// left to the next run.
func (w MetricCollectionWorker) sendBatches(jobCtx context.Context, deadline time.Time,
	collection models.MetricsCollection, batches []*metricsBatch,
) error {
	logger := utils.LoggerFromContext(jobCtx)

	// Sending a batch and saving its watermarks must survive a cancellation of the job context: the batch would
	// otherwise be sent without its watermarks being saved.
	ctx := context.WithoutCancel(jobCtx)
	sendCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	total := 0
	for _, batch := range batches {
		total += len(batch.metrics)
	}
	logger.InfoContext(ctx, "Sending metrics to ingestion", "metrics", total, "requests", len(batches))

	sent := 0
	for i, batch := range batches {
		// The first batch is always sent, so that a cancellation during the collection does not lose all of it
		if err := jobCtx.Err(); err != nil && i > 0 {
			logger.InfoContext(ctx, "metrics sending interrupted, the next run will resume from there",
				"sent", sent, "metrics", total)
			return errors.Wrap(err, "metrics sending interrupted")
		}

		if len(batch.metrics) > 0 {
			collection.CollectionID = pure_utils.NewId()
			collection.Metrics = batch.metrics
			if err := w.sendMetricsToIngestion(sendCtx, collection); err != nil {
				logger.WarnContext(ctx, "metrics were partially sent to ingestion",
					"sent", sent, "metrics", total, "accepted_requests", i, "requests", len(batches))
				// errors.Handled so that a send timeout is reported to Sentry rather than dropped as a deadline error.
				return errors.Wrap(errors.Handled(err), "failed to send metrics to ingestion")
			}
			sent += len(batch.metrics)
		}

		if err := w.saveWatermarks(ctx, batch.watermarks); err != nil {
			return errors.Wrap(err, "failed to save metrics watermarks")
		}
	}

	return nil
}

func (w MetricCollectionWorker) saveWatermarks(ctx context.Context, watermarks map[models.WatermarkType]time.Time) error {
	if len(watermarks) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, infra.METRICS_SAVE_TIMEOUT)
	defer cancel()

	return w.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		for _, watermarkType := range slices.Sorted(maps.Keys(watermarks)) {
			if err := w.repository.SaveWatermark(ctx, tx, nil, watermarkType, nil, watermarks[watermarkType], nil); err != nil {
				return errors.Wrapf(err, "failed to save watermark %s", watermarkType)
			}
		}
		return nil
	})
}

// resolveWatermarks returns the "from" time for the global and snapshot collectors (they share the snapshot watermark,
// stored as "metrics") and for each counter collector (own watermark only, stored as "metrics:<name>"). Only a
// missing watermark falls back to now - FallbackDuration; a read error fails the job, since falling back
// would re-send already ingested data. All times are UTC and never after now.
func (w MetricCollectionWorker) resolveWatermarks(ctx context.Context, now time.Time) (
	snapshotFrom time.Time, counterFrom map[string]time.Time, err error,
) {
	exec := w.executorFactory.NewExecutor()

	snapshotFrom = now.Add(-w.config.FallbackDuration)
	snapshot, err := w.repository.GetWatermark(ctx, exec, nil, models.WatermarkTypeMetrics)
	if err != nil {
		return time.Time{}, nil, errors.Wrap(err, "failed to get metrics watermark")
	}
	if snapshot != nil && !snapshot.WatermarkTime.IsZero() {
		snapshotFrom = snapshot.WatermarkTime.UTC()
	}
	if snapshotFrom.After(now) {
		snapshotFrom = now
	}

	names := w.collectors.CounterCollectorNames()
	counterFrom = make(map[string]time.Time, len(names))
	for _, name := range names {
		wm, err := w.repository.GetWatermark(ctx, exec, nil,
			models.SpecializedWatermark(models.WatermarkTypeMetrics, name))
		if err != nil {
			return time.Time{}, nil, errors.Wrapf(err, "failed to get metrics watermark for collector %s", name)
		}
		from := now.Add(-w.config.FallbackDuration)
		if wm != nil && !wm.WatermarkTime.IsZero() {
			from = wm.WatermarkTime.UTC()
		}
		if from.After(now) {
			from = now
		}
		counterFrom[name] = from
	}

	return snapshotFrom, counterFrom, nil
}

func (w MetricCollectionWorker) sendMetricsToIngestion(ctx context.Context, metricsCollection models.MetricsCollection) error {
	return retry.Do(
		func() error {
			return w.doHTTPRequest(ctx, metricsCollection)
		},
		retry.Attempts(3),
		retry.LastErrorOnly(true),
		retry.Delay(100*time.Millisecond),
	)
}

func (w MetricCollectionWorker) doHTTPRequest(ctx context.Context, metricsCollection models.MetricsCollection) error {
	metricsCollectionDto := dto.AdaptMetricsCollectionDto(metricsCollection)

	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(metricsCollectionDto); err != nil {
		return err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		w.config.MetricsIngestionURL, &body)
	if err != nil {
		return err
	}

	request.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.Newf("unexpected status code from ingestion: %d", resp.StatusCode)
	}
	return nil
}
