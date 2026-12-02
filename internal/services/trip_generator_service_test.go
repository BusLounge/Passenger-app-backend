package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGetEstimatedDuration(t *testing.T) {
	n := func(i int) *int { return &i }
	assert.Equal(t, 60, *getEstimatedDuration(nil))
	assert.Equal(t, 60, *getEstimatedDuration(n(0)))
	assert.Equal(t, 60, *getEstimatedDuration(n(-10)))
	assert.Equal(t, 195, *getEstimatedDuration(n(195)))
}
