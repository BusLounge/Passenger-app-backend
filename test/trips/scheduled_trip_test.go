package trips_test

import (
	"testing"
	"time"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduledTrip_Arrival(t *testing.T) {
	trip := models.ScheduledTrip{DepartureDatetime: day(2026, 12, 31).Add(22 * time.Hour)}
	assert.Nil(t, trip.GetArrivalDatetime())
	assert.False(t, trip.IsOvernight())

	trip.EstimatedDurationMinutes = ptr(119)
	assert.False(t, trip.IsOvernight())

	trip.EstimatedDurationMinutes = ptr(120)
	require.NotNil(t, trip.GetArrivalDatetime())
	assert.Equal(t, day(2027, 1, 1), *trip.GetArrivalDatetime())
	assert.True(t, trip.IsOvernight())
}

func TestScheduledTrip_CanAcceptBooking(t *testing.T) {
	future, past := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	tests := []struct {
		name string
		trip models.ScheduledTrip
		want bool
	}{
		{"scheduled", models.ScheduledTrip{IsBookable: true, Status: models.ScheduledTripStatusScheduled, DepartureDatetime: future}, true},
		{"confirmed", models.ScheduledTrip{IsBookable: true, Status: models.ScheduledTripStatusConfirmed, DepartureDatetime: future}, true},
		{"not bookable", models.ScheduledTrip{Status: models.ScheduledTripStatusScheduled, DepartureDatetime: future}, false},
		{"cancelled", models.ScheduledTrip{IsBookable: true, Status: models.ScheduledTripStatusCancelled, DepartureDatetime: future}, false},
		{"in progress", models.ScheduledTrip{IsBookable: true, Status: models.ScheduledTripStatusInProgress, DepartureDatetime: future}, false},
		{"departed", models.ScheduledTrip{IsBookable: true, Status: models.ScheduledTripStatusScheduled, DepartureDatetime: past}, false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, tt.trip.CanAcceptBooking(1), tt.name)
	}
}

func TestCreateSpecialTripRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(r *models.CreateSpecialTripRequest)
		wantErr string
	}{
		{"RFC3339", func(r *models.CreateSpecialTripRequest) {}, ""},
		{"space separator", func(r *models.CreateSpecialTripRequest) { r.DepartureDatetime = "2100-01-01 08:00:00" }, ""},
		{"T separator", func(r *models.CreateSpecialTripRequest) { r.DepartureDatetime = "2100-01-01T08:00:00" }, ""},
		{"bad format", func(r *models.CreateSpecialTripRequest) { r.DepartureDatetime = "01/01/2100" }, "ISO 8601"},
		{"past", func(r *models.CreateSpecialTripRequest) { r.DepartureDatetime = "2020-01-01T08:00:00Z" }, "in the past"},
		{"zero duration", func(r *models.CreateSpecialTripRequest) { r.EstimatedDurationMinutes = ptr(0) }, "greater than 0"},
		{"max duration", func(r *models.CreateSpecialTripRequest) { r.EstimatedDurationMinutes = ptr(2880) }, ""},
		{"too long", func(r *models.CreateSpecialTripRequest) { r.EstimatedDurationMinutes = ptr(2881) }, "cannot exceed"},
		{"advance hours", func(r *models.CreateSpecialTripRequest) { r.BookingAdvanceHours = ptr(71) }, "booking_advance_hours"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := models.CreateSpecialTripRequest{DepartureDatetime: "2100-01-01T08:00:00Z"}
			tt.mutate(&r)
			err := r.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tt.wantErr)
			}
		})
	}
}
