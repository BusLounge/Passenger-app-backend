package booking_test

import (
	"testing"
	"time"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

func TestCreateBookingRequest_Validate(t *testing.T) {
	for seats, ok := range map[int]bool{-1: false, 0: false, 1: true, 10: true, 11: false} {
		err := (&models.CreateBookingRequest{NumberOfSeats: seats}).Validate()
		assert.Equal(t, ok, err == nil, "%d seats", seats)
	}
}

func TestBooking_CalculateRefundAmount(t *testing.T) {
	trip := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		before time.Duration
		want   float64
	}{
		{"more than 24h", 48 * time.Hour, 1000},
		{"exactly 24h", 24 * time.Hour, 1000},
		{"just under 24h", 24*time.Hour - time.Second, 750},
		{"exactly 12h", 12 * time.Hour, 750},
		{"just under 12h", 12*time.Hour - time.Second, 500},
		{"exactly 6h", 6 * time.Hour, 500},
		{"just under 6h", 6*time.Hour - time.Second, 250},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := models.Booking{TotalFare: 1000, BookingStatus: models.BookingStatusCancelled,
				PaymentStatus: models.PaymentStatusPaid, CancelledAt: ptr(trip.Add(-tt.before))}
			assert.InDelta(t, tt.want, b.CalculateRefundAmount(trip), 0.001)
		})
	}
}

func TestBooking_CalculateRefundAmount_NotRefundable(t *testing.T) {
	now := time.Now()
	for name, b := range map[string]models.Booking{
		"not cancelled":    {TotalFare: 1000, BookingStatus: models.BookingStatusConfirmed, PaymentStatus: models.PaymentStatusPaid, CancelledAt: &now},
		"unpaid":           {TotalFare: 1000, BookingStatus: models.BookingStatusCancelled, PaymentStatus: models.PaymentStatusPending, CancelledAt: &now},
		"already refunded": {TotalFare: 1000, BookingStatus: models.BookingStatusCancelled, PaymentStatus: models.PaymentStatusRefunded, CancelledAt: &now},
		"no cancel time":   {TotalFare: 1000, BookingStatus: models.BookingStatusCancelled, PaymentStatus: models.PaymentStatusPaid},
	} {
		assert.Zero(t, b.CalculateRefundAmount(now.Add(48*time.Hour)), name)
	}
}

func TestBooking_Cancel(t *testing.T) {
	b := models.Booking{BookingStatus: models.BookingStatusConfirmed}
	require.NoError(t, b.Cancel(ptr("changed plans")))
	assert.Equal(t, models.BookingStatusCancelled, b.BookingStatus)
	assert.NotNil(t, b.CancelledAt)
	assert.Equal(t, "changed plans", *b.CancellationReason)

	assert.Error(t, b.Cancel(nil), "cannot cancel twice")
	assert.Equal(t, "changed plans", *b.CancellationReason)
}

func TestBooking_ConfirmPayment(t *testing.T) {
	b := models.Booking{BookingStatus: models.BookingStatusConfirmed, PaymentStatus: models.PaymentStatusPending}
	assert.False(t, b.IsActive())
	require.NoError(t, b.ConfirmPayment("card", "ref-1"))
	assert.True(t, b.IsPaid())
	assert.True(t, b.IsActive())

	assert.Error(t, b.ConfirmPayment("card", "ref-2"), "cannot pay twice")
	assert.Equal(t, "ref-1", *b.PaymentReference)
}
