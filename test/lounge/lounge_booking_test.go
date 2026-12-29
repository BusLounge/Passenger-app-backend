package lounge_test

import (
	"testing"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateLoungeBookingRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(r *models.CreateLoungeBookingRequest)
		wantErr string
	}{
		{"valid", func(r *models.CreateLoungeBookingRequest) {}, ""},
		{"no guests", func(r *models.CreateLoungeBookingRequest) { r.NumberOfGuests = 0 }, "at least one guest"},
		{"no guest details", func(r *models.CreateLoungeBookingRequest) { r.Guests = nil }, "guest details"},
		{"count mismatch", func(r *models.CreateLoungeBookingRequest) { r.NumberOfGuests = 3 }, "must match"},
		{"bad booking type", func(r *models.CreateLoungeBookingRequest) { r.BookingType = "other" }, "invalid booking_type"},
		{"bad pricing type", func(r *models.CreateLoungeBookingRequest) { r.PricingType = "4_hours" }, "invalid pricing_type"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := models.CreateLoungeBookingRequest{BookingType: "pre_trip", PricingType: "1_hour",
				NumberOfGuests: 2, Guests: make([]models.GuestRequest, 2)}
			tt.mutate(&r)
			err := r.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
				assert.True(t, r.Guests[0].IsPrimaryGuest)
			} else {
				assert.ErrorContains(t, err, tt.wantErr)
			}
		})
	}
}

func TestCreateLoungeBookingRequest_Validate_AllowedTypes(t *testing.T) {
	for _, bt := range []string{"pre_trip", "post_trip", "standalone", "transit"} {
		for _, pt := range []string{"1_hour", "2_hours", "3_hours", "until_bus", "custom"} {
			r := models.CreateLoungeBookingRequest{BookingType: bt, PricingType: pt, NumberOfGuests: 1, Guests: make([]models.GuestRequest, 1)}
			assert.NoError(t, r.Validate(), "%s/%s", bt, pt)
		}
	}
}

func TestLoungeBooking_StateGuards(t *testing.T) {
	for status, want := range map[models.LoungeBookingStatus][2]bool{ // cancel, check in
		models.LoungeBookingStatusPending:   {true, false},
		models.LoungeBookingStatusConfirmed: {true, true},
		models.LoungeBookingStatusCheckedIn: {false, false},
		models.LoungeBookingStatusCompleted: {false, false},
		models.LoungeBookingStatusCancelled: {false, false},
		models.LoungeBookingStatusNoShow:    {false, false},
	} {
		b := models.LoungeBooking{Status: status}
		assert.Equal(t, want[0], b.CanBeCancelled(), "cancel %s", status)
		assert.Equal(t, want[1], b.CanCheckIn(), "check in %s", status)
	}
}

func TestLoungeReferenceFormats(t *testing.T) {
	assert.Regexp(t, `^LNG-[0-9a-f]{6}$`, models.GenerateLoungeBookingReference())
	assert.Regexp(t, `^ORD-[0-9a-f]{6}$`, models.GenerateLoungeOrderNumber())
}
