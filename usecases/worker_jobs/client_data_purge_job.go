package worker_jobs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
)

const (
	CLIENT_DATA_PURGE_INTERVAL = time.Hour
)

func NewClientDataPurgeJob(orgId uuid.UUID) *river.PeriodicJob {
	return NewOrgPeriodicJob(orgId, models.ClientDataPurgeArgs{}.Kind(), CLIENT_DATA_PURGE_INTERVAL,
		func() (river.JobArgs, *river.InsertOpts) {
			return models.ClientDataPurgeArgs{OrgId: orgId},
				&river.InsertOpts{
					Queue:       orgId.String(),
					Priority:    4,
					MaxAttempts: 1,
					UniqueOpts: river.UniqueOpts{
						ByQueue:  true,
						ByPeriod: CLIENT_DATA_PURGE_INTERVAL,
					},
				}
		},
	)
}

type ClientDataPurgeWorker struct {
	river.WorkerDefaults[models.ClientDataPurgeArgs]

	executorFactory           executor_factory.ExecutorFactory
	dataModelRepository       repositories.DataModelRepository
	clientDataPurgeRepository repositories.ClientDataPurgeRepository
	indexRepository           lifecycleIndexRepository
}

func NewClientDataPurgeWorker(
	executorFactory executor_factory.ExecutorFactory,
	dataModelRepository repositories.DataModelRepository,
	clientDataPurgeRepository repositories.ClientDataPurgeRepository,
	indexRepository lifecycleIndexRepository,
) *ClientDataPurgeWorker {
	return &ClientDataPurgeWorker{
		executorFactory:           executorFactory,
		dataModelRepository:       dataModelRepository,
		clientDataPurgeRepository: clientDataPurgeRepository,
		indexRepository:           indexRepository,
	}
}

func (w *ClientDataPurgeWorker) Timeout(job *river.Job[models.ClientDataPurgeArgs]) time.Duration {
	return 10 * time.Minute
}

