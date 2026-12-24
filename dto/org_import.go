package dto

import (
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/google/uuid"
)

type ArchetypeDto struct {
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	AppVersion  string `json:"app_version,omitempty"`
}

type ArchetypesDto struct {
	Archetypes []ArchetypeDto `json:"archetypes"`
}

func AdaptArchetypeDto(a models.ArchetypeInfo) ArchetypeDto {
	return ArchetypeDto{
		Name:        a.Name,
		Label:       a.Label,
		Description: a.Description,
		AppVersion:  a.AppVersion,
	}
}

func AdaptArchetypesDto(archetypes []models.ArchetypeInfo) ArchetypesDto {
	return ArchetypesDto{
		Archetypes: pure_utils.Map(archetypes, AdaptArchetypeDto),
	}
}

type ArchetypeApplyDto struct {
	Name    string       `json:"name" binding:"required"`
	OrgName string       `json:"org_name" binding:"required_with=Admins"`
	Admins  []CreateUser `json:"admins" binding:"required_with=OrgName,omitempty,min=1"`
}

type OrgImportMetadata struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	AppVersion  string `json:"app_version"`
}

type OrgImport struct {
	Metadata OrgImportMetadata `json:"metadata"`

	Org         ImportOrg          `json:"org" binding:"required"`
	Admins      []CreateUser       `json:"admins"`
	DataModel   ImportDataModel    `json:"data_model"`
	Scenarios   []ImportScenario   `json:"scenarios"`
	Tags        []ImportTag        `json:"tags"`
	CustomLists []ImportCustomList `json:"custom_lists"`
	Inboxes     []InboxDto         `json:"inboxes"`
	Workflows   []ImportWorkflow   `json:"workflows"`

	ContinuousScreeningConfigs []ImportContinuousScreeningConfig `json:"continuous_screening_configs,omitempty"`
	Scoring                    *ImportScoring                    `json:"scoring,omitempty"`
	AiSettings                 *AiSettingDto                     `json:"ai_settings,omitempty"`

	Seeds ImportSeeds `json:"seeds"`
}

type ImportOrg struct {
	Name string `json:"name" binding:"required"`
	UpdateOrganizationBodyDto
}

type ImportDataModel struct {
	Tables            []Table                                  `json:"tables"`
	Links             []LinkToSingle                           `json:"links"`
	Pivots            []PivotMetadata                          `json:"pivots"`
	NavigationOptions map[string][]CreateNavigationOptionInput `json:"navigation_options"`
	// Display options, keyed by table ID.
	Options map[string]ImportDataModelOptions `json:"options,omitempty"`
}

type ImportDataModelOptions struct {
	DisplayedFields []string `json:"displayed_fields"`
	FieldOrder      []string `json:"field_order"`
}

type ImportTag struct {
	CreateTagBody

	Id string `json:"id"`
}

type ImportCustomList struct {
	CustomList

	Values []string `json:"values"`
	// The list is soft-deleted, and exported because the configuration still reads it.
	Deleted bool `json:"deleted,omitempty"`
}

type ImportScenario struct {
	Scenario  ScenarioDto              `json:"scenario"`
	Iteration ScenarioIterationBodyDto `json:"iteration"`
	// The iteration is imported without being committed nor published.
	Draft bool `json:"draft,omitempty"`
	// Keyed by the ID of the screening config. Kept apart from ScreeningConfig, which is also the
	// DTO of the API.
	ScreeningConfigExtras map[string]ImportScreeningConfigExtras `json:"screening_config_extras,omitempty"`
}

type ImportScreeningConfigExtras struct {
	Weights map[string]float64 `json:"weights,omitzero"`
	// ScreeningConfig omits an empty list of datasets, which differs from no list at all.
	EmptyDatasets bool `json:"empty_datasets,omitempty"`
}

// ImportContinuousScreeningConfig is an enabled continuous screening config. The monitored objects
// and the results are data, which is not exported.
type ImportContinuousScreeningConfig struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	InboxId     uuid.UUID `json:"inbox_id"`
	// Datasets and filters only make sense for this provider.
	Provider       models.ScreeningProvider      `json:"provider"`
	ObjectTypes    []string                      `json:"object_types"`
	Algorithm      string                        `json:"algorithm"`
	Datasets       []string                      `json:"datasets"`
	Filters        models.ScreeningConfigFilters `json:"filters"`
	MatchThreshold int                           `json:"match_threshold"`
	MatchLimit     int                           `json:"match_limit"`
	Weights        map[string]float64            `json:"weights"`
}

// The scoring DTOs are defined here because dto/scoring imports this package.
type ImportScoring struct {
	Settings *ImportScoringSettings `json:"settings,omitempty"`
	// At most one per record type: the committed one, else the draft.
	Rulesets []ImportScoringRuleset `json:"rulesets"`
}

type ImportScoringSettings struct {
	MaxRiskLevel int `json:"max_risk_level"`
}

type ImportScoringRuleset struct {
	RecordType             string              `json:"record_type"`
	Name                   string              `json:"name"`
	Description            string              `json:"description"`
	Thresholds             []int               `json:"thresholds"`
	CooldownSeconds        int                 `json:"cooldown_seconds"`
	ScoringIntervalSeconds int                 `json:"scoring_interval_seconds"`
	Draft                  bool                `json:"draft,omitempty"`
	Rules                  []ImportScoringRule `json:"rules"`
}

type ImportScoringRule struct {
	StableId    uuid.UUID `json:"stable_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	RiskType    string    `json:"risk_type"`
	Ast         NodeDto   `json:"ast"`
}

type OrgImportResultDto struct {
	OrgId    uuid.UUID             `json:"org_id"`
	Warnings []OrgImportWarningDto `json:"warnings"`
}

type OrgImportWarningDto struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func AdaptOrgImportResultDto(result models.OrgImportResult) OrgImportResultDto {
	return OrgImportResultDto{
		OrgId: result.OrgId,
		Warnings: pure_utils.Map(result.Warnings, func(w models.OrgImportWarning) OrgImportWarningDto {
			return OrgImportWarningDto{Code: w.Code, Message: w.Message}
		}),
	}
}

type ImportWorkflow struct {
	WorkflowRuleDto

	ScenarioId uuid.UUID              `json:"scenario_id"`
	Conditions []WorkflowConditionDto `json:"conditions"`
	Actions    []WorkflowActionDto    `json:"actions"`
}

type ImportSeeds struct {
	Ingestion map[string]ImportSeedsIngestion `json:"ingestion"`
	Decisions map[string]int                  `json:"decisions"`
}

type ImportSeedsIngestion struct {
	Table  string                      `json:"table"`
	Count  int                         `json:"count"`
	Fields map[string]ImportSeedsField `json:"fields"`
}

type ImportSeedsField struct {
	Ref        string    `json:"ref"`
	Constant   any       `json:"constant"`
	Enum       []any     `json:"enum"`
	IntRange   []int     `json:"int_range"`
	FloatRange []float64 `json:"float_range"`
	Generator  string    `json:"generator"`
	Cast       string    `json:"cast"`
}
