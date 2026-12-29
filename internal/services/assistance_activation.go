package services

import (
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/database"
)

// ============================================================================
// ACTIVATING ASSISTANCE DRAFTS ON CONFIRMATION (SCRUM-14)
//
// Drafts only become requests staff see once the booking is paid. When
// ConfirmBooking has created the bookings, each draft is linked to its booked
// seat and set to 'requested', in the same transaction that marks the intent
// confirmed: if that fails, neither happens.
// ============================================================================

// draftActivator activates an intent's drafts and confirms the intent together.
type draftActivator interface {
	ActivateDraftsAndConfirmIntent(intentID, bookingID uuid.UUID) (database.DraftActivation, error)
}

// confirmIntentWithAssistance marks the intent confirmed and, in the same
// transaction, activates its assistance drafts. masterBookingID is the booking
// just created.
func (s *BookingOrchestratorService) confirmIntentWithAssistance(intentID uuid.UUID, masterBookingID *uuid.UUID) error {
	if s.assistanceActivator == nil {
		return s.intentRepo.UpdateIntentConfirmed(intentID)
	}

	bookingID := uuid.Nil
	if masterBookingID != nil {
		bookingID = *masterBookingID
	}
	result, err := s.assistanceActivator.ActivateDraftsAndConfirmIntent(intentID, bookingID)
	if err != nil {
		return err
	}

	if s.logger != nil && (result.Activated > 0 || result.Expired > 0) {
		entry := s.logger.WithFields(logrus.Fields{
			"intent_id": intentID,
			"activated": result.Activated,
			"expired":   result.Expired,
		})
		if result.Expired > 0 {
			entry.Warn("Assistance drafts activated; some expired because their booking wasn't created")
		} else {
			entry.Info("Assistance drafts activated")
		}
	}
	return nil
}
