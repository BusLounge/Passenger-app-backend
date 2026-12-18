package services

import (
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// ============================================================================
// ACTIVATING ASSISTANCE DRAFTS ON CONFIRMATION (SCRUM-14)
//
// Drafts only become requests staff see once the booking is paid. When
// ConfirmBooking has created the bookings, each draft is linked to its booked
// seat or lounge guest and set to 'requested', in the same transaction that
// marks the intent confirmed: if that fails, neither happens.
// ============================================================================

// draftActivator activates an intent's drafts and confirms the intent together.
type draftActivator interface {
	ActivateDraftsAndConfirmIntent(intentID, bookingID uuid.UUID, lounges []database.ConfirmedLoungeBooking) (database.DraftActivation, error)
}

// confirmedLounge records a lounge booking created for one lounge visit, with
// its guests in the order the passenger listed them (guest position 1 first).
func confirmedLounge(segment models.BookingIntentLegType, booking *models.LoungeBooking) database.ConfirmedLoungeBooking {
	guestIDs := make([]uuid.UUID, len(booking.Guests))
	for i, g := range booking.Guests {
		guestIDs[i] = g.ID
	}
	return database.ConfirmedLoungeBooking{
		SegmentKey:      string(segment),
		LoungeBookingID: booking.ID,
		GuestIDs:        guestIDs,
	}
}

// confirmIntentWithAssistance marks the intent confirmed and, in the same
// transaction, activates its assistance drafts. masterBookingID is the booking
// just created; lounges are the lounge bookings just created (a lounge visit
// whose booking failed is left out, so its drafts expire).
func (s *BookingOrchestratorService) confirmIntentWithAssistance(
	intentID uuid.UUID,
	masterBookingID *uuid.UUID,
	lounges []database.ConfirmedLoungeBooking,
) error {
	if s.assistanceActivator == nil {
		return s.intentRepo.UpdateIntentConfirmed(intentID)
	}

	bookingID := uuid.Nil
	if masterBookingID != nil {
		bookingID = *masterBookingID
	}
	result, err := s.assistanceActivator.ActivateDraftsAndConfirmIntent(intentID, bookingID, lounges)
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
