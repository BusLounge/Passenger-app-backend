package search_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchRequest_Validate(t *testing.T) {
	for name, r := range map[string]models.SearchRequest{
		"missing from": {To: "Kandy"},
		"missing to":   {From: "Colombo"},
		"same place":   {From: "Kandy", To: "Kandy"},
	} {
		var ve *models.ValidationError
		assert.ErrorAs(t, r.Validate(), &ve, name)
	}
}

func TestSearchRequest_Validate_Limit(t *testing.T) {
	for in, want := range map[int]int{-1: 20, 0: 20, 1: 1, 100: 100, 101: 100} {
		r := models.SearchRequest{From: "Colombo", To: "Kandy", Limit: in}
		require.NoError(t, r.Validate())
		assert.Equal(t, want, r.Limit)
	}
}

func TestSearchRequest_GetSearchDateTime(t *testing.T) {
	want := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, want, (&models.SearchRequest{DateTime: &want}).GetSearchDateTime())
	assert.WithinDuration(t, time.Now(), (&models.SearchRequest{}).GetSearchDateTime(), time.Minute)
}

func TestTripResult_MarshalJSON_UsesColomboTime(t *testing.T) {
	b, err := json.Marshal(models.TripResult{DepartureTime: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC).Add(20 * time.Hour)})
	require.NoError(t, err)
	var got map[string]interface{}
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, "2026-01-06T01:30:00+05:30", got["departure_time"])
}
