package sargen

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// CaseEventWriter records the case events of the SAR life cycle.
type CaseEventWriter interface {
	CreateCaseEvent(ctx context.Context, exec repositories.Executor,
		attrs models.CreateCaseEventAttributes) (models.CaseEvent, error)
}

// MaxTransitionNoteLength bounds the note sent for review, the comment sent
// back and the cancel reason, in characters.
const MaxTransitionNoteLength = 2000

type transitionRule struct {
	from      []models.SarDeclarationStatus
	to        models.SarDeclarationStatus
	needsNote bool // a comment (send back) or a reason (cancel) is required
	event     models.CaseEventType
}

var transitionRules = map[models.SarDeclarationAction]transitionRule{
	models.SarActionSendForReview: {
		from:  []models.SarDeclarationStatus{models.SarStatusPending},
		to:    models.SarStatusInReview,
		event: models.SarDeclarationSentForReview,
	},
	models.SarActionRecall: {
		from:  []models.SarDeclarationStatus{models.SarStatusInReview},
		to:    models.SarStatusPending,
		event: models.SarDeclarationRecalled,
	},
	models.SarActionSendBack: {
		from:      []models.SarDeclarationStatus{models.SarStatusInReview},
		to:        models.SarStatusPending,
		needsNote: true,
		event:     models.SarDeclarationSentBack,
	},
	// Marking as filed goes through File, which takes the filing details.
	models.SarActionFile: {
		from:  []models.SarDeclarationStatus{models.SarStatusPending, models.SarStatusInReview},
		to:    models.SarStatusFiled,
		event: models.SarDeclarationFiled,
	},
	models.SarActionCancel: {
		from:      []models.SarDeclarationStatus{models.SarStatusPending, models.SarStatusInReview},
		to:        models.SarStatusCancelled,
		needsNote: true,
		event:     models.SarDeclarationCancelled,
	},
}

// servedActions are the actions this backend performs, in the order
// allowed_actions lists them.
var servedActions = []models.SarDeclarationAction{
	models.SarActionSendForReview,
	models.SarActionRecall,
	models.SarActionSendBack,
	models.SarActionFile,
	models.SarActionCancel,
}

// allowedActions lists the actions the SAR's state allows. Any user with
// access to the case may make them until the validation permission exists.
func allowedActions(status models.SarDeclarationStatus) []models.SarDeclarationAction {
	out := []models.SarDeclarationAction{}
	for _, a := range servedActions {
		if slices.Contains(transitionRules[a].from, status) {
			out = append(out, a)
		}
	}
	return out
}

func statusLabel(s models.SarDeclarationStatus) string {
	return strings.ReplaceAll(string(s), "_", " ")
}

// requirePending refuses a change of a SAR that is not Pending: once sent for
// review, filed or cancelled, its content, selection, questions and jobs are
// read-only.
func requirePending(d models.SarDeclaration) error {
	if d.Status == models.SarStatusPending {
		return nil
	}
	return models.NewSarErrorf(models.ConflictError, models.SarCodeLocked,
		"this SAR is %s: it can no longer be changed", statusLabel(d.Status))
}

// requireExportable refuses an export of a SAR that is filed or cancelled; a
// SAR in review can still be exported (exporting does not change it).
func requireExportable(d models.SarDeclaration) error {
	if d.Status.IsCurrent() {
		return nil
	}
	return models.NewSarErrorf(models.ConflictError, models.SarCodeLocked,
		"this SAR is %s: it can no longer be exported", statusLabel(d.Status))
}

// Transition moves a SAR to a new state: send for review, recall, send back or
// cancel (marking as filed is File). Checks, under the row lock: case access,
// no active job (ErrGenerationInProgress), the version
// (models.ErrSarVersionConflict) and the current state
// (sar_transition_not_allowed). A send back needs a comment and a cancel a
// reason (400). The version does not change; the transition and its case event
// are recorded with the new state.
func (uc *Usecase) Transition(ctx context.Context, id uuid.UUID, version int,
	action models.SarDeclarationAction, note string,
) (core.DeclarationState, error) {
	rule, ok := transitionRules[action]
	if !ok || action == models.SarActionFile {
		return core.DeclarationState{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
			"unknown action: %s", action)
	}
	note = strings.TrimSpace(note)
	if rule.needsNote && note == "" {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"a comment is required")
	}
	if utf8.RuneCountInString(note) > MaxTransitionNoteLength {
		return core.DeclarationState{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
			"the comment is longer than %d characters", MaxTransitionNoteLength)
	}
	return uc.transition(ctx, id, version, action, func(tx repositories.Transaction, d *models.SarDeclaration) (recordedTransition, error) {
		if uc.requireConfidenceRatings && action == models.SarActionSendForReview {
			if err := uc.checkRatingsFor(ctx, tx, *d, models.SarRatingRoleAnalyst); err != nil {
				return recordedTransition{}, err
			}
		}
		now := uc.now().UTC().Truncate(time.Microsecond)
		switch action {
		case models.SarActionSendForReview:
			d.SubmittedAt, d.SubmittedBy = &now, actorId(ctx)
		case models.SarActionCancel:
			d.CancelledAt, d.CancelledBy, d.CancelReason = &now, actorId(ctx), &note
		}
		return recordedTransition{note: note, eventValue: note, at: now}, nil
	})
}

