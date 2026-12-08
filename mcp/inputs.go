package mcp

import (
	"time"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/analytics"
	"github.com/cockroachdb/errors"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
)

type Scenario struct {
	Id                string `json:"id"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	TriggerObjectType string `json:"trigger_object_type"`
	LatestVersion     *int   `json:"latest_version"`
	Archived          bool   `json:"archived"`
}

func AdaptScenario(s models.Scenario) Scenario {
	return Scenario{
		Id:                s.Id,
		Name:              s.Name,
		Description:       s.Description,
		TriggerObjectType: s.TriggerObjectType,
		LatestVersion:     s.LatestVersion,
		Archived:          s.Archived,
	}
}

type DimensionsInput struct {
	ScenarioId string `json:"scenario_id" jsonschema:"scenario id, as returned by list_scenarios"`
	Start      string `json:"start" jsonschema:"start of the period, RFC 3339 (e.g. 2026-01-01T00:00:00Z)"`
	End        string `json:"end" jsonschema:"end of the period, RFC 3339, must be after start"`
}

func (i DimensionsInput) ToRequest() (dto.AnalyticsAvailableFiltersRequest, error) {
	scenarioId, start, end, err := parseScenarioRange(i.ScenarioId, i.Start, i.End)
	if err != nil {
		return dto.AnalyticsAvailableFiltersRequest{}, err
	}

	return dto.AnalyticsAvailableFiltersRequest{Start: start, End: end, ScenarioId: scenarioId}, nil
}

type AnalyticsQueryInput struct {
	ScenarioId       string                        `json:"scenario_id" jsonschema:"scenario id, as returned by list_scenarios"`
	Start            string                        `json:"start" jsonschema:"start of the period, RFC 3339 (e.g. 2026-01-01T00:00:00Z)"`
	End              string                        `json:"end" jsonschema:"end of the period, RFC 3339, must be after start"`
	Timezone         string                        `json:"timezone,omitempty" jsonschema:"IANA timezone used to bucket days, defaults to UTC"`
	ScenarioVersions []int                         `json:"scenario_versions,omitempty" jsonschema:"restrict to these scenario versions (all versions if empty)"`
	Filters          []analytics.QueryObjectFilter `json:"filters,omitempty" jsonschema:"filters on dimensions returned by get_analytics_dimensions. source is trigger_object or ingested_data, op is one of = != > >= < <= in, values has one element (several for in)"`
}

// The inferred schema types slices as ["null","array"] and []any items as `true`, which some MCP clients reject.
// Absent, null and [] mean the same thing here, so plain arrays are enough.
var analyticsQueryInputSchema = func() *jsonschema.Schema {
	s, err := jsonschema.For[AnalyticsQueryInput](nil)
	if err != nil {
		panic(err)
	}
	filters := s.Properties["filters"]
	values := filters.Items.Properties["values"]
	for _, arr := range []*jsonschema.Schema{s.Properties["scenario_versions"], filters, values} {
		arr.Type, arr.Types = "array", nil
	}
	values.Items = &jsonschema.Schema{AnyOf: []*jsonschema.Schema{{Type: "string"}, {Type: "number"}, {Type: "boolean"}}}
	return s
}()

func (i AnalyticsQueryInput) ToFilters(orgId uuid.UUID) (dto.AnalyticsQueryFilters, error) {
	scenarioId, start, end, err := parseScenarioRange(i.ScenarioId, i.Start, i.End)
	if err != nil {
		return dto.AnalyticsQueryFilters{}, err
	}

	filters := dto.AnalyticsQueryFilters{
		OrgId:            orgId,
		TimezoneName:     i.Timezone,
		Start:            start,
		End:              end,
		ScenarioId:       scenarioId,
		ScenarioVersions: i.ScenarioVersions,
		Fields:           i.Filters,
	}
	if filters.TimezoneName == "" {
		filters.TimezoneName = "UTC"
	}

	if err := filters.Validate(); err != nil {
		return dto.AnalyticsQueryFilters{}, errors.Wrap(models.BadParameterError, err.Error())
	}

	return filters, nil
}

func parseScenarioRange(scenarioId, start, end string) (uuid.UUID, time.Time, time.Time, error) {
	id, err := uuid.Parse(scenarioId)
	if err != nil {
		return uuid.Nil, time.Time{}, time.Time{}, errors.Wrap(models.BadParameterError, "scenario_id must be a UUID")
	}

	startTime, err := time.Parse(time.RFC3339, start)
	if err != nil {
		return uuid.Nil, time.Time{}, time.Time{}, errors.Wrap(models.BadParameterError, "start must be an RFC 3339 date")
	}

	endTime, err := time.Parse(time.RFC3339, end)
	if err != nil {
		return uuid.Nil, time.Time{}, time.Time{}, errors.Wrap(models.BadParameterError, "end must be an RFC 3339 date")
	}

	// Without this check, the partition pushdown filter is skipped and every file of the organization is read.
	if !startTime.Before(endTime) {
		return uuid.Nil, time.Time{}, time.Time{}, errors.Wrap(models.BadParameterError, "start must be before end")
	}

	return id, startTime, endTime, nil
}
