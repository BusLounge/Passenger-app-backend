package booking_test

import (
	"testing"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateAppBookingRequest_Validate(t *testing.T) {
	for seats, ok := range map[int]bool{0: false, 1: true, 10: true, 11: false} {
		r := models.CreateAppBookingRequest{Seats: make([]models.SeatSelection, seats)}
		assert.Equal(t, ok, r.Validate() == nil, "%d seats", seats)
	}

	r := models.CreateAppBookingRequest{Seats: make([]models.SeatSelection, 2)}
	require.NoError(t, r.Validate())
	assert.True(t, r.Seats[0].IsPrimary)
}

func TestMasterBooking_CanBeCancelled(t *testing.T) {
	for status, want := range map[models.MasterBookingStatus]bool{
		models.MasterBookingPending: true, models.MasterBookingConfirmed: true, models.MasterBookingPartialCancel: true,
		models.MasterBookingInProgress: false, models.MasterBookingCompleted: false, models.MasterBookingCancelled: false,
	} {
		assert.Equal(t, want, (&models.MasterBooking{BookingStatus: status}).CanBeCancelled(), status)
	}
}

func TestMasterBooking_NeedsRefund(t *testing.T) {
	b := models.MasterBooking{BookingStatus: models.MasterBookingCancelled, PaymentStatus: models.MasterPaymentPaid}
	assert.True(t, b.NeedsRefund())
	b.PaymentStatus = models.MasterPaymentRefunded
	assert.False(t, b.NeedsRefund())
	b = models.MasterBooking{BookingStatus: models.MasterBookingConfirmed, PaymentStatus: models.MasterPaymentPaid}
	assert.False(t, b.NeedsRefund())
	assert.True(t, b.IsPaid())
}

func TestMasterBooking_CalculateTotals(t *testing.T) {
	b := models.MasterBooking{Subtotal: 1000, DiscountAmount: 150, TaxAmount: 50}
	b.CalculateTotals()
	assert.Equal(t, 900.0, b.TotalAmount)
}
