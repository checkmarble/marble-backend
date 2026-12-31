package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestUserDisplayName(t *testing.T) {
	assert.Equal(t, "Jane Doe", User{FirstName: "Jane", LastName: "Doe", Email: "jane@example.com"}.DisplayName())
	assert.Equal(t, "Jane", User{FirstName: "Jane", Email: "jane@example.com"}.DisplayName())
	assert.Equal(t, "jane@example.com", User{Email: "jane@example.com"}.DisplayName())
}
