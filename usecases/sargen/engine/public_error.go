package engine

import (
	"context"
	"strings"

	"github.com/cockroachdb/errors"

	"github.com/checkmarble/marble-backend/models"
)

// ErrLLMCall marks a failure of a call to the model provider.
var ErrLLMCall = errors.New("LLM provider call failed")

// PublicError is the message of err that may be stored on a job or task and
// shown to the analyst: English, without provider or internal detail. The raw
// text goes to the logs (and the task trace) only.
func PublicError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrPromptMissing):
		return err.Error() // "missing prompt: <path>"
	case errors.Is(err, ErrLLMUnavailable):
		// Fixed text: the cause is logged, never shown (it could carry provider detail).
		return "generation impossible: the generation model is unavailable"
	case errors.Is(err, ErrJobNotRunning):
		return ErrJobNotRunning.Error()
	case errors.Is(err, ErrTaskLimitReached):
		// The agent's message (limit reason or empty answer) is our own text.
		if cause := errors.UnwrapAll(err).Error(); strings.HasPrefix(cause, limitMessagePrefix) {
			return cause
		}
		return ErrTaskLimitReached.Error()
	case errors.Is(err, ErrRateLimitedTooLong):
		return ErrRateLimitedTooLong.Error()
	case errors.Is(err, models.LLMRateLimitedError):
		// A single rate limit pauses the job, which resumes by itself.
		return "LLM provider rate limit reached: the generation resumes shortly"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "time limit exceeded"
	case errors.Is(err, ErrLLMCall):
		return "technical error of the LLM provider"
	default:
		return "technical error during generation"
	}
}
