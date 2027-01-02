package continuous_screening

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/httpmodels"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/worker_jobs"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"golang.org/x/sync/errgroup"
)

const MaxConcurrentDatasetUpdates = 3

type scanDatasetUpdatesWorkerRepository interface {
	GetLastProcessedVersion(
		ctx context.Context,
		exec repositories.Executor,
		datasetName string,
	) (models.ContinuousScreeningDatasetUpdate, error)
	CreateContinuousScreeningDatasetUpdate(
		ctx context.Context,
		exec repositories.Executor,
		input models.CreateContinuousScreeningDatasetUpdate,
	) (models.ContinuousScreeningDatasetUpdate, error)
	CreateContinuousScreeningUpdateJob(
		ctx context.Context,
		exec repositories.Executor,
		input models.CreateContinuousScreeningUpdateJob,
	) (models.ContinuousScreeningUpdateJob, error)
	ListContinuousScreeningConfigs(
		ctx context.Context,
		exec repositories.Executor,
	) ([]models.ContinuousScreeningConfig, error)
	ListContinuousScreeningLatestFullFiles(
		ctx context.Context,
		exec repositories.Executor,
	) ([]models.ContinuousScreeningDatasetFile, error)
}

type scanDatasetUpdatesWorkerScreeningProvider interface {
	GetRawCatalog(ctx context.Context, provider models.ScreeningProvider) (models.OpenSanctionsRawCatalog, error)
}

type scanDatasetUpdatesWorkerTaskEnqueuer interface {
	EnqueueContinuousScreeningApplyDeltaFileTask(
		ctx context.Context,
		tx repositories.Transaction,
		orgId uuid.UUID,
		updateId uuid.UUID,
	) error
}
type ScanDatasetUpdatesWorkerFeatureAccessReader interface {
	GetOrganizationFeatureAccess(
		ctx context.Context,
		organizationId uuid.UUID,
		userId *models.UserId,
	) (models.OrganizationFeatureAccess, error)
}

// Periodic job
func NewContinuousScreeningUpdateDatasetJob(interval time.Duration) *river.PeriodicJob {
	return worker_jobs.NewPeriodicJob(
		river.PeriodicInterval(interval),
		func() (river.JobArgs, *river.InsertOpts) {
			return models.ContinuousScreeningScanDatasetUpdatesArgs{}, &river.InsertOpts{
				Queue: models.CONTINUOUS_SCREENING_DATASET_UPDATE_QUEUE_NAME,
				UniqueOpts: river.UniqueOpts{
					ByQueue:  true,
					ByPeriod: interval,
				},
			}
		},
	)
}

type ScanDatasetUpdatesWorker struct {
	river.WorkerDefaults[models.ContinuousScreeningScanDatasetUpdatesArgs]
	executorFactory    executor_factory.ExecutorFactory
	transactionFactory executor_factory.TransactionFactory

	screeningConfig     infra.Screening
	repo                scanDatasetUpdatesWorkerRepository
	screeningProvider   scanDatasetUpdatesWorkerScreeningProvider
	blobRepo            repositories.BlobRepository
	taskEnqueuer        scanDatasetUpdatesWorkerTaskEnqueuer
	featureAccessReader ScanDatasetUpdatesWorkerFeatureAccessReader

	bucketUrl string
}

func NewScanDatasetUpdatesWorker(
	executorFactory executor_factory.ExecutorFactory,
	transactionFactory executor_factory.TransactionFactory,
	screeningConfig infra.Screening,
	repo scanDatasetUpdatesWorkerRepository,
	screeningProvider scanDatasetUpdatesWorkerScreeningProvider,
	blobRepo repositories.BlobRepository,
	taskEnqueuer scanDatasetUpdatesWorkerTaskEnqueuer,
	featureAccessReader ScanDatasetUpdatesWorkerFeatureAccessReader,
	bucketUrl string,
) *ScanDatasetUpdatesWorker {
	return &ScanDatasetUpdatesWorker{
		executorFactory:     executorFactory,
		transactionFactory:  transactionFactory,
		screeningConfig:     screeningConfig,
		repo:                repo,
		screeningProvider:   screeningProvider,
		blobRepo:            blobRepo,
		taskEnqueuer:        taskEnqueuer,
		featureAccessReader: featureAccessReader,
		bucketUrl:           bucketUrl,
	}
}

