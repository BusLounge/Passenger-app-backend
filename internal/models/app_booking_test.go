package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateAppBookingRequest_Validate(t *testing.T) {
	for seats, ok := range map[int]bool{0: false, 1: true, 10: true, 11: false} {
		r := CreateAppBookingRequest{Seats: make([]SeatSelection, seats)}
		assert.Equal(t, ok, r.Validate() == nil, "%d seats", seats)
	}

	r := CreateAppBookingRequest{Seats: make([]SeatSelection, 2)}
	require.NoError(t, r.Validate())
	assert.True(t, r.Seats[0].IsPrimary)
}

func TestMasterBooking_CanBeCancelled(t *testing.T) {
	for status, want := range map[MasterBookingStatus]bool{
		MasterBookingPending: true, MasterBookingConfirmed: true, MasterBookingPartialCancel: true,
		MasterBookingInProgress: false, MasterBookingCompleted: false, MasterBookingCancelled: false,
	} {
		assert.Equal(t, want, (&MasterBooking{BookingStatus: status}).CanBeCancelled(), status)
	}
}

func TestMasterBooking_NeedsRefund(t *testing.T) {
	b := MasterBooking{BookingStatus: MasterBookingCancelled, PaymentStatus: MasterPaymentPaid}
	assert.True(t, b.NeedsRefund())
	b.PaymentStatus = MasterPaymentRefunded
	assert.False(t, b.NeedsRefund())
	b = MasterBooking{BookingStatus: MasterBookingConfirmed, PaymentStatus: MasterPaymentPaid}
	assert.False(t, b.NeedsRefund())
	assert.True(t, b.IsPaid())
}

func TestMasterBooking_CalculateTotals(t *testing.T) {
	b := MasterBooking{Subtotal: 1000, DiscountAmount: 150, TaxAmount: 50}
	b.CalculateTotals()
	assert.Equal(t, 900.0, b.TotalAmount)
}
