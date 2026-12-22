package utils_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Roshick/manifest-maestro/internal/utils"
)

func TestUnique(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		values   []string
		expected []string
	}{
		{
			name:     "no duplicates",
			values:   []string{"a", "b", "c"},
			expected: []string{"a", "b", "c"},
		},
		{
			name:     "removes duplicates preserving first occurrence order",
			values:   []string{"c", "a", "c", "b", "a"},
			expected: []string{"c", "a", "b"},
		},
		{
			name:     "empty slice",
			values:   []string{},
			expected: []string{},
		},
		{
			name:     "all identical",
			values:   []string{"x", "x", "x"},
			expected: []string{"x"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expected, utils.Unique(tt.values))
		})
	}
}

func TestUnique_Ints(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []int{3, 1, 2}, utils.Unique([]int{3, 1, 3, 2, 1}))
}

func TestIndicatorMap(t *testing.T) {
	t.Parallel()
	assert.Equal(t, map[string]bool{"a": true, "b": true}, utils.IndicatorMap([]string{"a", "b", "a"}))
	assert.Equal(t, map[int]bool{}, utils.IndicatorMap([]int{}))
}
