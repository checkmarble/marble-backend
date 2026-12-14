package engine

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/models"
)

func TestPublicError(t *testing.T) {
	assert.Equal(t, "technical error of the LLM provider",
		PublicError(errors.Mark(errors.New("429 secret-token host=api.x"), ErrLLMCall)))
	assert.Equal(t, "time limit exceeded", PublicError(errors.Wrap(context.DeadlineExceeded, "pq: x")))
	assert.Equal(t, "prompt manquant : a/b.md", PublicError(errors.Mark(errors.New("prompt manquant : a/b.md"), ErrPromptMissing)))
	assert.Equal(t, "LLM provider rate limit reached: the generation resumes shortly", PublicError(models.LLMRateLimitedError))
	assert.Equal(t, ErrRateLimitedTooLong.Error(), PublicError(errors.Mark(errors.New("x"), ErrRateLimitedTooLong)))
	assert.Equal(t, ErrJobNotRunning.Error(), PublicError(errors.Wrap(ErrJobNotRunning, "apply")))
	assert.Equal(t, emptyAnswerMessage,
		PublicError(errors.Wrap(errors.Mark(errors.New(emptyAnswerMessage), ErrTaskLimitReached), "task placement")))
	assert.Equal(t, limitReachedMessage("maximum number of turns reached"),
		PublicError(errors.Mark(errors.New(limitReachedMessage("maximum number of turns reached")), ErrTaskLimitReached)))
	assert.Equal(t, ErrTaskLimitReached.Error(), PublicError(errors.Wrap(ErrTaskLimitReached, "task")))
	assert.Equal(t, "technical error during generation", PublicError(errors.New("pq: connection refused 10.0.0.1")))
	assert.Equal(t, "generation impossible: the generation model is unavailable",
		PublicError(unavailable(errors.New("modèle non configuré: secret-token"))))
}
