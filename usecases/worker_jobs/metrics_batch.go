package worker_jobs

import (
	"slices"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

// METRICS_MAX_PER_REQUEST is the maximum number of metrics sent in one ingestion request. It matches the number of rows
// the ingestion endpoint inserts at once, for two reasons:
//   - a request is a single insert, so a failed request does not leave a part of its metrics inserted, which a retry
//     would duplicate;
//   - the endpoint times out after 5s by default. 500 metrics are about 100 KB, and in production requests of 45 KB and
//     159 KB took about 100 ms and 200 ms.
const METRICS_MAX_PER_REQUEST = repositories.METRICS_INSERT_BATCH_SIZE

// metricsBatch is the content of one ingestion request, with the watermarks to save once it has been accepted.
type metricsBatch struct {
	metrics    []models.MetricData
	watermarks map[models.WatermarkType]time.Time
}

// buildMetricsBatches splits the result of a collection into batches, to be sent in order and stopping at the first
// failure: the watermarks of a batch assume that all the previous batches were accepted.
//
// The global and snapshot metrics come first, with the legacy watermark. The periods of the counter collectors follow.
// They are grouped, and a period is only split when it does not fit in a batch on its own: its watermark then goes with
// its last batch.
//
// There is always at least one batch. The first one also carries the starting point of every requested counter, so that
// a counter without progress still gets a watermark, instead of a fallback that moves forward at each run.
func buildMetricsBatches(result models.MetricsCollectionResult, counterFrom map[string]time.Time, now time.Time) []metricsBatch {
	batches := []metricsBatch{{watermarks: make(map[models.WatermarkType]time.Time)}}
	for name, from := range counterFrom {
		batches[0].watermarks[models.SpecializedWatermark(models.WatermarkTypeMetrics, name)] = from
	}

	add := func(metrics []models.MetricData, watermarkType models.WatermarkType, until time.Time) {
		for chunk := range slices.Chunk(metrics, METRICS_MAX_PER_REQUEST) {
			if len(batches[len(batches)-1].metrics)+len(chunk) > METRICS_MAX_PER_REQUEST {
				batches = append(batches, metricsBatch{watermarks: make(map[models.WatermarkType]time.Time)})
			}
			last := &batches[len(batches)-1]
			last.metrics = append(last.metrics, chunk...)
		}
		batches[len(batches)-1].watermarks[watermarkType] = until
	}

	add(result.Collection.Metrics, models.WatermarkTypeMetrics, now)
	for _, p := range result.Progress {
		for _, period := range p.Periods {
			add(period.Metrics, models.SpecializedWatermark(models.WatermarkTypeMetrics, p.CollectorName), period.To)
		}
	}

	return batches
}
