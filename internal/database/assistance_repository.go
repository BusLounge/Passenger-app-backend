package database

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// ErrIntentChanged is returned by ReplaceDrafts when the intent's status or
// row changed after it was read (for example payment started, or a lounge was
// added in the meantime). The caller should re-read and retry.
var ErrIntentChanged = errors.New("booking intent changed while saving assistance drafts")

// ErrDuplicateAssistanceDraft is returned when the database rejects a draft as a
// duplicate (one traveler twice on the same bus trip or lounge visit, C2).
var ErrDuplicateAssistanceDraft = errors.New("duplicate assistance draft")

// AssistanceRepository handles assistance_requests and the bus assistance tier lookup.
type AssistanceRepository struct {
	db *sqlx.DB
}

// NewAssistanceRepository creates a new AssistanceRepository
func NewAssistanceRepository(db *sqlx.DB) *AssistanceRepository {
	return &AssistanceRepository{db: db}
}

// TripAssistanceTier is the tier that applies to a trip: the active agreement of
// the trip's bus owner.
type TripAssistanceTier struct {
	TripID        string  `db:"trip_id"`
	PricingPlanID string  `db:"pricing_plan_id"`
	Price         float64 `db:"price_per_trip"`
}

// GetActiveTiersForTrips returns, for each trip that has one, the tier its bus
// owner has chosen. Trips whose owner has no active agreement are left out of
// the map (T04).
//
// The owner is taken from the trip's schedule, then the owner route, then the
// route permit (A4, C7). The trip's own route and permit override the
// schedule's, as elsewhere in this backend. An agreement applies when it is
// active, has started and hasn't ended; its tier must still be published.
func (r *AssistanceRepository) GetActiveTiersForTrips(tripIDs []string) (map[string]TripAssistanceTier, error) {
	result := make(map[string]TripAssistanceTier)
	if len(tripIDs) == 0 {
		return result, nil
	}

	query := `
		SELECT DISTINCT ON (st.id)
			st.id::text      AS trip_id,
			p.id::text       AS pricing_plan_id,
			p.price_per_trip AS price_per_trip
		FROM scheduled_trips st
		LEFT JOIN trip_schedules ts    ON ts.id  = st.trip_schedule_id
		LEFT JOIN bus_owner_routes bor ON bor.id = COALESCE(st.bus_owner_route_id, ts.bus_owner_route_id)
		LEFT JOIN route_permits rp     ON rp.id  = COALESCE(st.permit_id, ts.permit_id)
		JOIN bus_owner_pricing_agreements ag
			ON ag.bus_owner_id = COALESCE(ts.bus_owner_id, bor.bus_owner_id, rp.bus_owner_id)
			AND ag.status = 'active'
			AND ag.ended_at IS NULL
			AND ag.effective_from <= NOW()
		JOIN bus_service_pricing p
			ON p.id = ag.pricing_id
			AND p.status = 'published'
		WHERE st.id = ANY($1::uuid[])
		ORDER BY st.id, ag.effective_from DESC`

	var rows []TripAssistanceTier
	if err := r.db.Select(&rows, query, pq.Array(tripIDs)); err != nil {
		return nil, fmt.Errorf("failed to look up assistance tiers: %w", err)
	}
	for _, row := range rows {
		result[row.TripID] = row
	}
	return result, nil
}

