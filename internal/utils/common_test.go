package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDefaultIfNil(t *testing.T) {
	assert.Equal(t, "default", DefaultIfNil(nil, "default"))
	assert.Equal(t, "value", DefaultIfNil(new("value"), "default"))
	// zero value is kept, only nil falls back to the default
	assert.Equal(t, "", DefaultIfNil(new(""), "default"))
	assert.Equal(t, 0, DefaultIfNil(new(0), 42))
}

func TestDefaultIfEmpty(t *testing.T) {
	assert.Equal(t, "default", DefaultIfEmpty(nil, "default"))
	assert.Equal(t, "default", DefaultIfEmpty(new(""), "default"))
	assert.Equal(t, "value", DefaultIfEmpty(new("value"), "default"))
	assert.Equal(t, 42, DefaultIfEmpty(new(0), 42))
	assert.Equal(t, 7, DefaultIfEmpty(new(7), 42))
}

func TestIsEmpty(t *testing.T) {
	assert.True(t, IsEmpty[string](nil))
	assert.True(t, IsEmpty(new("")))
	assert.False(t, IsEmpty(new("value")))
	assert.True(t, IsEmpty(new(0)))
	assert.False(t, IsEmpty(new(1)))
}
