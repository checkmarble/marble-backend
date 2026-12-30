package sargen

import (
	"context"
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

// MaxCancelReasonLength bounds the cancel reason, in characters.
const MaxCancelReasonLength = 2000

type transitionRule struct {
	from  models.SarDeclarationStatus
	to    models.SarDeclarationStatus
	event models.CaseEventType
}

var transitionRules = map[models.SarDeclarationAction]transitionRule{
	models.SarActionFile: {
		from: models.SarStatusPending, to: models.SarStatusFiled, event: models.SarDeclarationFiled,
	},
	models.SarActionCancel: {
		from: models.SarStatusPending, to: models.SarStatusCancelled, event: models.SarDeclarationCancelled,
	},
}

// servedActions are the actions this backend performs, in the order
// allowed_actions lists them.
var servedActions = []models.SarDeclarationAction{models.SarActionFile, models.SarActionCancel}

// allowedActions lists the actions the SAR's state allows. Any user with
// access to the case may make them.
func allowedActions(status models.SarDeclarationStatus) []models.SarDeclarationAction {
	out := []models.SarDeclarationAction{}
	for _, a := range servedActions {
		if transitionRules[a].from == status {
			out = append(out, a)
		}
	}
	return out
}

// requirePending refuses an operation (what: "changed", "exported", "filed") on
// a SAR that is not Pending: once filed or cancelled, it is read-only.
func requirePending(d models.SarDeclaration, what string) error {
	if d.Status == models.SarStatusPending {
		return nil
	}
	return models.NewSarErrorf(models.ConflictError, models.SarCodeLocked,
		"this SAR is %s: it can no longer be %s", d.Status, what)
}

// Cancel moves a Pending SAR to Cancelled, for good, with the checks of every
// transition (see transition). The reason is required (400).
func (uc *Usecase) Cancel(ctx context.Context, id uuid.UUID, version int, reason string) (core.DeclarationState, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"a reason is required")
	}
	if utf8.RuneCountInString(reason) > MaxCancelReasonLength {
		return core.DeclarationState{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
			"the reason is longer than %d characters", MaxCancelReasonLength)
	}
	return uc.transition(ctx, id, version, models.SarActionCancel,
		func(_ repositories.Transaction, d *models.SarDeclaration) (recordedTransition, error) {
			now := uc.now().UTC().Truncate(time.Microsecond)
			d.CancelledAt, d.CancelReason = &now, &reason
			return recordedTransition{note: reason, eventValue: reason, at: now}, nil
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
// checks case access, no active job (ErrGenerationInProgress), the version
// (models.ErrSarVersionConflict) and that the current state allows the action
// (sar_transition_not_allowed), then lets apply check the rest and set the
// columns of the new state on d. The version does not change. It saves the new state with its transition and case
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
		if d.Status != rule.from {
			return models.NewSarErrorf(models.ConflictError, models.SarCodeTransitionNotAllowed,
				"this SAR is %s: this action is not possible", d.Status)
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
