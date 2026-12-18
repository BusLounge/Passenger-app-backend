package database

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// Special Assistance drafts of an intent that will never be paid are expired
// (SCRUM-14): when the intent expires, when the passenger cancels it, and by a
// clean-up for intents left past their expiry time without being confirmed.
// Only drafts change. Seats, holds and requests of confirmed bookings don't.

// History notes for drafts expired without a booking.
const (
	draftExpiredIntentNote   = "Payment was not completed in time"
	draftCancelledIntentNote = "The passenger cancelled before paying"
)

// StaleDraftGrace is how long after an intent's expiry time the clean-up waits
// before expiring its drafts, so it never races a confirmation that checked
// the expiry time just before it passed.
const StaleDraftGrace = 10 * time.Minute

// expireIntentDraftsTx expires the intent's drafts, inside the caller's
// transaction, once the intent is expired or cancelled, and writes a history
// row for each. If the intent is in any other status (for example a
// confirmation got there first), nothing changes.
func expireIntentDraftsTx(tx *sqlx.Tx, intentID uuid.UUID, note string) (int, error) {
	var n int
	err := tx.Get(&n, `
		WITH expired AS (
			UPDATE assistance_requests ar
			   SET status = 'expired'
			 WHERE ar.booking_intent_id = $1
			   AND ar.status = 'draft'
			   AND EXISTS (SELECT 1 FROM booking_intents bi
			                WHERE bi.id = $1 AND bi.status IN ('expired', 'cancelled'))
			RETURNING ar.id
		), history AS (
			INSERT INTO assistance_status_events (request_id, previous_status, new_status, updated_by_role, notes)
			SELECT id, 'draft', 'expired', 'system', $2 FROM expired
		)
		SELECT count(*) FROM expired`, intentID, note)
	if err != nil {
		return 0, fmt.Errorf("failed to expire assistance drafts: %w", err)
	}
	return n, nil
}

// ExpireStaleAssistanceDrafts expires the drafts of every intent that is more
// than grace past its expiry time and not confirmed or being confirmed. Such an
// intent can no longer be confirmed (confirmation refuses an expired intent).
// It catches intents the expiry job never picks up, such as those left in
// payment_pending, and drafts left from before drafts were expired with their
// intent. It touches only drafts, never seats or holds. Returns how many
// drafts it expired.
func (r *BookingIntentRepository) ExpireStaleAssistanceDrafts(grace time.Duration) (int, error) {
	var n int
	err := r.db.Get(&n, `
		WITH expired AS (
			UPDATE assistance_requests ar
			   SET status = 'expired'
			  FROM booking_intents bi
			 WHERE bi.id = ar.booking_intent_id
			   AND ar.status = 'draft'
			   AND bi.status NOT IN ('confirmed', 'confirming')
			   AND bi.expires_at < NOW() - make_interval(secs => $1)
			RETURNING ar.id
		), history AS (
			INSERT INTO assistance_status_events (request_id, previous_status, new_status, updated_by_role, notes)
			SELECT id, 'draft', 'expired', 'system', $2 FROM expired
		)
		SELECT count(*) FROM expired`, grace.Seconds(), draftExpiredIntentNote)
	if err != nil {
		return 0, fmt.Errorf("failed to expire stale assistance drafts: %w", err)
	}
	return n, nil
}
