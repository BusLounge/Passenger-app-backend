package models

import (
	"time"

	"github.com/google/uuid"
)

// ============================================================================
// SPECIAL ASSISTANCE (assistance_requests table, migration 001_special_assistance)
// ============================================================================

// Service types (assistance_requests.service_type)
const (
	AssistanceServiceBus    = "bus"
	AssistanceServiceLounge = "lounge"
)

// Statuses used by the passenger backend (assistance_requests.status)
const (
	AssistanceStatusDraft     = "draft"
	AssistanceStatusRequested = "requested"
	AssistanceStatusExpired   = "expired"
)

// AssistanceNotesMaxLength is the limit on notes, in characters (VARCHAR(300)).
const AssistanceNotesMaxLength = 300

// SpecialAssistanceCategoryID is the fixed lounge_marketplace_categories ID of the
// "Special Assistance" category. A lounge's assistance product is a lounge_products
// row with product_type = 'service' in this category.
const SpecialAssistanceCategoryID = "11111111-1111-1111-1111-111111111105"

// LoungeSpecialAssistance is the special_assistance object on a lounge in the
// lounge list and details (SCRUM-13): whether the lounge sells the service, the
// product to pre-order, and its price. ProductID and Price are null when not
// available.
type LoungeSpecialAssistance struct {
	Available bool     `json:"available"`
	ProductID *string  `json:"product_id"`
	Price     *float64 `json:"price"`
}

// AssistanceTypes is the agreed list (kickoff, confirmed on SCRUM-6). It matches
// the assistance_requests_assistance_type_check constraint.
var AssistanceTypes = map[string]bool{
	"walking":    true,
	"wheelchair": true,
	"boarding":   true,
	"vision":     true,
	"hearing":    true,
	"other":      true,
}

// AssistanceDraftInput is one draft sent by the app to
// PUT /booking/intent/:intent_id/assistance.
type AssistanceDraftInput struct {
	TravelerRef    string  `json:"traveler_ref"`
	SegmentKey     string  `json:"segment_key"`  // leg type, e.g. bus_outbound, lounge_pre_outbound
	ServiceType    string  `json:"service_type"` // bus or lounge
	AssistanceType string  `json:"assistance_type"`
	Notes          *string `json:"notes,omitempty"`
	Consent        bool    `json:"consent"`

	// Bus drafts only (C1)
	ScheduledTripID *string `json:"scheduled_trip_id,omitempty"`
	TripSeatID      *string `json:"trip_seat_id,omitempty"`

	// Lounge drafts only (C1): 1, 2, 3... the guest's position in the lounge visit
	LoungeGuestPosition *int `json:"lounge_guest_position,omitempty"`
}

// AssistanceRequest is a row of assistance_requests. The passenger backend writes
// drafts here before payment; activation (SCRUM-14) fills in the booking links.
type AssistanceRequest struct {
	ID              uuid.UUID  `json:"id" db:"id"`
	UserID          uuid.UUID  `json:"-" db:"user_id"`
	TravelerRef     string     `json:"traveler_ref" db:"traveler_ref"`
	BookingIntentID *uuid.UUID `json:"booking_intent_id,omitempty" db:"booking_intent_id"`
	SegmentKey      string     `json:"segment_key" db:"segment_key"`
	ServiceType     string     `json:"service_type" db:"service_type"`

	// Bus rows
	ScheduledTripID *string  `json:"scheduled_trip_id,omitempty" db:"scheduled_trip_id"`
	TripSeatID      *string  `json:"trip_seat_id,omitempty" db:"trip_seat_id"`
	PricePaid       *float64 `json:"price_paid,omitempty" db:"price_paid"`
	PricingPlanID   *string  `json:"pricing_plan_id,omitempty" db:"pricing_plan_id"`

	// Lounge rows
	LoungeID            *string `json:"lounge_id,omitempty" db:"lounge_id"`
	LoungeGuestPosition *int    `json:"lounge_guest_position,omitempty" db:"lounge_guest_position"`

	AssistanceType string    `json:"assistance_type" db:"assistance_type"`
	Notes          *string   `json:"notes,omitempty" db:"notes"`
	Status         string    `json:"status" db:"status"`
	ConsentGivenAt time.Time `json:"consent_given_at" db:"consent_given_at"`
}

// SaveAssistanceDraftsResponse is returned by PUT /booking/intent/:intent_id/assistance.
type SaveAssistanceDraftsResponse struct {
	IntentID          uuid.UUID           `json:"intent_id"`
	Status            string              `json:"status"`
	Drafts            []AssistanceRequest `json:"drafts"`
	BusAssistanceFare float64             `json:"bus_assistance_fare"`
	TotalAmount       float64             `json:"total_amount"`
	Currency          string              `json:"currency"`
}

// AssistanceRequestDetail is one request in a booking's assistance_requests
// (GET /bookings/:id, SCRUM-14): what was asked for, where, its status, the
// price paid for bus assistance, and its history.
type AssistanceRequestDetail struct {
	ID             string    `json:"id" db:"id"`
	ServiceType    string    `json:"service_type" db:"service_type"` // bus or lounge
	SegmentKey     string    `json:"segment_key" db:"segment_key"`   // e.g. bus_outbound, lounge_pre_outbound
	TravelerRef    string    `json:"traveler_ref" db:"traveler_ref"`
	AssistanceType string    `json:"assistance_type" db:"assistance_type"`
	Notes          *string   `json:"notes" db:"notes"`
	Status         string    `json:"status" db:"status"`
	PricePaid      *float64  `json:"price_paid" db:"price_paid"` // bus only; null for lounge
	CreatedAt      time.Time `json:"created_at" db:"created_at"`

	// Bus
	ScheduledTripID *string `json:"scheduled_trip_id,omitempty" db:"scheduled_trip_id"`
	TripSeatID      *string `json:"trip_seat_id,omitempty" db:"trip_seat_id"`
	SeatNumber      *string `json:"seat_number,omitempty" db:"seat_number"`

	// Lounge
	LoungeID            *string `json:"lounge_id,omitempty" db:"lounge_id"`
	LoungeBookingID     *string `json:"lounge_booking_id,omitempty" db:"lounge_booking_id"`
	LoungeGuestPosition *int    `json:"lounge_guest_position,omitempty" db:"lounge_guest_position"`
	GuestName           *string `json:"guest_name,omitempty" db:"guest_name"`

	History []AssistanceHistoryEntry `json:"history" db:"-"`
}

// AssistanceHistoryEntry is one status change of a request, oldest first.
type AssistanceHistoryEntry struct {
	RequestID string    `json:"-" db:"request_id"`
	At        time.Time `json:"at" db:"created_at"`
	From      *string   `json:"from" db:"previous_status"`
	To        string    `json:"to" db:"new_status"`
	Role      string    `json:"role" db:"updated_by_role"`
	Note      *string   `json:"note" db:"notes"`
}