// GetSpecialAssistanceProducts returns, among the given lounge product IDs, the
// ones that are a lounge's Special Assistance service, mapped to their lounge ID.
func (r *AssistanceRepository) GetSpecialAssistanceProducts(productIDs []string) (map[string]string, error) {
	result := make(map[string]string)
	if len(productIDs) == 0 {
		return result, nil
	}

	// Pre-order product IDs come from the app via the intent payload; skip any
	// that aren't UUIDs rather than failing the whole query.
	valid := make([]string, 0, len(productIDs))
	for _, id := range productIDs {
		if _, err := uuid.Parse(id); err == nil {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return result, nil
	}

	query := `
		SELECT id::text AS id, lounge_id::text AS lounge_id
		FROM lounge_products
		WHERE id = ANY($1::uuid[])
		  AND category_id = $2
		  AND product_type::text = 'service'`

	var rows []struct {
		ID       string `db:"id"`
		LoungeID string `db:"lounge_id"`
	}
	if err := r.db.Select(&rows, query, pq.Array(valid), models.SpecialAssistanceCategoryID); err != nil {
		return nil, fmt.Errorf("failed to look up special assistance products: %w", err)
	}
	for _, row := range rows {
		result[row.ID] = row.LoungeID
	}
	return result, nil
}

// LoungeAssistanceService is a lounge's Special Assistance product.
type LoungeAssistanceService struct {
	LoungeID  uuid.UUID `db:"lounge_id"`
	ProductID uuid.UUID `db:"product_id"`
	Price     float64   `db:"price"`
}

// GetLoungeAssistanceServices returns, for each of the given lounges that sells
// it, the Special Assistance service a passenger can pre-order: a 'service'
// product in the Special Assistance category that is active and available or
// pre-orderable (the rule the pre-order check applies, SCRUM-13). Lounges
// without one are left out of the map. If a lounge has more than one, the
// oldest is used. One query for any number of lounges.
func (r *AssistanceRepository) GetLoungeAssistanceServices(loungeIDs []uuid.UUID) (map[uuid.UUID]LoungeAssistanceService, error) {
	result := make(map[uuid.UUID]LoungeAssistanceService)
	if len(loungeIDs) == 0 {
		return result, nil
	}

	query := `
		SELECT DISTINCT ON (lounge_id)
			lounge_id, id AS product_id, price
		FROM lounge_products
		WHERE lounge_id = ANY($1::uuid[])
		  AND category_id = $2
		  AND product_type::text = 'service'
		  AND COALESCE(is_active, TRUE)
		  AND (COALESCE(is_available, TRUE) OR COALESCE(is_pre_orderable, FALSE))
		ORDER BY lounge_id, created_at, id`

	ids := make([]string, len(loungeIDs))
	for i, id := range loungeIDs {
		ids[i] = id.String()
	}
	var rows []LoungeAssistanceService
	if err := r.db.Select(&rows, query, pq.Array(ids), models.SpecialAssistanceCategoryID); err != nil {
		return nil, fmt.Errorf("failed to look up lounge special assistance: %w", err)
	}
	for _, row := range rows {
		result[row.LoungeID] = row
	}
	return result, nil
}

// ReplaceDrafts replaces all draft requests of an intent and saves the intent's
// new total, in one transaction. The intent row is locked first and must still
// have the status and updated_at the caller read; otherwise nothing is written
// and ErrIntentChanged is returned. No status history is written for drafts.
func (r *AssistanceRepository) ReplaceDrafts(
	intentID uuid.UUID,
	expectedStatus models.BookingIntentStatus,
	expectedUpdatedAt time.Time,
	drafts []models.AssistanceRequest,
	newTotal float64,
	snapshot models.PricingSnapshot,
) error {
	snapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("failed to marshal pricing snapshot: %w", err)
	}

	tx, err := r.db.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var status models.BookingIntentStatus
	var updatedAt time.Time
	err = tx.QueryRow(
		`SELECT status, updated_at FROM booking_intents WHERE id = $1 FOR UPDATE`, intentID,
	).Scan(&status, &updatedAt)
	if err != nil {
		return fmt.Errorf("failed to lock intent: %w", err)
	}
	if status != expectedStatus || !updatedAt.Equal(expectedUpdatedAt) {
		return ErrIntentChanged
	}

	if _, err := tx.Exec(
		`DELETE FROM assistance_requests WHERE booking_intent_id = $1 AND status = 'draft'`, intentID,
	); err != nil {
		return fmt.Errorf("failed to delete old drafts: %w", err)
	}

	insert := `
		INSERT INTO assistance_requests (
			id, user_id, traveler_ref, booking_intent_id, segment_key, service_type,
			scheduled_trip_id, trip_seat_id, price_paid, pricing_plan_id,
			lounge_id, lounge_guest_position,
			assistance_type, notes, status, consent_given_at
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12,
			$13, $14, $15, $16
		)`
	for _, d := range drafts {
		_, err := tx.Exec(insert,
			d.ID, d.UserID, d.TravelerRef, d.BookingIntentID, d.SegmentKey, d.ServiceType,
			d.ScheduledTripID, d.TripSeatID, d.PricePaid, d.PricingPlanID,
			d.LoungeID, d.LoungeGuestPosition,
			d.AssistanceType, d.Notes, d.Status, d.ConsentGivenAt,
		)
		if err != nil {
			var pqErr *pq.Error
			if errors.As(err, &pqErr) && pqErr.Code == "23505" {
				return ErrDuplicateAssistanceDraft
			}
			return fmt.Errorf("failed to insert draft: %w", err)
		}
	}

	if _, err := tx.Exec(
		`UPDATE booking_intents SET total_amount = $1, pricing_snapshot = $2, updated_at = NOW() WHERE id = $3`,
		newTotal, string(snapshotJSON), intentID,
	); err != nil {
		return fmt.Errorf("failed to update intent total: %w", err)
	}

	return tx.Commit()
}

