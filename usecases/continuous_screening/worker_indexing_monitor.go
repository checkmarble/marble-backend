package continuous_screening

import (
	"context"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/worker_jobs"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
)

// Tracks whether the screening provider (Motiva) has indexed the full dataset files generated for each
// organization, stamps indexed_at on the files it has loaded, and alerts when the oldest file still not
// indexed is older than a threshold (Motiva stopped ingesting, or never created the organization's index).

func NewContinuousScreeningIndexingMonitorJob(interval time.Duration) *river.PeriodicJob {
	return worker_jobs.NewPeriodicJob(
		river.PeriodicInterval(interval),
		func() (river.JobArgs, *river.InsertOpts) {
			return models.ContinuousScreeningIndexingMonitorArgs{}, &river.InsertOpts{
				Queue: models.CONTINUOUS_SCREENING_INDEXING_MONITOR_QUEUE_NAME,
				UniqueOpts: river.UniqueOpts{
					ByQueue:  true,
					ByPeriod: interval,
				},
			}
		},
	)
}

type indexingMonitorWorkerRepository interface {
	ListContinuousScreeningNotIndexedFullFiles(
		ctx context.Context,
		exec repositories.Executor,
	) ([]models.ContinuousScreeningDatasetFile, error)
	MarkContinuousScreeningDatasetFilesIndexed(
		ctx context.Context,
		exec repositories.Executor,
		ids []uuid.UUID,
	) error
}

type indexingMonitorWorkerScreeningProvider interface {
	GetRawCatalog(ctx context.Context, provider models.ScreeningProvider) (models.OpenSanctionsRawCatalog, error)
}

type IndexingMonitorWorker struct {
	river.WorkerDefaults[models.ContinuousScreeningIndexingMonitorArgs]
	executorFactory   executor_factory.ExecutorFactory
	repo              indexingMonitorWorkerRepository
	screeningProvider indexingMonitorWorkerScreeningProvider

	// A file still not indexed this long after its creation raises an alert. Zero or less disables alerts.
	alertThreshold time.Duration
	// Reports a stuck organization. Replaced in tests.
	reportStuck func(ctx context.Context, alert stuckIndexingAlert)
}

func NewIndexingMonitorWorker(
	executorFactory executor_factory.ExecutorFactory,
	repo indexingMonitorWorkerRepository,
	screeningProvider indexingMonitorWorkerScreeningProvider,
	alertThreshold time.Duration,
) *IndexingMonitorWorker {
	return &IndexingMonitorWorker{
		executorFactory:   executorFactory,
		repo:              repo,
		screeningProvider: screeningProvider,
		alertThreshold:    alertThreshold,
		reportStuck:       reportStuckIndexing,
	}
}

func (w *IndexingMonitorWorker) Timeout(job *river.Job[models.ContinuousScreeningIndexingMonitorArgs]) time.Duration {
	return 2 * time.Minute
}

func (w *IndexingMonitorWorker) Work(
	ctx context.Context,
	job *river.Job[models.ContinuousScreeningIndexingMonitorArgs],
) error {
	exec := w.executorFactory.NewExecutor()
	logger := utils.LoggerFromContext(ctx)

	files, err := w.repo.ListContinuousScreeningNotIndexedFullFiles(ctx, exec)
	if err != nil {
		return errors.Wrap(err, "failed to list continuous screening dataset files not indexed yet")
	}
	if len(files) == 0 {
		return nil
	}

	// The organization datasets are always loaded in the OpenSanctions provider (Motiva), whatever the
	// organization's own screening provider: one catalog fetch covers all organizations.
	catalog, err := w.screeningProvider.GetRawCatalog(ctx, models.ScreeningProviderOpenSanctions)
	if err != nil {
		return errors.Wrap(err, "failed to get screening provider catalog")
	}

	filesByOrg := make(map[uuid.UUID][]models.ContinuousScreeningDatasetFile)
	for _, file := range files {
		filesByOrg[file.OrgId] = append(filesByOrg[file.OrgId], file)
	}

	now := time.Now()
	var indexedIds []uuid.UUID
	for orgId, orgFiles := range filesByOrg {
		var indexVersion *string
		if dataset, ok := catalog.Datasets[orgCustomDatasetName(orgId)]; ok {
			indexVersion = dataset.IndexVersion
		}

		status := evaluateOrgIndexing(orgFiles, indexVersion)
		indexedIds = append(indexedIds, status.indexedIds...)

		if status.oldestNotIndexed == nil {
			continue
		}
		if age, stuck := isIndexingStuck(*status.oldestNotIndexed, now, w.alertThreshold); stuck {
			w.reportStuck(ctx, stuckIndexingAlert{
				file:         *status.oldestNotIndexed,
				indexVersion: indexVersion,
				age:          age,
				threshold:    w.alertThreshold,
			})
		}
	}

	if err := w.repo.MarkContinuousScreeningDatasetFilesIndexed(ctx, exec, indexedIds); err != nil {
		return errors.Wrap(err, "failed to mark continuous screening dataset files as indexed")
	}
	if len(indexedIds) > 0 {
		logger.DebugContext(ctx, "marked continuous screening dataset files as indexed", "count", len(indexedIds))
	}

	return nil
}

