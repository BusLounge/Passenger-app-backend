package assistance_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/smarttransit/sms-auth-backend/internal/handlers"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBookingAssistance is an in-memory bookingAssistanceStore.
type fakeBookingAssistance struct {
	requests            []models.AssistanceRequestDetail
	err                 error
	bookingID, intentID string
}

func (f *fakeBookingAssistance) GetRequestsForBooking(bookingID, intentID string) ([]models.AssistanceRequestDetail, error) {
	f.bookingID, f.intentID = bookingID, intentID
	return f.requests, f.err
}

func sampleRequest() models.AssistanceRequestDetail {
	price := 125.0
	seat := "S1"
	note := "booked"
	from := "draft"
	return models.AssistanceRequestDetail{
		ID: "req-1", ServiceType: "bus", SegmentKey: "bus_outbound", TravelerRef: "t1",
		AssistanceType: "boarding", Status: "requested", PricePaid: &price, SeatNumber: &seat,
		CreatedAt: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC),
		History: []models.AssistanceHistoryEntry{
			{At: time.Date(2026, 12, 18, 9, 5, 0, 0, time.UTC), From: &from, To: "requested", Role: "system", Note: &note},
		},
	}
}

func TestWithAssistanceRequests(t *testing.T) {
	booking := &models.MasterBooking{ID: "booking-1", BookingIntentID: "intent-1", BookingReference: "BL-123"}

	t.Run("adds the booking's requests, looked up by booking and intent", func(t *testing.T) {
		store := &fakeBookingAssistance{requests: []models.AssistanceRequestDetail{sampleRequest()}}
		h := handlers.NewAppBookingHandlerForTest(store)

		resp := h.WithAssistanceRequestsForTest(booking)

		assert.Equal(t, "booking-1", store.bookingID)
		assert.Equal(t, "intent-1", store.intentID)
		assert.Same(t, booking, resp.MasterBooking)
		require.Len(t, resp.AssistanceRequests, 1)
		assert.Equal(t, "req-1", resp.AssistanceRequests[0].ID)
	})

	t.Run("no requests: an empty list", func(t *testing.T) {
		h := handlers.NewAppBookingHandlerForTest(&fakeBookingAssistance{requests: []models.AssistanceRequestDetail{}})
		assert.Empty(t, h.WithAssistanceRequestsForTest(booking).AssistanceRequests)
	})

	t.Run("if the lookup fails the booking is still returned, with an empty list", func(t *testing.T) {
		h := handlers.NewAppBookingHandlerForTest(&fakeBookingAssistance{err: errors.New("db down")})
		var resp handlers.BookingDetailsResponseForTest
		assert.NotPanics(t, func() { resp = h.WithAssistanceRequestsForTest(booking) })
		assert.Same(t, booking, resp.MasterBooking)
		assert.NotNil(t, resp.AssistanceRequests)
		assert.Empty(t, resp.AssistanceRequests)
	})

	t.Run("no store configured: an empty list", func(t *testing.T) {
		resp := (&handlers.AppBookingHandler{}).WithAssistanceRequestsForTest(booking)
		assert.NotNil(t, resp.AssistanceRequests)
		assert.Empty(t, resp.AssistanceRequests)
	})

	t.Run("a nil repository is not used", func(t *testing.T) {
		assert.Nil(t, handlers.NewAppBookingHandler(nil, nil, nil, nil, nil, nil, nil, nil).AssistanceStoreForTest())
	})
}

func TestBookingDetailsJSON(t *testing.T) {
	booking := &models.MasterBooking{ID: "booking-1", BookingReference: "BL-123"}

	decode := func(resp handlers.BookingDetailsResponseForTest) map[string]any {
		raw, err := json.Marshal(resp)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		return m
	}

	t.Run("the booking's fields stay at the top level, next to assistance_requests", func(t *testing.T) {
		m := decode(handlers.BookingDetailsResponseForTest{MasterBooking: booking, AssistanceRequests: []models.AssistanceRequestDetail{sampleRequest()}})
		assert.Equal(t, "booking-1", m["id"])
		assert.Equal(t, "BL-123", m["booking_reference"])

		reqs := m["assistance_requests"].([]any)
		require.Len(t, reqs, 1)
		r := reqs[0].(map[string]any)
		assert.Equal(t, "requested", r["status"])
		assert.Equal(t, 125.0, r["price_paid"])
		assert.Equal(t, "S1", r["seat_number"])
		hist := r["history"].([]any)
		require.Len(t, hist, 1)
		assert.Equal(t, map[string]any{"at": "2026-12-18T09:05:00Z", "from": "draft", "to": "requested", "role": "system", "note": "booked"}, hist[0])
	})

	t.Run("no requests: an empty list, not null", func(t *testing.T) {
		m := decode(handlers.BookingDetailsResponseForTest{MasterBooking: booking, AssistanceRequests: []models.AssistanceRequestDetail{}})
		assert.Equal(t, []any{}, m["assistance_requests"])
	})
}
