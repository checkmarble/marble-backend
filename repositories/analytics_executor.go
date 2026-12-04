package repositories

import (
	"context"
	"database/sql"
	"reflect"
	"strings"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/cockroachdb/errors"
	"github.com/duckdb/duckdb-go/v2"
)

type AnalyticsExecutor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type DuckDbExecutor struct {
	db *sql.DB
}

func NewDuckDbExecutor(db *sql.DB) DuckDbExecutor {
	return DuckDbExecutor{
		db: db,
	}
}

func (e DuckDbExecutor) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return e.db.QueryContext(ctx, query, args...)
}

func (e DuckDbExecutor) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return e.db.QueryRowContext(ctx, query, args...)
}

func (e DuckDbExecutor) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return e.db.ExecContext(ctx, query, args...)
}

func AnalyticsScanStruct[T any](ctx context.Context, exec AnalyticsExecutor, query squirrel.SelectBuilder) ([]T, error) {
	sql, args, err := query.ToSql()
	if err != nil {
		if IsDuckDBNoFilesError(err) {
			return make([]T, 0), nil
		}

		return nil, err
	}

	return AnalyticsRawScanStruct[T](ctx, exec, sql, args...)
}

func AnalyticsRawScanStruct[T any](ctx context.Context, exec AnalyticsExecutor, sql string, args ...any) ([]T, error) {
	tmp := *new(T)

	rt := reflect.TypeOf(tmp)
	rv := reflect.ValueOf(&tmp).Elem()
	ptrs := make([]any, rt.NumField())

	for idx := range rt.NumField() {
		ptrs[idx] = rv.Field(idx).Addr().Interface()
	}

	rows, err := exec.QueryContext(ctx, sql, args...)
	if err != nil {
		if IsDuckDBNoFilesError(err) {
			return make([]T, 0), nil
		}

		return nil, err
	}

	defer rows.Close()

	results := make([]T, 0)

	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}

		results = append(results, tmp)
	}

	return results, rows.Err()
}

// AnalyticsInputError returns a sanitized BadParameterError when the DuckDB error is caused by the query input,
// nil otherwise. The original message is dropped on purpose: DuckDB errors can expose connection secrets.
func AnalyticsInputError(err error) error {
	derr := &duckdb.Error{}
	if !errors.As(err, &derr) {
		return nil
	}

	switch derr.Type {
	case duckdb.ErrorTypeBinder:
		return errors.Wrap(models.BadParameterError,
			"a filter references an unknown field, call get_analytics_dimensions to list the available ones")
	case duckdb.ErrorTypeConversion, duckdb.ErrorTypeMismatchType:
		return errors.Wrap(models.BadParameterError, "a filter value does not match the type of its field")
	}

	return nil
}

func IsDuckDBNoFilesError(err error) bool {
	derr := &duckdb.Error{}

	if errors.As(err, &derr) && derr.Type == duckdb.ErrorTypeIO && strings.Contains(derr.Msg, "No files found") {
		return true
	}

	return false
}
