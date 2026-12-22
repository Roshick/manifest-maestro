package utils_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Roshick/manifest-maestro/internal/utils"
)

func TestDefaultIfNil(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "default", utils.DefaultIfNil(nil, "default"))
	assert.Equal(t, "value", utils.DefaultIfNil(new("value"), "default"))
	// zero value is kept, only nil falls back to the default
	assert.Empty(t, utils.DefaultIfNil(new(""), "default"))
	assert.Equal(t, 0, utils.DefaultIfNil(new(0), 42))
}

func TestDefaultIfEmpty(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "default", utils.DefaultIfEmpty(nil, "default"))
	assert.Equal(t, "default", utils.DefaultIfEmpty(new(""), "default"))
	assert.Equal(t, "value", utils.DefaultIfEmpty(new("value"), "default"))
	assert.Equal(t, 42, utils.DefaultIfEmpty(new(0), 42))
	assert.Equal(t, 7, utils.DefaultIfEmpty(new(7), 42))
}

func TestIsEmpty(t *testing.T) {
	t.Parallel()
	assert.True(t, utils.IsEmpty[string](nil))
	assert.True(t, utils.IsEmpty(new("")))
	assert.False(t, utils.IsEmpty(new("value")))
	assert.True(t, utils.IsEmpty(new(0)))
	assert.False(t, utils.IsEmpty(new(1)))
}
