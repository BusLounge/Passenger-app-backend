package database

import (
	"fmt"

	"github.com/jmoiron/sqlx"
)

// Special Assistance requests follow their booking when a passenger cancels it
// (SCRUM-14). Only requests no one has started on are cancelled: requested and
// acknowledged. A request that is in progress, completed, unable to assist,
// already cancelled or expired keeps its status.

// assistanceCancelScope says which requests a cancellation reaches.
type assistanceCancelScope int

const (
	// The whole master booking: its bus seats, its lounge bookings (return
	// lounges included) and any request linked to the booking itself.
	assistanceScopeBooking assistanceCancelScope = iota
	// One bus leg, matched the way the leg cancel in CancelBooking matches it:
	// by bus booking ID, or by master booking ID.
	assistanceScopeBusLeg
	// One lounge booking.
	assistanceScopeLoungeBooking
)

// History notes, one per kind of cancellation.
const (
	assistanceNoteBookingCancelled = "The passenger cancelled the booking"
	assistanceNoteLegCancelled     = "The passenger cancelled this part of the trip"
	assistanceNoteLoungeCancelled  = "The passenger cancelled the lounge booking"
)

// AssistanceCancellation is what one cancellation did to assistance requests.
type AssistanceCancellation struct {
	Cancelled    int     `db:"cancelled"`
	BusPricePaid float64 `db:"bus_price_paid"` // sum of price_paid of the bus requests cancelled
}

func (a *AssistanceCancellation) add(b AssistanceCancellation) {
	a.Cancelled += b.Cancelled
	a.BusPricePaid += b.BusPricePaid
}

// condition returns the WHERE condition for a scope, on assistance_requests
// ar, with the scope's ID as $1.
func (s assistanceCancelScope) condition() (string, error) {
	switch s {
	case assistanceScopeBooking:
		return `ar.booking_id = $1::uuid
		     OR ar.lounge_booking_id IN (SELECT lb.id FROM lounge_bookings lb
		                                  WHERE lb.master_booking_id = $1::uuid OR lb.id = $1::uuid)
		     OR ar.bus_booking_seat_id IN (SELECT bbs.id FROM bus_booking_seats bbs
		                                     JOIN bus_bookings bb ON bb.id = bbs.bus_booking_id
		                                    WHERE bb.booking_id = $1::uuid)`, nil
	case assistanceScopeBusLeg:
		return `ar.bus_booking_seat_id IN (SELECT bbs.id FROM bus_booking_seats bbs
		                                    WHERE bbs.bus_booking_id::text = $1
		                                       OR bbs.bus_booking_id IN (SELECT bb.id FROM bus_bookings bb
		                                                                  WHERE bb.booking_id::text = $1))`, nil
	case assistanceScopeLoungeBooking:
		return `ar.lounge_booking_id::text = $1`, nil
	}
	return "", fmt.Errorf("unknown assistance cancel scope %d", s)
}

// cancelAssistanceRequestsTx cancels the requested and acknowledged requests in
// scope, inside the caller's transaction, and writes a history row for each,
// with the passenger as actor. Locking the rows first means a conductor or
// lounge staff update running at the same time is either seen (the request is
// then left alone) or waits until this transaction ends.
func cancelAssistanceRequestsTx(tx *sqlx.Tx, scope assistanceCancelScope, scopeID, passengerID, note string) (AssistanceCancellation, error) {
	var result AssistanceCancellation
	cond, err := scope.condition()
	if err != nil {
		return result, err
	}

	query := `
		WITH target AS (
			SELECT ar.id, ar.status AS old_status
			  FROM assistance_requests ar
			 WHERE (` + cond + `)
			   AND ar.status IN ('requested', 'acknowledged')
			   FOR UPDATE OF ar
		), cancelled AS (
			UPDATE assistance_requests ar
			   SET status = 'cancelled'
			  FROM target t
			 WHERE ar.id = t.id
			RETURNING ar.id, t.old_status, ar.service_type, ar.price_paid
		), history AS (
			INSERT INTO assistance_status_events
				(request_id, previous_status, new_status, updated_by, updated_by_role, notes)
			SELECT id, old_status, 'cancelled', $2::uuid, 'passenger', $3
			  FROM cancelled
		)
		SELECT count(*) AS cancelled,
		       COALESCE(sum(price_paid) FILTER (WHERE service_type = 'bus'), 0)::float8 AS bus_price_paid
		  FROM cancelled`

	if err := tx.Get(&result, query, scopeID, passengerID, note); err != nil {
		return result, fmt.Errorf("failed to cancel assistance requests: %w", err)
	}
	return result, nil
}
