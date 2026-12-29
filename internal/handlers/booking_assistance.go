package handlers

import (
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// ============================================================================
// ASSISTANCE REQUESTS IN BOOKING DETAILS (SCRUM-14)
//
// Booking details carry the booking's assistance requests, each with its
// status, the price paid for bus assistance, and its history, for the
// passenger app timeline (SCRUM-21).
// ============================================================================

// bookingAssistanceStore finds a booking's assistance requests.
type bookingAssistanceStore interface {
	GetRequestsForBooking(bookingID, bookingIntentID string) ([]models.AssistanceRequestDetail, error)
}

// bookingDetailsResponse is a booking with its assistance requests. The
// booking's own fields are inlined, so the response is the booking as before
// plus assistance_requests.
type bookingDetailsResponse struct {
	*models.MasterBooking
	AssistanceRequests []models.AssistanceRequestDetail `json:"assistance_requests"`
}

// withAssistanceRequests adds the booking's assistance requests. If they can't
// be read, the booking is still returned, with an empty list, and the error
// is logged.
func (h *AppBookingHandler) withAssistanceRequests(booking *models.MasterBooking) bookingDetailsResponse {
	resp := bookingDetailsResponse{MasterBooking: booking, AssistanceRequests: []models.AssistanceRequestDetail{}}
	if h.assistance == nil {
		return resp
	}
	requests, err := h.assistance.GetRequestsForBooking(booking.ID, booking.BookingIntentID)
	if err != nil {
		if h.logger != nil {
			h.logger.WithError(err).WithField("booking_id", booking.ID).
				Warn("Could not load assistance requests for booking details; showing none")
		}
		return resp
	}
	resp.AssistanceRequests = requests
	return resp
}
