package models

import (
	"time"

	"github.com/google/uuid"
	"github.com/guregu/null/v5"
)

type CaseEvent struct {
	Id             string
	OrgId          uuid.UUID
	CaseId         string
	UserId         null.String
	CreatedAt      time.Time
	EventType      CaseEventType
	AdditionalNote string
	ResourceId     string
	ResourceType   CaseEventResourceType
	NewValue       string
	PreviousValue  string
}

type CaseEventType string

const (
	CaseCommentAdded         CaseEventType = "comment_added"
	CaseCreated              CaseEventType = "case_created"
	CaseFileAdded            CaseEventType = "file_added"
	CaseInboxChanged         CaseEventType = "inbox_changed"
	CaseNameUpdated          CaseEventType = "name_updated"
	CaseRuleSnoozeCreated    CaseEventType = "rule_snooze_created"
	CaseStatusUpdated        CaseEventType = "status_updated"
	CaseOutcomeUpdated       CaseEventType = "outcome_updated"
	CaseTagsUpdated          CaseEventType = "tags_updated"
	CaseAssigned             CaseEventType = "case_assigned"
	SarCreated               CaseEventType = "sar_created"
	SarDeleted               CaseEventType = "sar_deleted"
	SarStatusChanged         CaseEventType = "sar_status_changed"
	SarFileUploaded          CaseEventType = "sar_file_uploaded"
	ScreeningReviewed        CaseEventType = "sanction_check_reviewed"
	ScreeningMatchReviewed   CaseEventType = "screening_match_reviewed"
	ScreeningMatchCommented  CaseEventType = "screening_match_commented"
	DecisionAdded            CaseEventType = "decision_added"
	DecisionReviewed         CaseEventType = "decision_reviewed"
	CaseSnoozed              CaseEventType = "case_snoozed"
	CaseUnsnoozed            CaseEventType = "case_unsnoozed"
	CaseEscalated            CaseEventType = "case_escalated"
	CaseEntityAnnotated      CaseEventType = "entity_annotated"
	ContinuousScreeningAdded CaseEventType = "continuous_screening_added"
	CaseEntityAdded          CaseEventType = "entity_added"
	CaseEntityRemoved        CaseEventType = "entity_removed"

	// Life cycle of a SAR (SAR generation), separate from the legacy SAR
	// report events above. NewValue: the format key (created), the note (sent
	// for review), the comment (sent back) or the reason (cancelled).
	SarDeclarationCreated       CaseEventType = "sar_declaration_created"
	SarDeclarationSentForReview CaseEventType = "sar_declaration_sent_for_review"
	SarDeclarationRecalled      CaseEventType = "sar_declaration_recalled"
	SarDeclarationSentBack      CaseEventType = "sar_declaration_sent_back"
	SarDeclarationFiled         CaseEventType = "sar_declaration_filed"
	SarDeclarationCancelled     CaseEventType = "sar_declaration_cancelled"
)

type CaseEventResourceType string

const (
	DecisionResourceType                 CaseEventResourceType = "decision"
	ContinuousScreeningResourceType      CaseEventResourceType = "continuous_screening"
	ContinuousScreeningMatchResourceType CaseEventResourceType = "continuous_screening_match"
	ScreeningMatchResourceType           CaseEventResourceType = "screening_match"
	CaseTagResourceType                  CaseEventResourceType = "case_tag"
	CaseFileResourceType                 CaseEventResourceType = "case_file"
	RuleSnoozeResourceType               CaseEventResourceType = "rule_snooze"
	SarResourceType                      CaseEventResourceType = "sar"
	AnnotationResourceType               CaseEventResourceType = "annotation"
	CaseManualEntityResourceType         CaseEventResourceType = "case_manual_entity"
	SarDeclarationResourceType           CaseEventResourceType = "sar_declaration"
)

type CaseCommentEvent struct {
	Id        string
	UserId    null.String
	CreatedAt time.Time
	Comment   string
}

type CreateCaseEventAttributes struct {
	OrgId          uuid.UUID
	CaseId         string
	UserId         *string
	EventType      CaseEventType
	AdditionalNote *string
	ResourceId     *string
	ResourceType   *CaseEventResourceType
	NewValue       *string
	PreviousValue  *string
}
