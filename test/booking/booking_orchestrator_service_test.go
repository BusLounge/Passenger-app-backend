package booking_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetLoyaltyTierAndDiscount_Boundaries(t *testing.T) {
	tests := []struct {
		points   int
		tier     string
		discount float64
	}{
		{-1, "Blue", 0}, {0, "Blue", 0}, {99, "Blue", 0},
		{100, "Bronze", 2}, {199, "Bronze", 2},
		{200, "Silver", 5}, {399, "Silver", 5},
		{400, "Gold", 10}, {499, "Gold", 10},
		{500, "Platinum", 15}, {10000, "Platinum", 15},
	}
	for _, tt := range tests {
		tier, discount := services.GetLoyaltyTierAndDiscountForTest(tt.points)
		assert.Equal(t, tt.tier, tier, "%d points", tt.points)
		assert.Equal(t, tt.discount, discount, "%d points", tt.points)
	}
}

func TestBuildIntentResponse(t *testing.T) {
	intent := &models.BookingIntent{
		ID:          uuid.New(),
		Status:      models.IntentStatusHeld,
		TotalAmount: 2500,
		Currency:    "LKR",
		ExpiresAt:   time.Now().Add(10 * time.Minute),
		PricingSnapshot: models.PricingSnapshot{
			BusFare: 1500, PreLoungeFare: 600, PostLoungeFare: 400,
		},
		Legs: []models.BookingIntentLeg{{LegType: models.LegTypeBusOutbound, LegIntent: []byte(`{}`)}},
	}
	resp := (&services.BookingOrchestratorService{}).BuildIntentResponseForTest(intent)

	assert.Equal(t, intent.ID, resp.IntentID)
	assert.Equal(t, "held", resp.Status)
	assert.Equal(t, 1500.0, resp.PriceBreakdown.BusFare)
	assert.Equal(t, 600.0, resp.PriceBreakdown.PreLoungeFare)
	assert.Equal(t, 400.0, resp.PriceBreakdown.PostLoungeFare)
	assert.Equal(t, 2500.0, resp.PriceBreakdown.Total)
	assert.InDelta(t, 600, resp.TTLSeconds, 5)
	assert.True(t, resp.SeatAvailabilityChecked)
	assert.False(t, resp.LoungeAvailabilityChecked)
}

func TestBuildIntentResponse_ExpiredIntentHasZeroTTL(t *testing.T) {
	resp := (&services.BookingOrchestratorService{}).BuildIntentResponseForTest(
		&models.BookingIntent{ExpiresAt: time.Now().Add(-time.Hour)})
	assert.Zero(t, resp.TTLSeconds)
}

func TestBuildPartialAvailabilityError(t *testing.T) {
	s := &services.BookingOrchestratorService{}
	pre := &models.UnavailableReason{Reason: "full"}

	err := s.BuildPartialAvailabilityErrorForTest([]string{"A1W", "A2"}, pre, nil)
	require.NotNil(t, err.Unavailable.Bus)
	assert.Equal(t, "seats_taken", err.Unavailable.Bus.Reason)
	assert.Equal(t, []string{"A1W", "A2"}, err.Unavailable.Bus.TakenSeats)
	assert.Contains(t, err.Unavailable.Bus.Details, "2 seat(s)")
	assert.Same(t, pre, err.Unavailable.PreLounge)
	assert.Nil(t, err.Unavailable.PostLounge)

	assert.Nil(t, s.BuildPartialAvailabilityErrorForTest(nil, nil, pre).Unavailable.Bus)
}
