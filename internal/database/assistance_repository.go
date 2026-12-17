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
