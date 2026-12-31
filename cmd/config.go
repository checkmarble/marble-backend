package cmd

import (
	"errors"
	"time"

	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/usecases/continuous_screening"
)

type CompiledConfig struct {
	Version         string
	SegmentWriteKey string
}

type ServerConfig struct {
	batchIngestionMaxSize        int
	caseManagerBucket            string
	ingestionBucketUrl           string
	offloadingBucketUrl          string
	analyticsBucketUrl           string
	jwtSigningKey                string
	jwtSigningKeyFile            string
	sentryDsn                    string
	telemetryExporter            string
	otelSamplingRates            string
	similarityThreshold          float64
	enableTracing                bool
	continuousScreeningBucketUrl string
	csServeFilesDirectly         bool
}

func (config ServerConfig) Validate() error {
	if config.similarityThreshold < 0 || config.similarityThreshold > 1 {
		return errors.New("similarityThreshold must be between 0 and 1")
	}
	return nil
}

type WorkerConfig struct {
	deltaSearchRates             continuous_screening.DeltaSearchRates
	queueWorkers                 usecases.OrganizationQueueWorkers
	appName                      string
	env                          string
	failedWebhooksRetryPageSize  int
	ingestionBucketUrl           string
	analyticsBucket              string
	loggingFormat                string
	sentryDsn                    string
	cloudRunProbePort            string
	caseReviewTimeout            time.Duration
	sarGenerationTimeout         time.Duration
	sarGenerationParallelism     int
	sarGenerationTraceBucket     string
	caseManagerBucket            string
	telemetryExporter            string
	otelSamplingRates            string
	enablePrometheus             bool
	enableTracing                bool
	ScanDatasetUpdatesInterval   time.Duration
	CreateFullDatasetInterval    time.Duration
	GraphBuildInterval           time.Duration
	continuousScreeningBucketUrl string
	csIndexingMonitorInterval    time.Duration
	csIndexingAlertThreshold     time.Duration
}