// recordedTransition is what an action records besides the state change: the
// transition's note and export, the case event's value and the time.
type recordedTransition struct {
	note       string
	exportId   *uuid.UUID
	eventValue string
	at         time.Time
}

// transition runs action on the SAR in one transaction. Under the row lock it
// checks case access, no active job, the version and that the current state
// allows the action, then lets apply check the rest and set the columns of
// the new state on d. It saves the new state with its transition and case
// event and returns the state read back in the transaction.
func (uc *Usecase) transition(ctx context.Context, id uuid.UUID, version int, action models.SarDeclarationAction,
	apply func(tx repositories.Transaction, d *models.SarDeclaration) (recordedTransition, error),
) (core.DeclarationState, error) {
	rule := transitionRules[action]
	exec := uc.executorFactory.NewExecutor()
	// Fail early (404 / 403) before taking the row lock.
	if _, err := uc.loadDeclaration(ctx, exec, id); err != nil {
		return core.DeclarationState{}, err
	}
	var state core.DeclarationState
	err := uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		d, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, d); err != nil {
			return err
		}
		if err := uc.requireNoActiveJob(ctx, tx, id); err != nil {
			return err
		}
		if d.Version != version {
			return models.ErrSarVersionConflict
		}
		if !slices.Contains(rule.from, d.Status) {
			return models.NewSarErrorf(models.ConflictError, models.SarCodeTransitionNotAllowed,
				"this SAR is %s: this action is not possible", statusLabel(d.Status))
		}
		from := d.Status
		rec, err := apply(tx, &d)
		if err != nil {
			return err
		}
		d.Status = rule.to
		t := models.SarDeclarationTransition{
			Id:            pure_utils.NewId(),
			DeclarationId: d.Id,
			Action:        action,
			FromStatus:    from,
			ToStatus:      rule.to,
			ActorId:       actorId(ctx),
			Note:          rec.note,
			ExportId:      rec.exportId,
			CreatedAt:     rec.at,
		}
		if err := uc.repository.UpdateSarDeclarationStatus(ctx, tx, d, t); err != nil {
			return err
		}
		if err := uc.recordCaseEvent(ctx, tx, d, rule.event, rec.eventValue); err != nil {
			return err
		}
		// Read back in the transaction: once committed, the call succeeds.
		saved, err := uc.repository.GetSarDeclaration(ctx, tx, id)
		if err != nil {
			return err
		}
		state, err = uc.buildState(ctx, tx, saved)
		return err
	})
	if err != nil {
		return core.DeclarationState{}, err
	}
	return state, nil
}

// checkRatingsFor refuses (sar_ratings_incomplete) while role has not rated
// every section of the SAR's format.
func (uc *Usecase) checkRatingsFor(ctx context.Context, exec repositories.Executor,
	d models.SarDeclaration, role models.SarConfidenceRatingRole,
) error {
	format, err := uc.formatOf(d)
	if err != nil {
		return err
	}
	return uc.checkConfidenceRatingsComplete(ctx, exec, format, d.Id, role)
}

// ListTransitions returns the state changes of a SAR, oldest first.
func (uc *Usecase) ListTransitions(ctx context.Context, id uuid.UUID) ([]models.SarDeclarationTransition, error) {
	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, id); err != nil {
		return nil, err
	}
	return uc.repository.ListSarDeclarationTransitions(ctx, exec, id)
}

// recordCaseEvent adds a sar_declaration_* event to the SAR's case; value is
// its new_value (left empty when "").
func (uc *Usecase) recordCaseEvent(ctx context.Context, tx repositories.Transaction,
	d models.SarDeclaration, event models.CaseEventType, value string,
) error {
	attrs := models.CreateCaseEventAttributes{
		OrgId:        d.OrganizationId,
		CaseId:       d.CaseId.String(),
		EventType:    event,
		ResourceType: utils.Ptr(models.SarDeclarationResourceType),
		ResourceId:   utils.Ptr(d.Id.String()),
		NewValue:     pure_utils.NilIfZero(value),
	}
	if actor := actorId(ctx); actor != nil {
		attrs.UserId = utils.Ptr(actor.String())
	}
	_, err := uc.caseEvents.CreateCaseEvent(ctx, tx, attrs)
	return err
}
