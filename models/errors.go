package models

import (
	"github.com/cockroachdb/errors"
)

// Base errors, related to default API status codes
var (
	// BadParameterError is rendered with the http status code 400
	BadParameterError = errors.New("bad parameter")

	// UnprocessableEntityError is rendered with the http status code 422
	UnprocessableEntityError = errors.New("unprocessable entity")

	// UnAuthorizedError is rendered with the http status code 401
	UnAuthorizedError = errors.New("unauthorized")

	// ForbiddenError is rendered with the http status code 403
	ForbiddenError = errors.New("forbidden")

	// OtherOrganizationError is a ForbiddenError: the resource exists, but belongs to an organization the
	// caller has no access to. The public API renders it with the http status code 404, like a resource that
	// does not exist. The internal API renders it with 403, like any ForbiddenError.
	OtherOrganizationError = errors.Wrap(ForbiddenError, "resource belongs to another organization")

	// NotFoundError is rendered with the http status code 404
	NotFoundError = errors.New("not found")

	// ConflictError is rendered with the http status code 409
	ConflictError = errors.New("duplicate value")

	// MissingRequirement means this features required infrastructure or configuration that was not provided
	MissingRequirement = errors.New("missing requirement")

	// MissingLicenseEntitlement indicates that the features required a license that was not acquired
	MissingLicenseEntitlementError = errors.New("missing license entitlement")

	// LLMRateLimitedError indicates an upstream LLM provider returned a
	// rate-limit / resource-exhausted response. Surface to the client as a
	// server error without Sentry capture (the condition is known and
	// outside our control).
	LLMRateLimitedError = errors.New("llm provider rate limited")

	// OfflineLicenseSigningUnavailableError is rendered with the http status code 501
	OfflineLicenseSigningUnavailableError = errors.New("offline license signing is unavailable")
)

// Authentication related errors
var ErrUnknownUser = errors.Wrap(NotFoundError, "unknown user")

// Scenario status related errors
var (
	// iteration edition
	ErrScenarioIterationNotDraft = errors.Wrap(BadParameterError, "scenario iteration is not a draft")

	// publication
	ErrScenarioIterationIsDraft = errors.Wrap(BadParameterError,
		"scenario iteration version a draft and cannot published")
	ErrScenarioIterationRequiresPreparation = errors.Wrap(
		BadParameterError,
		"scenario iteration requires preparation")
	ErrScenarioIterationNotValid = errors.Wrap(
		BadParameterError,
		"scenario iteration is not valid for publication")
	ErrDataPreparationServiceUnavailable = errors.Wrap(
		ConflictError,
		"data preparation service is unavailable: an index is being created in the client db schema")

	// execution
	ErrScenarioHasNoLiveVersion                       = errors.Wrap(BadParameterError, "scenario has no live version")
	ErrScenarioTriggerTypeAndTiggerObjectTypeMismatch = errors.Wrap(BadParameterError,
		"scenario's trigger_type and provided trigger_object type are different")
	ErrInvalidAST               = errors.Wrap(BadParameterError, "invalid AST")
	ErrPanicInScenarioEvalution = errors.New("panic during scenario evaluation")

	ErrTestRunAlreadyExist      = errors.Wrap(ConflictError, "there is an already existing testrun for this scenario")
	ErrNoTestRunFound           = errors.Wrap(NotFoundError, "there is no testrun for this scenario")
	ErrWrongIterationForTestRun = errors.Wrap(ConflictError, "the current scenario iteration is a live version and cannot be used")
)

// ingestion and decision creating payload related errors
var FormatValidationError = errors.New("The input object is not valid")

type (
	RequirementError       string
	RequirementErrorReason string
)

const (
	REQUIREMENT_OPEN_SANCTIONS RequirementError = "open_sanctions"

	REQUIREMENT_REASON_MISSING_CONFIGURATION = "missing_configuration"
	REQUIREMENT_REASON_INVALID_CONFIGURATION = "invalid_configuration"
	REQUIREMENT_REASON_HEALTHCHECK_FAILED    = "healthcheck_failed"
)

type MissingRequirementError struct {
	Requirement RequirementError
	Reason      RequirementErrorReason
	Err         error
}

func (err MissingRequirementError) Error() string {
	return string(err.Requirement)
}

func (err MissingRequirementError) Is(target error) bool {
	var req MissingRequirementError

	return errors.As(target, &req)
}

const (
	MARBLE_GLOBAL_ERROR_HEADER = "x-marble-global-error"

	MARBLE_GLOBAL_ERROR_DISALLOWED_NETWORK = "disallowed-network"
)
