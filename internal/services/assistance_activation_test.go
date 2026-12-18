package services

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDraftActivator records what ConfirmBooking asked it to do.
type fakeDraftActivator struct {
	intentID, bookingID uuid.UUID
	lounges             []database.ConfirmedLoungeBooking
	calls               int
	result              database.DraftActivation
	err                 error
}

func (f *fakeDraftActivator) ActivateDraftsAndConfirmIntent(intentID, bookingID uuid.UUID, lounges []database.ConfirmedLoungeBooking) (database.DraftActivation, error) {
	f.calls++
	f.intentID, f.bookingID, f.lounges = intentID, bookingID, lounges
	return f.result, f.err
}

func TestConfirmedLounge(t *testing.T) {
	g1, g2, g3 := uuid.New(), uuid.New(), uuid.New()
	booking := &models.LoungeBooking{
		ID:     uuid.New(),
		Guests: []models.LoungeBookingGuest{{ID: g1}, {ID: g2}, {ID: g3}},
	}

	got := confirmedLounge(models.LegTypeLoungePreReturn, booking)

	assert.Equal(t, "lounge_pre_return", got.SegmentKey)
	assert.Equal(t, booking.ID, got.LoungeBookingID)
	assert.Equal(t, []uuid.UUID{g1, g2, g3}, got.GuestIDs, "guest position 1 is the first guest listed")
}

func TestConfirmIntentWithAssistance(t *testing.T) {
	t.Run("passes the intent, the booking and the lounge bookings created", func(t *testing.T) {
		fake := &fakeDraftActivator{result: database.DraftActivation{Activated: 3}}
		s := &BookingOrchestratorService{assistanceActivator: fake}
		intentID, bookingID := uuid.New(), uuid.New()
		lounges := []database.ConfirmedLoungeBooking{
			{SegmentKey: "lounge_pre_outbound", LoungeBookingID: uuid.New(), GuestIDs: []uuid.UUID{uuid.New()}},
			{SegmentKey: "lounge_pre_return", LoungeBookingID: uuid.New(), GuestIDs: []uuid.UUID{uuid.New()}},
		}

		require.NoError(t, s.confirmIntentWithAssistance(intentID, &bookingID, lounges))

		assert.Equal(t, 1, fake.calls)
		assert.Equal(t, intentID, fake.intentID)
		assert.Equal(t, bookingID, fake.bookingID)
		assert.Equal(t, lounges, fake.lounges)
	})

	t.Run("no booking created: passes uuid.Nil so every draft expires", func(t *testing.T) {
		fake := &fakeDraftActivator{}
		s := &BookingOrchestratorService{assistanceActivator: fake}

		require.NoError(t, s.confirmIntentWithAssistance(uuid.New(), nil, nil))

		assert.Equal(t, uuid.Nil, fake.bookingID)
	})

	t.Run("a failure is returned, so the intent isn't reported as confirmed", func(t *testing.T) {
		fake := &fakeDraftActivator{err: errors.New("db down")}
		s := &BookingOrchestratorService{assistanceActivator: fake}
		bookingID := uuid.New()

		err := s.confirmIntentWithAssistance(uuid.New(), &bookingID, nil)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "db down")
	})

	t.Run("a nil repository is not used", func(t *testing.T) {
		s := NewBookingOrchestratorService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, BookingOrchestratorConfig{}, nil)
		assert.Nil(t, s.assistanceActivator)
	})
}
