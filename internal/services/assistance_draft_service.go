package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// ============================================================================
// SPECIAL ASSISTANCE DRAFTS (SCRUM-12)
// PUT /api/v1/booking/intent/:intent_id/assistance
//
// The passenger chooses assistance before paying, but the booking only exists
// after payment, so the choices are saved as drafts on the booking intent.
// SCRUM-14 turns them into real requests on confirmation.
// ============================================================================

// Error codes returned in AssistanceError.Code
const (
	AssistErrIntentNotFound        = "INTENT_NOT_FOUND"
	AssistErrForbidden             = "FORBIDDEN"
	AssistErrIntentStatus          = "INTENT_STATUS_NOT_ALLOWED"
	AssistErrIntentChanged         = "INTENT_CHANGED"
	AssistErrPaymentInProgress     = "PAYMENT_IN_PROGRESS"
	AssistErrTravelerRefRequired   = "TRAVELER_REF_REQUIRED"
	AssistErrConsentRequired       = "CONSENT_REQUIRED"
	AssistErrNotesTooLong          = "NOTES_TOO_LONG"
	AssistErrInvalidAssistanceType = "INVALID_ASSISTANCE_TYPE"
	AssistErrInvalidServiceType    = "INVALID_SERVICE_TYPE"
	AssistErrInvalidFields         = "INVALID_FIELDS"
	AssistErrTripNotOnIntent       = "TRIP_OR_SEAT_NOT_ON_INTENT"
	AssistErrNoActiveTier          = "NO_ACTIVE_TIER"
	AssistErrLoungeNotOnIntent     = "LOUNGE_VISIT_NOT_ON_INTENT"
	AssistErrInvalidGuestPosition  = "INVALID_GUEST_POSITION"
	AssistErrQuantityMismatch      = "ASSISTANCE_QUANTITY_MISMATCH"
	AssistErrDuplicateTraveler     = "DUPLICATE_TRAVELER"
	AssistErrDuplicateSeat         = "DUPLICATE_SEAT"
	AssistErrDuplicateGuest        = "DUPLICATE_GUEST"
)