type orgIndexingStatus struct {
	// Files the provider index now contains, to stamp with indexed_at.
	indexedIds []uuid.UUID
	// Lowest version the provider index does not contain yet, nil when all files are indexed.
	oldestNotIndexed *models.ContinuousScreeningDatasetFile
}

// evaluateOrgIndexing splits an organization's files not marked as indexed yet into those the
// provider index now contains and the oldest one it still does not.
func evaluateOrgIndexing(files []models.ContinuousScreeningDatasetFile, indexVersion *string) orgIndexingStatus {
	var status orgIndexingStatus
	for i := range files {
		file := files[i]
		if isDatasetFileIndexed(file.Version, indexVersion) {
			status.indexedIds = append(status.indexedIds, file.Id)
			continue
		}
		if status.oldestNotIndexed == nil || file.Version < status.oldestNotIndexed.Version {
			status.oldestNotIndexed = &file
		}
	}
	return status
}

// isDatasetFileIndexed tells whether the provider index contains a file version. Versions sort as
// strings (see generateNextVersion), and the provider loads the latest full file, so every version
// up to the index version is in it. A nil index version means the organization has no index.
func isDatasetFileIndexed(fileVersion string, indexVersion *string) bool {
	return indexVersion != nil && fileVersion <= *indexVersion
}

// isIndexingStuck tells whether a file not indexed yet has waited longer than the threshold, and
// returns its age. A threshold of zero or less disables the alert.
func isIndexingStuck(file models.ContinuousScreeningDatasetFile, now time.Time, threshold time.Duration) (time.Duration, bool) {
	age := now.Sub(file.CreatedAt)
	return age, threshold > 0 && age > threshold
}

type stuckIndexingAlert struct {
	file         models.ContinuousScreeningDatasetFile
	indexVersion *string
	age          time.Duration
	threshold    time.Duration
}

// reportStuckIndexing logs one error and sends one Sentry event for an organization. Events are
// fingerprinted per organization, so a stuck organization stays one Sentry issue across runs.
func reportStuckIndexing(ctx context.Context, alert stuckIndexingAlert) {
	orgId := alert.file.OrgId.String()
	indexVersion := "none"
	if alert.indexVersion != nil {
		indexVersion = *alert.indexVersion
	}

	utils.LoggerFromContext(ctx).ErrorContext(ctx,
		"continuous screening dataset file not indexed by the screening provider",
		"org_id", orgId,
		"version", alert.file.Version,
		"index_version", indexVersion,
		"created_at", alert.file.CreatedAt,
		"age", alert.age.Round(time.Second).String(),
		"threshold", alert.threshold.String(),
	)

	hub := sentry.GetHubFromContext(ctx)
	if hub == nil {
		hub = sentry.CurrentHub()
	}
	// Clone so the scope set here does not leak to other events of the hub.
	hub = hub.Clone()
	hub.ConfigureScope(func(scope *sentry.Scope) {
		scope.SetFingerprint([]string{"continuous-screening-indexing-stuck", orgId})
		scope.SetTag("organization_id", orgId)
		scope.SetContext("continuous_screening_indexing", sentry.Context{
			"org_id":        orgId,
			"version":       alert.file.Version,
			"index_version": indexVersion,
			"created_at":    alert.file.CreatedAt,
			"age":           alert.age.Round(time.Second).String(),
			"threshold":     alert.threshold.String(),
		})
	})
	hub.CaptureException(errors.New(
		"continuous screening dataset file not indexed by the screening provider"))
}
