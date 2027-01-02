package models

import "github.com/google/uuid"

// Codes of the import warnings are part of the API contract.
const (
	OrgImportWarningScenarioImportedAsDraft = "scenario_imported_as_draft"
	OrgImportWarningCaptionFieldIgnored     = "caption_field_ignored"
	OrgImportWarningInboxEscalationIgnored  = "inbox_escalation_ignored"
	OrgImportWarningIgnoreListIgnored       = "screening_ignore_list_ignored"

	OrgImportWarningContinuousScreeningNotAllowed       = "continuous_screening_feature_not_allowed"
	OrgImportWarningContinuousScreeningProviderMismatch = "continuous_screening_provider_mismatch"
	OrgImportWarningScoringNotAllowed                   = "scoring_feature_not_allowed"
	OrgImportWarningContinuousScreeningInvalid          = "continuous_screening_config_invalid"
	OrgImportWarningScoringRulesetInvalid               = "scoring_ruleset_invalid"
	OrgImportWarningAiSettingsReplaced                  = "ai_settings_replaced"
)

// OrgImportWarning reports a part of the imported file which could not be reproduced as is.
type OrgImportWarning struct {
	Code    string
	Message string
}

type OrgImportResult struct {
	OrgId    uuid.UUID
	Warnings []OrgImportWarning
}