// ============================================================================
// ACTIVATING DRAFTS ON CONFIRMATION (SCRUM-14)
// ============================================================================

// ConfirmedLoungeBooking is a lounge booking ConfirmBooking has just created
// for one lounge visit of the intent: the visit's segment key, the booking,
// and its guests in the order the passenger listed them (guest position 1 is
// GuestIDs[0]).
type ConfirmedLoungeBooking struct {
	SegmentKey      string
	LoungeBookingID uuid.UUID
	GuestIDs        []uuid.UUID
}

// DraftActivation counts what ActivateDraftsAndConfirmIntent did.
type DraftActivation struct {
	Activated int // drafts now 'requested'
	Expired   int // drafts that couldn't be linked to a booking, now 'expired'
}

// draftExpiredOnConfirmNote is the history note on a draft expired at
// confirmation because its seat or lounge booking wasn't created.
const draftExpiredOnConfirmNote = "The booking for this part of the trip could not be created"

// ActivateDraftsAndConfirmIntent turns the intent's assistance drafts into
// requests staff can see, and marks the intent confirmed, in one transaction:
// either both happen or neither does.
//
//   - A bus draft is linked to the bus_booking_seats row booked for its trip
//     seat under bookingID.
//   - A lounge draft is linked to the lounge booking of its segment and to the
//     guest at its position.
//   - A draft that can't be linked (its lounge booking failed, or its seat
//     wasn't booked) is expired instead.
//
// Each changed request gets its first history row (from 'draft', role system).
// The price saved on a bus draft is kept. Only rows still in 'draft' are
// touched, so running it again changes nothing. bookingID is the master
// booking; with uuid.Nil every draft is expired.
func (r *AssistanceRepository) ActivateDraftsAndConfirmIntent(
	intentID, bookingID uuid.UUID,
	lounges []ConfirmedLoungeBooking,
) (DraftActivation, error) {
	var result DraftActivation

	tx, err := r.db.Beginx()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	var status string
	if err := tx.QueryRow(`SELECT status FROM booking_intents WHERE id = $1 FOR UPDATE`, intentID).Scan(&status); err != nil {
		return result, fmt.Errorf("failed to lock intent: %w", err)
	}
	switch models.BookingIntentStatus(status) {
	case models.IntentStatusHeld, models.IntentStatusPaymentPending, models.IntentStatusConfirming:
	default:
		return result, fmt.Errorf("intent not in valid status for confirmation")
	}

	var activated []string
	if bookingID != uuid.Nil {
		// Bus: the seat booked for the draft's trip seat, in this booking
		// (outbound, transit and return buses are all under it).
		var bus []string
		if err := tx.Select(&bus, `
			UPDATE assistance_requests ar
			   SET status = 'requested', booking_id = $2, bus_booking_seat_id = bbs.id
			  FROM bus_booking_seats bbs
			  JOIN bus_bookings bb ON bb.id = bbs.bus_booking_id
			 WHERE ar.booking_intent_id = $1
			   AND ar.status = 'draft'
			   AND ar.service_type = 'bus'
			   AND bb.booking_id = $2
			   AND bbs.trip_seat_id = ar.trip_seat_id
			RETURNING ar.id::text`, intentID, bookingID); err != nil {
			return result, fmt.Errorf("failed to activate bus drafts: %w", err)
		}
		activated = append(activated, bus...)

		// Lounge: one row per (segment, guest position) that has a booking.
		var segs, bookings, guests []string
		var positions []int64
		for _, l := range lounges {
			for i, guestID := range l.GuestIDs {
				segs = append(segs, l.SegmentKey)
				bookings = append(bookings, l.LoungeBookingID.String())
				positions = append(positions, int64(i+1))
				guests = append(guests, guestID.String())
			}
		}
		if len(segs) > 0 {
			var lounge []string
			if err := tx.Select(&lounge, `
				UPDATE assistance_requests ar
				   SET status = 'requested', booking_id = $2,
				       lounge_booking_id = m.lounge_booking_id, lounge_booking_guest_id = m.guest_id
				  FROM unnest($3::text[], $4::uuid[], $5::int[], $6::uuid[])
				       AS m(segment_key, lounge_booking_id, position, guest_id)
				 WHERE ar.booking_intent_id = $1
				   AND ar.status = 'draft'
				   AND ar.service_type = 'lounge'
				   AND ar.segment_key = m.segment_key
				   AND ar.lounge_guest_position = m.position
				RETURNING ar.id::text`,
				intentID, bookingID, pq.Array(segs), pq.Array(bookings), pq.Array(positions), pq.Array(guests)); err != nil {
				return result, fmt.Errorf("failed to activate lounge drafts: %w", err)
			}
			activated = append(activated, lounge...)
		}
	}

	// Whatever is still a draft has nothing to link to and never will.
	var expired []string
	if err := tx.Select(&expired, `
		UPDATE assistance_requests SET status = 'expired'
		 WHERE booking_intent_id = $1 AND status = 'draft'
		RETURNING id::text`, intentID); err != nil {
		return result, fmt.Errorf("failed to expire unlinked drafts: %w", err)
	}

	history := `
		INSERT INTO assistance_status_events (request_id, previous_status, new_status, updated_by_role, notes)
		SELECT unnest($1::uuid[]), 'draft', $2, 'system', $3`
	if len(activated) > 0 {
		if _, err := tx.Exec(history, pq.Array(activated), "requested", nil); err != nil {
			return result, fmt.Errorf("failed to write history of activated requests: %w", err)
		}
	}
	if len(expired) > 0 {
		if _, err := tx.Exec(history, pq.Array(expired), "expired", draftExpiredOnConfirmNote); err != nil {
			return result, fmt.Errorf("failed to write history of expired drafts: %w", err)
		}
	}

	// Same update as BookingIntentRepository.UpdateIntentConfirmed.
	if _, err := tx.Exec(`
		UPDATE booking_intents
		   SET status = 'confirmed', confirmed_at = NOW(), updated_at = NOW()
		 WHERE id = $1`, intentID); err != nil {
		return result, fmt.Errorf("failed to mark intent as confirmed: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return result, err
	}
	result.Activated, result.Expired = len(activated), len(expired)
	return result, nil
}

// ============================================================================
// REQUESTS IN BOOKING DETAILS (SCRUM-14)
// ============================================================================

// GetRequestsForBooking returns a booking's assistance requests with their
// history, oldest change first: the requests linked to the booking, and those
// of its intent that expired at confirmation (their part of the trip wasn't
// booked, so they have no booking link). Drafts are never included. Bus
// requests come first, then lounge, each by segment and traveler. Two queries
// for any number of requests.
func (r *AssistanceRepository) GetRequestsForBooking(bookingID, bookingIntentID string) ([]models.AssistanceRequestDetail, error) {
	requests := []models.AssistanceRequestDetail{}

	var intentID *string
	if bookingIntentID != "" {
		intentID = &bookingIntentID
	}
	query := `
		SELECT ar.id::text, ar.service_type, ar.segment_key, ar.traveler_ref, ar.assistance_type,
		       ar.notes, ar.status, ar.price_paid::float8 AS price_paid, ar.created_at,
		       ar.scheduled_trip_id::text, ar.trip_seat_id::text, ts.seat_number,
		       ar.lounge_id::text, ar.lounge_booking_id::text, ar.lounge_guest_position, lbg.guest_name
		  FROM assistance_requests ar
		  LEFT JOIN trip_seats ts             ON ts.id  = ar.trip_seat_id
		  LEFT JOIN lounge_booking_guests lbg ON lbg.id = ar.lounge_booking_guest_id
		 WHERE ar.status <> 'draft'
		   AND (ar.booking_id = $1::uuid
		        OR ($2::uuid IS NOT NULL AND ar.booking_intent_id = $2::uuid AND ar.booking_id IS NULL))
		 ORDER BY CASE ar.service_type WHEN 'bus' THEN 0 ELSE 1 END, ar.segment_key, ar.traveler_ref, ar.created_at`
	if err := r.db.Select(&requests, query, bookingID, intentID); err != nil {
		return nil, fmt.Errorf("failed to get assistance requests: %w", err)
	}
	if len(requests) == 0 {
		return requests, nil
	}

	ids := make([]string, len(requests))
	byID := make(map[string]*models.AssistanceRequestDetail, len(requests))
	for i := range requests {
		requests[i].History = []models.AssistanceHistoryEntry{}
		ids[i] = requests[i].ID
		byID[requests[i].ID] = &requests[i]
	}

	var events []models.AssistanceHistoryEntry
	if err := r.db.Select(&events, `
		SELECT request_id::text, created_at, previous_status, new_status, updated_by_role, notes
		  FROM assistance_status_events
		 WHERE request_id = ANY($1::uuid[])
		 ORDER BY created_at, id`, pq.Array(ids)); err != nil {
		return nil, fmt.Errorf("failed to get assistance history: %w", err)
	}
	for _, e := range events {
		if req := byID[e.RequestID]; req != nil {
			req.History = append(req.History, e)
		}
	}
	return requests, nil
}
