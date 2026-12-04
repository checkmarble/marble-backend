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
	assert.Equal(t, ErrRateLimitedTooLong.Error(), PublicError(models.LLMRateLimitedError))
	assert.Equal(t, ErrJobNotRunning.Error(), PublicError(errors.Wrap(ErrJobNotRunning, "apply")))
	assert.Equal(t, "technical error during generation", PublicError(errors.New("pq: connection refused 10.0.0.1")))
	assert.Equal(t, "generation impossible: modèle non configuré",
		PublicError(unavailable(errors.New("modèle non configuré"))))
}