func (w *ClientDataPurgeWorker) Work(ctx context.Context, job *river.Job[models.ClientDataPurgeArgs]) error {
	exec := w.executorFactory.NewExecutor()
	clientDbExec, err := w.executorFactory.NewClientDbExecutor(ctx, job.Args.OrgId)
	if err != nil {
		return err
	}

	dataModel, err := w.dataModelRepository.GetDataModel(ctx, exec, job.Args.OrgId, false, false)
	if err != nil {
		return err
	}

	logger := utils.LoggerFromContext(ctx)
	logger.Info("running client data purge job")

	// A table whose lifecycle indexes are not ready is skipped, without holding back the others. It is still
	// reported in the error returned at the end, which is what logs it and sends it to Sentry.
	var notReady []string
	var readyTables []models.Table
	for _, table := range dataModel.Tables {
		if !table.Lifecycle.Enabled {
			continue
		}
		missing, err := w.missingLifecycleIndex(ctx, clientDbExec, table.Name, table.Lifecycle)
		if err != nil {
			return err
		}
		if missing != nil {
			notReady = append(notReady, lifecycleIndexNotReadyMessage(*missing))
			continue
		}
		readyTables = append(readyTables, table)
	}

nextTable:
	for _, table := range readyTables {
		if table.Lifecycle.DeleteActiveRowsAfter != nil {
			for {
				// We check retention settings again before each iteration, so we can stop deleting rows if the setting is disabled.
				lifecycle, err := w.getTableRetentionSettings(ctx, exec, job.Args.OrgId, table.Name)
				if err != nil {
					return errors.Wrap(err, "could not recheck retention settings")
				}

				if !lifecycle.Enabled || lifecycle.DeleteActiveRowsAfter == nil {
					logger.InfoContext(ctx, "lifecycle management was disabled during running purge iteration",
						"table", table)
					break
				}
				missing, err := w.missingLifecycleIndex(ctx, clientDbExec, table.Name, lifecycle)
				if err != nil {
					return err
				}
				if missing != nil {
					notReady = append(notReady, lifecycleIndexNotReadyMessage(*missing))
					continue nextTable
				}

				gate := time.Now().Add(-lifecycle.DeleteActiveRowsAfter.ToTimeDuration())

				rows, err := w.clientDataPurgeRepository.DeleteActiveRowsBefore(ctx, clientDbExec, table.Name, gate)
				if err != nil {
					if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						// Normal operations, we want to limit the time spent here, we can be canceled
						return cancelIfNotReady(notReady)
					}

					return err
				}

				if rows == 0 {
					break
				}

				logger.DebugContext(ctx, "deleted live rows for being too old",
					"table", table,
					"rows", rows)
			}
		}

		if table.Lifecycle.DeleteStaleRowsAfter != nil {
			for {
				// We check retention settings again before each iteration, so we can stop deleting rows if the setting is disabled.
				lifecycle, err := w.getTableRetentionSettings(ctx, exec, job.Args.OrgId, table.Name)
				if err != nil {
					return errors.Wrap(err, "could not recheck retention settings")
				}

				if !lifecycle.Enabled || lifecycle.DeleteStaleRowsAfter == nil {
					logger.InfoContext(ctx, "lifecycle management was disabled during running purge iteration",
						"table", table)
					break
				}
				missing, err := w.missingLifecycleIndex(ctx, clientDbExec, table.Name, lifecycle)
				if err != nil {
					return err
				}
				if missing != nil {
					notReady = append(notReady, lifecycleIndexNotReadyMessage(*missing))
					continue nextTable
				}

				gate := time.Now().Add(-lifecycle.DeleteStaleRowsAfter.ToTimeDuration())

				rows, err := w.clientDataPurgeRepository.DeleteStaleRowsBefore(ctx, clientDbExec, table.Name, gate)
				if err != nil {
					if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						return cancelIfNotReady(notReady)
					}

					return err
				}

				if rows == 0 {
					break
				}

				logger.DebugContext(ctx, "deleted tombstone rows for being too old",
					"table", table,
					"rows", rows)
			}
		}
	}

	return cancelIfNotReady(notReady)
}

// missingLifecycleIndex returns the first index required by the retention policy which is not ready, or nil.
func (w *ClientDataPurgeWorker) missingLifecycleIndex(ctx context.Context, exec repositories.Executor, table string, lifecycle models.TableLifecycle) (*models.ConcreteIndex, error) {
	required := models.LifecycleIndexes(table, lifecycle)
	if len(required) == 0 {
		return nil, nil
	}
	existing, err := w.indexRepository.ListAllIndexes(ctx, exec, models.IndexTypeLifecycleActive, models.IndexTypeLifecycleStale)
	if err != nil {
		return nil, errors.Wrap(err, "list lifecycle indexes")
	}
	for _, index := range required {
		if !models.LifecycleIndexExists(index, existing) {
			return &index, nil
		}
	}
	return nil, nil
}

func lifecycleIndexNotReadyMessage(index models.ConcreteIndex) string {
	return fmt.Sprintf("required lifecycle index for table %s on %v is not ready", index.TableName, index.Indexed)
}

func cancelIfNotReady(notReady []string) error {
	if len(notReady) == 0 {
		return nil
	}
	// Sorted, so that the same skipped tables always give the same error message
	slices.Sort(notReady)
	return river.JobCancel(errors.New(strings.Join(notReady, "; ")))
}

func (w *ClientDataPurgeWorker) getTableRetentionSettings(ctx context.Context, exec repositories.Executor, orgId uuid.UUID, tableName string) (models.TableLifecycle, error) {
	dataModel, err := w.dataModelRepository.GetDataModel(ctx, exec, orgId, false, false)
	if err != nil {
		return models.TableLifecycle{}, err
	}

	table, ok := dataModel.Tables[tableName]
	if !ok {
		return models.TableLifecycle{}, errors.Errorf("unknown table %s", tableName)
	}

	return table.Lifecycle, nil
}
