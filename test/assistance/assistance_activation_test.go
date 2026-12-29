package assistance_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDraftActivator records what ConfirmBooking asked it to do.
type fakeDraftActivator struct {
	intentID, bookingID uuid.UUID
	calls               int
	result              database.DraftActivation
	err                 error
}

func (f *fakeDraftActivator) ActivateDraftsAndConfirmIntent(intentID, bookingID uuid.UUID) (database.DraftActivation, error) {
	f.calls++
	f.intentID, f.bookingID = intentID, bookingID
	return f.result, f.err
}

func TestConfirmIntentWithAssistance(t *testing.T) {
	t.Run("passes the intent and the booking created", func(t *testing.T) {
		fake := &fakeDraftActivator{result: database.DraftActivation{Activated: 3}}
		s := services.NewBookingOrchestratorForTest(fake, nil)
		intentID, bookingID := uuid.New(), uuid.New()

		require.NoError(t, s.ConfirmIntentWithAssistanceForTest(intentID, &bookingID))

		assert.Equal(t, 1, fake.calls)
		assert.Equal(t, intentID, fake.intentID)
		assert.Equal(t, bookingID, fake.bookingID)
	})

	t.Run("no booking created: passes uuid.Nil so every draft expires", func(t *testing.T) {
		fake := &fakeDraftActivator{}
		s := services.NewBookingOrchestratorForTest(fake, nil)

		require.NoError(t, s.ConfirmIntentWithAssistanceForTest(uuid.New(), nil))

		assert.Equal(t, uuid.Nil, fake.bookingID)
	})

	t.Run("a failure is returned, so the intent isn't reported as confirmed", func(t *testing.T) {
		fake := &fakeDraftActivator{err: errors.New("db down")}
		s := services.NewBookingOrchestratorForTest(fake, nil)
		bookingID := uuid.New()

		err := s.ConfirmIntentWithAssistanceForTest(uuid.New(), &bookingID)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "db down")
	})

	t.Run("a nil repository is not used", func(t *testing.T) {
		s := services.NewBookingOrchestratorService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, services.BookingOrchestratorConfig{}, nil)
		assert.Nil(t, s.AssistanceActivatorForTest())
	})
}