// AssistanceError is a rejected request: the HTTP status, a stable code for the
// app, and a message that names the draft (by its index in the list) when there is one.
type AssistanceError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"error"`
}

func (e *AssistanceError) Error() string { return e.Message }

func assistErr(status int, code, format string, args ...interface{}) *AssistanceError {
	return &AssistanceError{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

func draftErr(i int, code, format string, args ...interface{}) *AssistanceError {
	return &AssistanceError{
		Status:  http.StatusUnprocessableEntity,
		Code:    code,
		Message: fmt.Sprintf("drafts[%d]: ", i) + fmt.Sprintf(format, args...),
	}
}

// Interfaces over the repositories, so the flow can be tested without a database.
type assistanceIntentStore interface {
	GetIntentByID(intentID uuid.UUID) (*models.BookingIntent, error)
	UpdateIntentExpired(intentID uuid.UUID) error
}

type assistanceDraftStore interface {
	GetActiveTiersForTrips(tripIDs []string) (map[string]database.TripAssistanceTier, error)
	GetSpecialAssistanceProducts(productIDs []string) (map[string]string, error)
	ReplaceDrafts(intentID uuid.UUID, expectedStatus models.BookingIntentStatus, expectedUpdatedAt time.Time,
		drafts []models.AssistanceRequest, newTotal float64, snapshot models.PricingSnapshot) error
}

// AssistanceDraftService saves assistance drafts on booking intents.
type AssistanceDraftService struct {
	intents assistanceIntentStore
	store   assistanceDraftStore
	logger  *logrus.Logger
	now     func() time.Time
}

// NewAssistanceDraftService creates a new AssistanceDraftService
func NewAssistanceDraftService(
	intentRepo *database.BookingIntentRepository,
	assistanceRepo *database.AssistanceRepository,
	logger *logrus.Logger,
) *AssistanceDraftService {
	return &AssistanceDraftService{intents: intentRepo, store: assistanceRepo, logger: logger, now: time.Now}
}

// SaveDrafts replaces the intent's assistance drafts with the given list, prices
// the bus drafts from the bus owner's tier and updates the intent total.
// An empty list removes all drafts. Errors that reject the request are
// *AssistanceError; any other error is a server error.
func (s *AssistanceDraftService) SaveDrafts(
	intentID uuid.UUID,
	userID uuid.UUID,
	inputs []models.AssistanceDraftInput,
) (*models.SaveAssistanceDraftsResponse, error) {
	intent, err := s.intents.GetIntentByID(intentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get intent: %w", err)
	}
	if intent == nil {
		return nil, assistErr(http.StatusNotFound, AssistErrIntentNotFound, "intent not found")
	}
	if intent.UserID != userID {
		return nil, assistErr(http.StatusForbidden, AssistErrForbidden, "this booking intent belongs to another user")
	}
	if intent.Status != models.IntentStatusHeld && intent.Status != models.IntentStatusPaymentPending {
		return nil, assistErr(http.StatusConflict, AssistErrIntentStatus,
			"assistance can only be changed while the intent is held or payment_pending (current status: %s)", intent.Status)
	}
	if intent.IsExpired() {
		if err := s.intents.UpdateIntentExpired(intent.ID); err != nil {
			s.logger.WithError(err).WithField("intent_id", intent.ID).Warn("Failed to mark intent expired")
		}
		return nil, assistErr(http.StatusConflict, AssistErrIntentStatus, "intent has expired")
	}

	segments, err := collectIntentSegments(intent)
	if err != nil {
		return nil, err
	}

	// Tiers are only needed if there is a bus draft.
	tiers := map[string]database.TripAssistanceTier{}
	if hasServiceType(inputs, models.AssistanceServiceBus) {
		tiers, err = s.store.GetActiveTiersForTrips(segments.tripIDs())
		if err != nil {
			return nil, err
		}
	}

	// Special Assistance products are needed for every lounge visit, even with
	// no lounge drafts: a visit with an assistance pre-order needs its drafts.
	saProducts, err := s.store.GetSpecialAssistanceProducts(segments.preOrderProductIDs())
	if err != nil {
		return nil, err
	}

	now := s.now()
	drafts, busFare, aerr := buildAssistanceDrafts(intent, userID, inputs, segments, tiers, saProducts, now)
	if aerr != nil {
		return nil, aerr
	}

	snapshot := intent.PricingSnapshot
	snapshot.BusAssistanceFare = busFare // set, never added: saving twice gives the same total
	newTotal := snapshot.RecalculateTotal()
	snapshot.Total = newTotal
	snapshot.CalculatedAt = now

	// Payment has started with the old amount: only allow changes that keep it.
	if intent.Status == models.IntentStatusPaymentPending && !sameAmount(newTotal, intent.TotalAmount) {
		return nil, assistErr(http.StatusConflict, AssistErrPaymentInProgress,
			"payment is already in progress for %.2f; this change would make the total %.2f", intent.TotalAmount, newTotal)
	}

	err = s.store.ReplaceDrafts(intent.ID, intent.Status, intent.UpdatedAt, drafts, newTotal, snapshot)
	if errors.Is(err, database.ErrIntentChanged) {
		return nil, assistErr(http.StatusConflict, AssistErrIntentChanged,
			"the booking intent changed while saving; fetch it again and retry")
	}
	if errors.Is(err, database.ErrDuplicateAssistanceDraft) {
		return nil, assistErr(http.StatusUnprocessableEntity, AssistErrDuplicateTraveler,
			"a traveler has more than one draft for the same bus trip or lounge visit")
	}
	if err != nil {
		return nil, err
	}

	s.logger.WithFields(logrus.Fields{
		"intent_id":           intent.ID,
		"drafts":              len(drafts),
		"bus_assistance_fare": busFare,
		"new_total":           newTotal,
	}).Info("Assistance drafts saved")

	return &models.SaveAssistanceDraftsResponse{
		IntentID:          intent.ID,
		Status:            string(intent.Status),
		Drafts:            drafts,
		BusAssistanceFare: busFare,
		TotalAmount:       newTotal,
		Currency:          intent.Currency,
	}, nil
}

// ----------------------------------------------------------------------------
// What is on the intent
// ----------------------------------------------------------------------------

// loungeVisit is one lounge leg of the intent.
type loungeVisit struct {
	LoungeID   string
	GuestCount int
	PreOrders  []models.LoungeIntentPreOrder
}

// intentSegments lists the bus trips and lounge visits on an intent, by segment
// key (the leg type).
type intentSegments struct {
	// segment key -> scheduled trip ID -> set of trip seat IDs
	bus map[string]map[string]map[string]bool
	// segment key -> lounge visit
	lounges map[string]loungeVisit
}

func isBusSegment(key string) bool { return strings.HasPrefix(key, "bus_") }

func isLoungeSegment(key string) bool {
	return strings.HasPrefix(key, "lounge_") || key == string(models.LegTypeTransitLounge)
}

// collectIntentSegments reads the intent's legs. Where a leg type appears more
// than once, the first one is used, the same as the intent's Get*Intent helpers
// and ConfirmBooking.
func collectIntentSegments(intent *models.BookingIntent) (intentSegments, error) {
	seg := intentSegments{
		bus:     map[string]map[string]map[string]bool{},
		lounges: map[string]loungeVisit{},
	}
	for _, leg := range intent.Legs {
		key := string(leg.LegType)
		switch {
		case isBusSegment(key):
			if _, seen := seg.bus[key]; seen {
				continue
			}
			var p models.BusIntentPayload
			if err := json.Unmarshal(leg.LegIntent, &p); err != nil {
				return seg, fmt.Errorf("failed to read %s leg: %w", key, err)
			}
			trips := map[string]map[string]bool{}
			addSeats := func(tripID string, seats []models.BusIntentSeat) {
				if tripID == "" {
					return
				}
				if trips[tripID] == nil {
					trips[tripID] = map[string]bool{}
				}
				for _, st := range seats {
					trips[tripID][st.TripSeatID] = true
				}
			}
			addSeats(p.ScheduledTripID, p.Seats)
			for _, l := range p.Legs { // transit: several buses in one leg
				addSeats(l.ScheduledTripID, l.Seats)
			}
			seg.bus[key] = trips

		case isLoungeSegment(key):
			if _, seen := seg.lounges[key]; seen {
				continue
			}
			var p models.LoungeIntentPayload
			if err := json.Unmarshal(leg.LegIntent, &p); err != nil {
				return seg, fmt.Errorf("failed to read %s leg: %w", key, err)
			}
			guests := len(p.Guests)
			if guests == 0 {
				guests = p.GuestCount
			}
			seg.lounges[key] = loungeVisit{LoungeID: p.LoungeID, GuestCount: guests, PreOrders: p.PreOrders}
		}
	}
	return seg, nil
}

func (s intentSegments) tripIDs() []string {
	set := map[string]bool{}
	for _, trips := range s.bus {
		for id := range trips {
			set[id] = true
		}
	}
	return sortedKeys(set)
}

func (s intentSegments) preOrderProductIDs() []string {
	set := map[string]bool{}
	for _, v := range s.lounges {
		for _, po := range v.PreOrders {
			if po.ProductID != "" {
				set[po.ProductID] = true
			}
		}
	}
	return sortedKeys(set)
}

// ----------------------------------------------------------------------------
// Validation and pricing (no database)
// ----------------------------------------------------------------------------

// buildAssistanceDrafts checks every draft against the intent and returns the
// rows to save and the bus assistance fare. tiers maps trip ID to its tier;
// saProducts maps Special Assistance product ID to its lounge ID.
func buildAssistanceDrafts(
	intent *models.BookingIntent,
	userID uuid.UUID,
	inputs []models.AssistanceDraftInput,
	segments intentSegments,
	tiers map[string]database.TripAssistanceTier,
	saProducts map[string]string,
	now time.Time,
) ([]models.AssistanceRequest, float64, *AssistanceError) {
	drafts := make([]models.AssistanceRequest, 0, len(inputs))
	busFare := 0.0

	seenTravelerTrip := map[string]bool{}  // C2, bus: traveler + trip
	seenSeat := map[string]bool{}          // one draft per seat
	seenTravelerVisit := map[string]bool{} // C2, lounge: traveler + visit
	seenGuest := map[string]bool{}         // one draft per guest position
	loungeDraftCount := map[string]int{}   // segment -> drafts

	intentID := intent.ID

	for i, in := range inputs {
		travelerRef := strings.TrimSpace(in.TravelerRef)
		segmentKey := strings.TrimSpace(in.SegmentKey)

		if travelerRef == "" {
			return nil, 0, draftErr(i, AssistErrTravelerRefRequired, "traveler_ref is required")
		}
		if !in.Consent {
			return nil, 0, draftErr(i, AssistErrConsentRequired, "consent must be true")
		}
		if !models.AssistanceTypes[in.AssistanceType] {
			return nil, 0, draftErr(i, AssistErrInvalidAssistanceType,
				"assistance_type %q is not one of walking, wheelchair, boarding, vision, hearing, other", in.AssistanceType)
		}
		var notes *string
		if in.Notes != nil {
			n := strings.TrimSpace(*in.Notes)
			if utf8.RuneCountInString(n) > models.AssistanceNotesMaxLength {
				return nil, 0, draftErr(i, AssistErrNotesTooLong, "notes must be at most %d characters", models.AssistanceNotesMaxLength)
			}
			if n != "" {
				notes = &n
			}
		}

		draft := models.AssistanceRequest{
			ID:              uuid.New(),
			UserID:          userID,
			TravelerRef:     travelerRef,
			BookingIntentID: &intentID,
			SegmentKey:      segmentKey,
			ServiceType:     in.ServiceType,
			AssistanceType:  in.AssistanceType,
			Notes:           notes,
			Status:          models.AssistanceStatusDraft,
			ConsentGivenAt:  now,
		}

		switch in.ServiceType {
		case models.AssistanceServiceBus:
			if in.LoungeGuestPosition != nil {
				return nil, 0, draftErr(i, AssistErrInvalidFields, "lounge_guest_position is not allowed on a bus draft")
			}
			tripID := strings.TrimSpace(deref(in.ScheduledTripID))
			seatID := strings.TrimSpace(deref(in.TripSeatID))
			if tripID == "" || seatID == "" {
				return nil, 0, draftErr(i, AssistErrInvalidFields, "scheduled_trip_id and trip_seat_id are required on a bus draft")
			}
			trips, ok := segments.bus[segmentKey]
			if !ok {
				return nil, 0, draftErr(i, AssistErrTripNotOnIntent, "segment %q is not a bus trip on this intent", segmentKey)
			}
			if !trips[tripID][seatID] {
				return nil, 0, draftErr(i, AssistErrTripNotOnIntent,
					"trip %s with seat %s is not on segment %q of this intent", tripID, seatID, segmentKey)
			}
			tier, ok := tiers[tripID]
			if !ok {
				return nil, 0, draftErr(i, AssistErrNoActiveTier,
					"bus assistance isn't offered on trip %s: its bus owner has no active tier", tripID)
			}
			if k := travelerRef + "|" + tripID; seenTravelerTrip[k] {
				return nil, 0, draftErr(i, AssistErrDuplicateTraveler,
					"traveler %q already has a draft for trip %s", travelerRef, tripID)
			} else {
				seenTravelerTrip[k] = true
			}
			if k := tripID + "|" + seatID; seenSeat[k] {
				return nil, 0, draftErr(i, AssistErrDuplicateSeat, "seat %s already has a draft", seatID)
			} else {
				seenSeat[k] = true
			}

			price := tier.Price
			planID := tier.PricingPlanID
			draft.ScheduledTripID = &tripID
			draft.TripSeatID = &seatID
			draft.PricePaid = &price
			draft.PricingPlanID = &planID
			busFare += price

		case models.AssistanceServiceLounge:
			if in.ScheduledTripID != nil || in.TripSeatID != nil {
				return nil, 0, draftErr(i, AssistErrInvalidFields, "scheduled_trip_id and trip_seat_id are not allowed on a lounge draft")
			}
			visit, ok := segments.lounges[segmentKey]
			if !ok {
				return nil, 0, draftErr(i, AssistErrLoungeNotOnIntent, "segment %q is not a lounge visit on this intent", segmentKey)
			}
			if in.LoungeGuestPosition == nil {
				return nil, 0, draftErr(i, AssistErrInvalidFields, "lounge_guest_position is required on a lounge draft")
			}
			pos := *in.LoungeGuestPosition
			if pos < 1 || pos > visit.GuestCount {
				return nil, 0, draftErr(i, AssistErrInvalidGuestPosition,
					"lounge_guest_position must be between 1 and %d for segment %q", visit.GuestCount, segmentKey)
			}
			if k := travelerRef + "|" + segmentKey; seenTravelerVisit[k] {
				return nil, 0, draftErr(i, AssistErrDuplicateTraveler,
					"traveler %q already has a draft for segment %q", travelerRef, segmentKey)
			} else {
				seenTravelerVisit[k] = true
			}
			if k := fmt.Sprintf("%s|%d", segmentKey, pos); seenGuest[k] {
				return nil, 0, draftErr(i, AssistErrDuplicateGuest,
					"guest %d of segment %q already has a draft", pos, segmentKey)
			} else {
				seenGuest[k] = true
			}

			loungeID := visit.LoungeID
			draft.LoungeID = &loungeID
			draft.LoungeGuestPosition = &pos
			loungeDraftCount[segmentKey]++

		default:
			return nil, 0, draftErr(i, AssistErrInvalidServiceType, "service_type must be bus or lounge")
		}

		drafts = append(drafts, draft)
	}

	// T06: for each lounge visit, drafts = quantity of the Special Assistance
	// pre-order, so what the passenger pays matches what staff see.
	visitKeys := make([]string, 0, len(segments.lounges))
	for k := range segments.lounges {
		visitKeys = append(visitKeys, k)
	}
	sort.Strings(visitKeys)
	for _, key := range visitKeys {
		visit := segments.lounges[key]
		ordered := 0
		for _, po := range visit.PreOrders {
			if lounge, ok := saProducts[po.ProductID]; ok && lounge == visit.LoungeID {
				ordered += po.Quantity
			}
		}
		if sent := loungeDraftCount[key]; sent != ordered {
			return nil, 0, assistErr(http.StatusUnprocessableEntity, AssistErrQuantityMismatch,
				"segment %q has %d Special Assistance pre-order(s) but %d lounge draft(s); they must be equal", key, ordered, sent)
		}
	}

	return drafts, math.Round(busFare*100) / 100, nil
}

// ----------------------------------------------------------------------------
// Helpers
// ----------------------------------------------------------------------------

func hasServiceType(inputs []models.AssistanceDraftInput, serviceType string) bool {
	for _, in := range inputs {
		if in.ServiceType == serviceType {
			return true
		}
	}
	return false
}

// sameAmount compares two amounts to the cent.
func sameAmount(a, b float64) bool {
	return math.Round(a*100) == math.Round(b*100)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