func (w *ScanDatasetUpdatesWorker) Timeout(job *river.Job[models.ContinuousScreeningScanDatasetUpdatesArgs]) time.Duration {
	return 10 * time.Minute
}

func (w *ScanDatasetUpdatesWorker) Work(
	ctx context.Context,
	job *river.Job[models.ContinuousScreeningScanDatasetUpdatesArgs],
) error {
	exec := w.executorFactory.NewExecutor()
	logger := utils.LoggerFromContext(ctx)
	logger.DebugContext(ctx, "Start dataset update")

	if w.bucketUrl == "" {
		logger.DebugContext(ctx, "No bucket url provided for storing delta files, skip processing")
		return nil
	}

	activeConfigs, err := w.repo.ListContinuousScreeningConfigs(ctx, exec)
	if err != nil {
		return err
	}
	if len(activeConfigs) == 0 {
		logger.DebugContext(ctx, "No active continuous screening configs found, skip processing")
		return nil
	}

	// Organization indexes always live in the OpenSanctions (Motiva) provider: the delta jobs search them with
	// ScreeningProviderOpenSanctions whatever the config's provider.
	openSanctionsCatalog, err := w.screeningProvider.GetRawCatalog(ctx, models.ScreeningProviderOpenSanctions)
	if err != nil {
		return err
	}
	orgFullFiles, err := w.repo.ListContinuousScreeningLatestFullFiles(ctx, exec)
	if err != nil {
		return err
	}
	orgsWithNothingToScreen := orgsWithoutIndexNorFile(ctx, openSanctionsCatalog, orgFullFiles, activeConfigs)

	for _, provider := range models.ValidScreeningProviders {
		// Get datasets from screening provider and get only outdated datasets
		catalogs := openSanctionsCatalog
		if provider != models.ScreeningProviderOpenSanctions {
			catalogs, err = w.screeningProvider.GetRawCatalog(ctx, provider)
			if err != nil {
				return err
			}
		}
		loadedDatasets := getLoadedDataset(ctx, catalogs, provider)
		logger.DebugContext(ctx, "loaded dataset result", "provider", provider, "datasets", loadedDatasets)
		datasetsWithVersionRange, err := w.getOutdatedDatasets(ctx, exec, loadedDatasets)
		if err != nil {
			return err
		}
		if len(datasetsWithVersionRange) == 0 {
			logger.DebugContext(ctx, "No outdated datasets found, skip processing")
			continue
		}

		var blobInfos []deltaBlobInfo
		// Doesn't need to parallelize here. Much of case, we will have one catalog scope which groups datasets
		// datasetsWithVersionRange will be small (1 scope)
		// Inside a scope, we will have several versions to process
		for _, datasetWithRange := range datasetsWithVersionRange {
			resultBlobInfos, err := w.processDatasetVersion(
				ctx,
				provider,
				datasetWithRange,
			)
			if err != nil {
				return err
			}
			blobInfos = append(blobInfos, resultBlobInfos...)
		}

		// Since the datasets are processed, we can update the last processed version in DB and enqueue task for each org
		err = w.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
			for _, blobInfo := range blobInfos {
				datasetUpdate, err := w.repo.CreateContinuousScreeningDatasetUpdate(ctx, tx, models.CreateContinuousScreeningDatasetUpdate{
					DatasetName:   blobInfo.datasetName,
					Version:       blobInfo.version,
					DeltaFilePath: blobInfo.blobKey,
					TotalItems:    blobInfo.lines,
				})
				if err != nil {
					return err
				}
				// Custom lists are shared by all providers, but their version is recorded by the first pass that sees
				// it and skipped by the next ones: create the jobs of all configs now, whatever their provider.
				isCustomList := strings.HasPrefix(blobInfo.datasetName, models.CustomCatalogPrefix)
				for _, config := range activeConfigs {
					if !isCustomList && config.Provider != provider {
						continue
					}
					if _, skip := orgsWithNothingToScreen[config.OrgId]; skip {
						continue
					}
					ctx := utils.WithOrganizationInContext(ctx, config.OrgId)
					if err := w.checkFeatureAccess(ctx, config.OrgId); err != nil {
						logger.DebugContext(ctx, "Could not process delta files due to feature access check", "org_id", config.OrgId, "error", err)
						continue
					}

					update, err := w.repo.CreateContinuousScreeningUpdateJob(ctx, tx, models.CreateContinuousScreeningUpdateJob{
						Provider:        config.Provider,
						DatasetUpdateId: datasetUpdate.Id,
						ConfigId:        config.Id,
						OrgId:           config.OrgId,
					})
					if err != nil {
						return err
					}
					err = w.taskEnqueuer.EnqueueContinuousScreeningApplyDeltaFileTask(
						ctx,
						tx,
						config.OrgId,
						update.Id,
					)
					if err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	logger.DebugContext(ctx, "Successfully processed dataset updates")
	return nil
}

type datasetWithVersionRange struct {
	dataset     models.OpenSanctionsRawDataset
	fromVersion *string
	toVersion   string
}

// From datasets list, check if we know the dataset and save the last seen version in DB
func (w *ScanDatasetUpdatesWorker) getOutdatedDatasets(
	ctx context.Context,
	exec repositories.Executor,
	datasets []models.OpenSanctionsRawDataset,
) ([]datasetWithVersionRange, error) {
	logger := utils.LoggerFromContext(ctx)
	datasetsWithVersionRange := make([]datasetWithVersionRange, 0, len(datasets))

	// Check for each dataset if there is any update known in DB
	for _, dataset := range datasets {
		logger.DebugContext(ctx, "Checking dataset version", "dataset", dataset.Name, "version", dataset.Version)
		lastDatasetUpdate, err := w.repo.GetLastProcessedVersion(ctx, exec, dataset.Name)
		if err != nil {
			// Cold start for this dataset, save the version as the first one for the next run
			if errors.Is(err, models.NotFoundError) {
				logger.DebugContext(
					ctx,
					"No previous version found in DB, saving the current version",
					"dataset", dataset.Name,
					"version", dataset.Version,
				)
				datasetsWithVersionRange = append(
					datasetsWithVersionRange,
					datasetWithVersionRange{
						dataset:     dataset,
						fromVersion: nil,
						toVersion:   dataset.Version,
					},
				)
				continue
			}
			return nil, err
		}
		// Compare the lastVersion with the current version of dataset from catalog
		if lastDatasetUpdate.Version == dataset.Version {
			// No update
			logger.DebugContext(ctx, "Same version as saved in DB, do nothing")
			continue
		} else if lastDatasetUpdate.Version > dataset.Version {
			// This should not happen, log a warning and skip
			logger.WarnContext(
				ctx,
				"Dataset version is older than the last processed version, skip it",
				"dataset", dataset.Name,
				"last_version", lastDatasetUpdate.Version,
				"current_version", dataset.Version,
			)
			continue
		}
		if dataset.DeltaUrl == nil {
			// No delta url, skip processing
			logger.DebugContext(ctx, "No delta url for dataset, skip processing", "dataset", dataset.Name)
			continue
		}

		datasetsWithVersionRange = append(
			datasetsWithVersionRange,
			datasetWithVersionRange{
				dataset:     dataset,
				fromVersion: &lastDatasetUpdate.Version,
				toVersion:   dataset.Version,
			},
		)
	}

	return datasetsWithVersionRange, nil
}

// orgsWithoutIndexNorFile returns the organizations of the configs that have nothing to screen yet: no index
// loaded in the screening provider, and no full dataset file waiting to be indexed. Searching their index
// would fail with a 404 for every record of a delta file.
//
// An organization with a file but no index is not returned: it has entities to screen, and its index is late or
// temporarily missing. A dataset update is only scanned once, so skipping the organization here would lose the
// update for good. Its job is created and waits for the index instead.
func orgsWithoutIndexNorFile(
	ctx context.Context,
	catalog models.OpenSanctionsRawCatalog,
	fullFiles []models.ContinuousScreeningDatasetFile,
	configs []models.ContinuousScreeningConfig,
) map[uuid.UUID]struct{} {
	logger := utils.LoggerFromContext(ctx)

	orgsWithFile := make(map[uuid.UUID]struct{}, len(fullFiles))
	for _, file := range fullFiles {
		orgsWithFile[file.OrgId] = struct{}{}
	}

	orgs := make(map[uuid.UUID]struct{})
	for _, config := range configs {
		if isOrgIndexed(catalog, config.OrgId) {
			continue
		}
		if _, hasFile := orgsWithFile[config.OrgId]; hasFile {
			continue
		}
		if _, seen := orgs[config.OrgId]; seen {
			continue
		}
		orgs[config.OrgId] = struct{}{}
		logger.DebugContext(ctx, "Organization has no index and no dataset file yet, skipping its dataset update jobs",
			"org_id", config.OrgId, "dataset", orgCustomDatasetName(config.OrgId))
	}

	return orgs
}

// isOrgIndexed returns true when the organization's index is loaded in the screening provider. An organization can
// be listed in the catalog before it is indexed: only the index version tells.
func isOrgIndexed(catalog models.OpenSanctionsRawCatalog, orgId uuid.UUID) bool {
	dataset, found := catalog.Datasets[orgCustomDatasetName(orgId)]
	return found && dataset.IndexVersion != nil
}

// Helper to get detailed datasets info from catalog
// Filter out marble datasets
func getLoadedDataset(ctx context.Context, catalog models.OpenSanctionsRawCatalog, provider models.ScreeningProvider) []models.OpenSanctionsRawDataset {
	logger := utils.LoggerFromContext(ctx)
	loadedDataset := append(catalog.Current, catalog.Outdated...)
	datasetList := make([]models.OpenSanctionsRawDataset, 0, len(loadedDataset))
	for _, dataset := range loadedDataset {
		d, ok := catalog.Datasets[dataset]
		if !ok {
			logger.WarnContext(ctx, "Loaded dataset is not present in catalog dataset, ignore it", "dataset", dataset)
			continue
		}
		if dataset == "lexisnexis" && provider != "lexisnexis" && !strings.HasPrefix(dataset, models.CustomCatalogPrefix) {
			continue
		}
		if dataset != "lexisnexis" && !strings.HasPrefix(dataset, models.CustomCatalogPrefix) && provider == "lexisnexis" {
			continue
		}
		if slices.Contains(d.Tags, MarbleContinuousScreeningTag) {
			// Skip marble datasets
			continue
		}

		datasetList = append(datasetList, d)
	}

	return datasetList
}

func (w *ScanDatasetUpdatesWorker) processDatasetVersion(
	ctx context.Context,
	provider models.ScreeningProvider,
	d datasetWithVersionRange,
) ([]deltaBlobInfo, error) {
	logger := utils.LoggerFromContext(ctx)

	var token *string

	switch provider {
	case models.ScreeningProviderLexisNexis:
		if tok := w.screeningConfig.DownloadToken(models.ScreeningProviderLexisNexis); tok != "" {
			token = new(tok)
		}
	}

	versions, err := w.getDeltaList(ctx, d, token)
	if err != nil {
		return nil, err
	}
	logger.DebugContext(ctx, "Fetched delta list", "delta_versions", versions)

	filteredVersions := slices.DeleteFunc(versions, func(record deltaRecord) bool {
		// Keep versions within (fromVersion, toVersion]
		if d.fromVersion != nil && record.version <= *d.fromVersion {
			return true
		}
		if record.version > d.toVersion {
			return true
		}
		return false
	})

	// Cold start (no previously stored version): only process the most recent delta.
	// Avoids replaying the full delta history on first run, which would be expensive and is
	// not useful — we just want to register the dataset and start tracking updates going forward.
	if d.fromVersion == nil && len(filteredVersions) > 1 {
		slices.SortFunc(filteredVersions, func(a, b deltaRecord) int {
			return cmp.Compare(a.version, b.version)
		})
		filteredVersions = filteredVersions[len(filteredVersions)-1:]
	}

	// Channel to collect results from concurrent downloads
	// Use buffered channel to avoid goroutines blocking
	blobInfoResultsChan := make(chan deltaBlobInfo, len(filteredVersions))

	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(MaxConcurrentDatasetUpdates)

	for _, version := range filteredVersions {
		group.Go(func() error {
			logger.DebugContext(ctx, "Processing delta file for dataset update",
				"dataset", d.dataset.Name,
				"version", version.version,
				"url", version.url,
			)
			blobInfo, err := w.downloadDeltaFileAndSaveInBlob(ctx, version, token)
			if err != nil {
				logger.WarnContext(
					ctx,
					"Failed to download delta file and save in blob",
					"dataset", d.dataset.Name,
					"version", version.version,
					"error", err,
				)
				return err
			}
			blobInfoResultsChan <- blobInfo
			logger.DebugContext(ctx, "Finished processing delta file for dataset update",
				"dataset", d.dataset.Name,
				"version", version.version,
			)
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		close(blobInfoResultsChan)
		return nil, err
	}
	close(blobInfoResultsChan)

	// Convert channel results to slice
	blobInfos := make([]deltaBlobInfo, 0, len(filteredVersions))
	for result := range blobInfoResultsChan {
		blobInfos = append(blobInfos, result)
	}

	return blobInfos, nil
}

func (w *ScanDatasetUpdatesWorker) checkFeatureAccess(ctx context.Context, orgId uuid.UUID) error {
	features, err := w.featureAccessReader.GetOrganizationFeatureAccess(ctx, orgId, nil)
	if err != nil {
		return errors.Wrap(err, "could not check feature access")
	}

	if !features.ContinuousScreening.IsAllowed() {
		return errors.Wrap(models.ForbiddenError, "continuous screening feature is not allowed")
	}

	return nil
}

type newlineCountingWriter struct {
	writer io.Writer
	count  int
}

func (w *newlineCountingWriter) Write(p []byte) (n int, err error) {
	n, err = w.writer.Write(p)
	if err != nil {
		return n, err
	}
	w.count += bytes.Count(p[:n], []byte("\n"))
	return n, nil
}

type deltaBlobInfo struct {
	lines       int
	datasetName string
	version     string
	blobKey     string
}

func (w *ScanDatasetUpdatesWorker) downloadDeltaFileAndSaveInBlob(ctx context.Context, version deltaRecord, token *string) (deltaBlobInfo, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", version.url, nil)
	if err != nil {
		return deltaBlobInfo{}, err
	}

	if token != nil {
		req.Header.Set("authorization", "Token "+*token)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return deltaBlobInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return deltaBlobInfo{}, errors.Newf("failed to download delta file, status code: %d", resp.StatusCode)
	}

	key := fmt.Sprintf("%s/%s/%s.ndjson", ProviderUpdatesFolderName, version.datasetName, version.version)
	writer, err := w.blobRepo.OpenStream(
		ctx,
		w.bucketUrl,
		key,
		key,
	)
	if err != nil {
		return deltaBlobInfo{}, err
	}
	defer writer.Close()

	nlWriter := &newlineCountingWriter{writer: writer}

	_, err = io.Copy(nlWriter, resp.Body)
	if err != nil {
		return deltaBlobInfo{}, err
	}

	logger := utils.LoggerFromContext(ctx)
	logger.DebugContext(ctx, "Downloaded and saved delta file to blob",
		"dataset", version.datasetName,
		"version", version.version,
		"lines", nlWriter.count,
	)
	return deltaBlobInfo{
		lines:       nlWriter.count,
		datasetName: version.datasetName,
		version:     version.version,
		blobKey:     key,
	}, nil
}

type deltaRecord struct {
	datasetName string
	version     string
	url         string
}

func (w *ScanDatasetUpdatesWorker) getDeltaList(ctx context.Context,
	datasetWithRange datasetWithVersionRange, token *string,
) ([]deltaRecord, error) {
	if datasetWithRange.dataset.DeltaUrl == nil {
		// Should not happen
		return nil, errors.New("delta url is nil")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", *datasetWithRange.dataset.DeltaUrl, nil)
	if err != nil {
		return nil, err
	}

	if token != nil {
		req.Header.Set("authorization", "Token "+*token)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, errors.Newf("failed to download delta file, status code: %d", resp.StatusCode)
	}
	var deltaList httpmodels.HTTPOpenSanctionDeltaList
	if err := json.NewDecoder(resp.Body).Decode(&deltaList); err != nil {
		return nil, err
	}

	records := make([]deltaRecord, 0, len(deltaList.Versions))
	for version, url := range deltaList.Versions {
		records = append(records, deltaRecord{
			datasetName: datasetWithRange.dataset.Name,
			version:     version,
			url:         url,
		})
	}
	return records, nil
}
