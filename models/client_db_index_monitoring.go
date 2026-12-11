package models

// ClientDbIndexStatus is derived from PostgreSQL's catalog: an index being built concurrently is "in progress"
// even though PostgreSQL also flags it as not valid, so in progress takes precedence over failed.
type ClientDbIndexStatus string

const (
	ClientDbIndexStatusValid      ClientDbIndexStatus = "valid"
	ClientDbIndexStatusInProgress ClientDbIndexStatus = "in_progress"
	ClientDbIndexStatusFailed     ClientDbIndexStatus = "failed"
)

// ClientDbIndex is any index found in an organization's client schema, including ones Marble did not create.
type ClientDbIndex struct {
	Name       string
	TableName  string
	Definition string
	IsUnique   bool
	Status     ClientDbIndexStatus
	// Phase and PercentDone are only set while the index is in progress.
	Phase       *string
	PercentDone *float64
	SizeBytes   int64
	// Scans is pg_stat_user_indexes.idx_scan: cumulative since the last statistics reset.
	Scans int64
}
