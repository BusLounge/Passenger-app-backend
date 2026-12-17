package services

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ----------------------------------------------------------------------------
// Fixtures
// ----------------------------------------------------------------------------

const (
	tTrip1     = "aaaaaaaa-0000-0000-0000-000000000001" // outbound, paid tier
	tTrip2     = "aaaaaaaa-0000-0000-0000-000000000002" // outbound transit bus, free tier
	tTripRet   = "aaaaaaaa-0000-0000-0000-000000000003" // return, no tier
	tSeatA     = "bbbbbbbb-0000-0000-0000-00000000000a"
	tSeatB     = "bbbbbbbb-0000-0000-0000-00000000000b"
	tSeatC     = "bbbbbbbb-0000-0000-0000-00000000000c"
	tSeatD     = "bbbbbbbb-0000-0000-0000-00000000000d"
	tSeatR     = "bbbbbbbb-0000-0000-0000-00000000000e"
	tLounge    = "cccccccc-0000-0000-0000-000000000001"
	tSAProduct = "dddddddd-0000-0000-0000-000000000001"
	tCoffee    = "dddddddd-0000-0000-0000-000000000002"
	tPaidTier  = "eeeeeeee-0000-0000-0000-000000000001"
	tFreeTier  = "eeeeeeee-0000-0000-0000-000000000002"
)

func legJSON(t *testing.T, v interface{}) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

// testIntent: outbound bus (trip 1 seats A+B, transit bus trip 2 seats C+D),
// return bus (trip 3 seat R), and a pre-trip lounge for 2 guests with
// saQty Special Assistance pre-orders.
func testIntent(t *testing.T, userID uuid.UUID, saQty int) *models.BookingIntent {
	t.Helper()
	outbound := models.BusIntentPayload{
		ScheduledTripID: tTrip1,
		Seats:           []models.BusIntentSeat{{TripSeatID: tSeatA}, {TripSeatID: tSeatB}},
		Legs: []models.BusIntentLegPayload{
			{ScheduledTripID: tTrip1, Seats: []models.BusIntentSeat{{TripSeatID: tSeatA}, {TripSeatID: tSeatB}}},
			{ScheduledTripID: tTrip2, Seats: []models.BusIntentSeat{{TripSeatID: tSeatC}, {TripSeatID: tSeatD}}},
		},
	}
	ret := models.BusIntentPayload{ScheduledTripID: tTripRet, Seats: []models.BusIntentSeat{{TripSeatID: tSeatR}}}
	preOrders := []models.LoungeIntentPreOrder{{ProductID: tCoffee, Quantity: 3}}
	if saQty > 0 {
		preOrders = append(preOrders, models.LoungeIntentPreOrder{ProductID: tSAProduct, Quantity: saQty})
	}
	lounge := models.LoungeIntentPayload{
		LoungeID:   tLounge,
		GuestCount: 2,
		Guests:     []models.LoungeIntentGuest{{GuestName: "A"}, {GuestName: "B"}},
		PreOrders:  preOrders,
	}
	return &models.BookingIntent{
		ID:          uuid.New(),
		UserID:      userID,
		Status:      models.IntentStatusHeld,
		Currency:    "LKR",
		TotalAmount: 2600,
		PricingSnapshot: models.PricingSnapshot{
			BusFare: 2000, PreLoungeFare: 600, Total: 2600, Currency: "LKR",
		},
		ExpiresAt: time.Now().Add(10 * time.Minute),
		UpdatedAt: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC),
		Legs: []models.BookingIntentLeg{
			{LegType: models.LegTypeBusOutbound, LegIntent: legJSON(t, outbound)},
			{LegType: models.LegTypeBusReturn, LegIntent: legJSON(t, ret)},
			{LegType: models.LegTypeLoungePreOutbound, LegIntent: legJSON(t, lounge)},
		},
	}
}

type fakeIntentStore struct {
	intent        *models.BookingIntent
	err           error
	expiredCalled bool
}

func (f *fakeIntentStore) GetIntentByID(id uuid.UUID) (*models.BookingIntent, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.intent == nil || f.intent.ID != id {
		return nil, nil
	}
	return f.intent, nil
}

func (f *fakeIntentStore) UpdateIntentExpired(uuid.UUID) error {
	f.expiredCalled = true
	return nil
}

// fakeDraftStore keeps the saved drafts and applies the new total to the
// intent, like the real transaction does.
type fakeDraftStore struct {
	intent     *models.BookingIntent
	tiers      map[string]database.TripAssistanceTier
	saProducts map[string]string
	replaceErr error
	saved      []models.AssistanceRequest
	calls      int
}

func (f *fakeDraftStore) GetActiveTiersForTrips([]string) (map[string]database.TripAssistanceTier, error) {
	return f.tiers, nil
}

func (f *fakeDraftStore) GetSpecialAssistanceProducts([]string) (map[string]string, error) {
	return f.saProducts, nil
}

func (f *fakeDraftStore) ReplaceDrafts(_ uuid.UUID, _ models.BookingIntentStatus, _ time.Time,
	drafts []models.AssistanceRequest, newTotal float64, snapshot models.PricingSnapshot) error {
	f.calls++
	if f.replaceErr != nil {
		return f.replaceErr
	}
	f.saved = drafts
	f.intent.TotalAmount = newTotal
	f.intent.PricingSnapshot = snapshot
	return nil
}

func newTestAssistanceService(t *testing.T, saQty int) (*AssistanceDraftService, *models.BookingIntent, *fakeDraftStore, uuid.UUID) {
	t.Helper()
	userID := uuid.New()
	intent := testIntent(t, userID, saQty)
	store := &fakeDraftStore{
		intent: intent,
		tiers: map[string]database.TripAssistanceTier{
			tTrip1: {TripID: tTrip1, PricingPlanID: tPaidTier, Price: 125},
			tTrip2: {TripID: tTrip2, PricingPlanID: tFreeTier, Price: 0},
		},
		saProducts: map[string]string{tSAProduct: tLounge},
	}
	logger := logrus.New()
	logger.SetOutput(io.Discard)
	svc := &AssistanceDraftService{
		intents: &fakeIntentStore{intent: intent},
		store:   store,
		logger:  logger,
		now:     func() time.Time { return time.Date(2026, 12, 17, 10, 5, 0, 0, time.UTC) },
	}
	return svc, intent, store, userID
}

func strp(s string) *string { return &s }
func intp(i int) *int       { return &i }

func busDraft(traveler, segment, trip, seat string) models.AssistanceDraftInput {
	return models.AssistanceDraftInput{
		TravelerRef: traveler, SegmentKey: segment, ServiceType: "bus",
		AssistanceType: "wheelchair", Consent: true,
		ScheduledTripID: strp(trip), TripSeatID: strp(seat),
	}
}

func loungeDraft(traveler string, pos int) models.AssistanceDraftInput {
	return models.AssistanceDraftInput{
		TravelerRef: traveler, SegmentKey: "lounge_pre_outbound", ServiceType: "lounge",
		AssistanceType: "walking", Consent: true, LoungeGuestPosition: intp(pos),
	}
}

func requireAssistErr(t *testing.T, err error, status int, code string) {
	t.Helper()
	require.Error(t, err)
	var aerr *AssistanceError
	require.True(t, errors.As(err, &aerr), "want *AssistanceError, got %T: %v", err, err)
	assert.Equal(t, status, aerr.Status, aerr.Message)
	assert.Equal(t, code, aerr.Code, aerr.Message)
}

// ----------------------------------------------------------------------------
// Pricing and totals
// ----------------------------------------------------------------------------

func TestSaveDrafts_PaidTierAddsPriceTimesTravelers(t *testing.T) { // T26 paid
	svc, intent, store, userID := newTestAssistanceService(t, 0)

	resp, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{
		busDraft("t1", "bus_outbound", tTrip1, tSeatA),
		busDraft("t2", "bus_outbound", tTrip1, tSeatB),
	})
	require.NoError(t, err)

	assert.Equal(t, 250.0, resp.BusAssistanceFare)
	assert.Equal(t, 2850.0, resp.TotalAmount)
	assert.Equal(t, 2850.0, intent.PricingSnapshot.Total)
	require.Len(t, resp.Drafts, 2)
	for _, d := range store.saved {
		assert.Equal(t, "draft", d.Status)
		assert.Equal(t, 125.0, *d.PricePaid)
		assert.Equal(t, tPaidTier, *d.PricingPlanID)
		assert.Equal(t, intent.ID, *d.BookingIntentID)
		assert.Equal(t, userID, d.UserID)
		assert.Nil(t, d.LoungeID)
	}
}

func TestSaveDrafts_FreeTierAddsNothing(t *testing.T) { // T26 free
	svc, intent, store, userID := newTestAssistanceService(t, 0)

	resp, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{
		busDraft("t1", "bus_outbound", tTrip2, tSeatC),
		busDraft("t2", "bus_outbound", tTrip2, tSeatD),
	})
	require.NoError(t, err)
	assert.Equal(t, 0.0, resp.BusAssistanceFare)
	assert.Equal(t, 2600.0, resp.TotalAmount)
	assert.Equal(t, 0.0, *store.saved[0].PricePaid)
	assert.Equal(t, tFreeTier, *store.saved[0].PricingPlanID)
}

func TestSaveDrafts_TransitTripIsChargedPerBus(t *testing.T) {
	svc, intent, _, userID := newTestAssistanceService(t, 0)

	// The same traveler on both buses of one transit leg: two drafts, two charges.
	resp, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{
		busDraft("t1", "bus_outbound", tTrip1, tSeatA),
		busDraft("t1", "bus_outbound", tTrip2, tSeatC),
	})
	require.NoError(t, err)
	assert.Equal(t, 125.0, resp.BusAssistanceFare)
}

func TestSaveDrafts_SavingTwiceDoesNotDoubleTheTotal(t *testing.T) {
	svc, intent, _, userID := newTestAssistanceService(t, 0)
	drafts := []models.AssistanceDraftInput{busDraft("t1", "bus_outbound", tTrip1, tSeatA)}

	first, err := svc.SaveDrafts(intent.ID, userID, drafts)
	require.NoError(t, err)
	second, err := svc.SaveDrafts(intent.ID, userID, drafts)
	require.NoError(t, err)

	assert.Equal(t, 2725.0, first.TotalAmount)
	assert.Equal(t, first.TotalAmount, second.TotalAmount)
	assert.Equal(t, 125.0, second.BusAssistanceFare)
}

func TestSaveDrafts_EmptyListRemovesDraftsAndFare(t *testing.T) {
	svc, intent, store, userID := newTestAssistanceService(t, 0)

	_, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{busDraft("t1", "bus_outbound", tTrip1, tSeatA)})
	require.NoError(t, err)

	resp, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{})
	require.NoError(t, err)
	assert.Empty(t, resp.Drafts)
	assert.Empty(t, store.saved)
	assert.Equal(t, 0.0, resp.BusAssistanceFare)
	assert.Equal(t, 2600.0, resp.TotalAmount)
}

func TestSaveDrafts_DiscountIsKept(t *testing.T) {
	svc, intent, _, userID := newTestAssistanceService(t, 0)
	intent.PricingSnapshot.DiscountApplied = &models.IntentDiscountInfo{DiscountAmount: 100}
	intent.TotalAmount = 2500

	resp, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{busDraft("t1", "bus_outbound", tTrip1, tSeatA)})
	require.NoError(t, err)
	assert.Equal(t, 2625.0, resp.TotalAmount)
}

func TestSaveDrafts_BusAndLoungeTogether(t *testing.T) { // T02
	svc, intent, store, userID := newTestAssistanceService(t, 2)

	notes := "  Needs a ramp  "
	ld := loungeDraft("t1", 1)
	ld.Notes = &notes
	resp, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{
		busDraft("t1", "bus_outbound", tTrip1, tSeatA),
		ld,
		loungeDraft("t2", 2),
	})
	require.NoError(t, err)
	require.Len(t, resp.Drafts, 3)
	assert.Equal(t, 125.0, resp.BusAssistanceFare)

	lounge := store.saved[1]
	assert.Equal(t, "lounge", lounge.ServiceType)
	assert.Equal(t, tLounge, *lounge.LoungeID)
	assert.Equal(t, 1, *lounge.LoungeGuestPosition)
	assert.Equal(t, "Needs a ramp", *lounge.Notes)
	assert.Nil(t, lounge.PricePaid)
	assert.Nil(t, lounge.ScheduledTripID)
}

func TestSaveDrafts_PaymentPending(t *testing.T) {
	t.Run("change that keeps the amount is allowed", func(t *testing.T) {
		svc, intent, _, userID := newTestAssistanceService(t, 0)
		intent.Status = models.IntentStatusPaymentPending
		_, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{busDraft("t1", "bus_outbound", tTrip2, tSeatC)})
		require.NoError(t, err)
	})
	t.Run("change that alters the amount is refused", func(t *testing.T) {
		svc, intent, store, userID := newTestAssistanceService(t, 0)
		intent.Status = models.IntentStatusPaymentPending
		_, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{busDraft("t1", "bus_outbound", tTrip1, tSeatA)})
		requireAssistErr(t, err, http.StatusConflict, AssistErrPaymentInProgress)
		assert.Equal(t, 0, store.calls)
	})
}

// ----------------------------------------------------------------------------
// Rejections
// ----------------------------------------------------------------------------

func TestSaveDrafts_IntentChecks(t *testing.T) {
	t.Run("not found", func(t *testing.T) {
		svc, _, _, userID := newTestAssistanceService(t, 0)
		_, err := svc.SaveDrafts(uuid.New(), userID, nil)
		requireAssistErr(t, err, http.StatusNotFound, AssistErrIntentNotFound)
	})
	t.Run("another user's intent", func(t *testing.T) {
		svc, intent, _, _ := newTestAssistanceService(t, 0)
		_, err := svc.SaveDrafts(intent.ID, uuid.New(), nil)
		requireAssistErr(t, err, http.StatusForbidden, AssistErrForbidden)
	})
	for _, st := range []models.BookingIntentStatus{
		models.IntentStatusConfirmed, models.IntentStatusExpired, models.IntentStatusCancelled, models.IntentStatusConfirming,
	} {
		t.Run("status "+string(st), func(t *testing.T) {
			svc, intent, _, userID := newTestAssistanceService(t, 0)
			intent.Status = st
			_, err := svc.SaveDrafts(intent.ID, userID, nil)
			requireAssistErr(t, err, http.StatusConflict, AssistErrIntentStatus)
		})
	}
	t.Run("past its expiry time", func(t *testing.T) {
		svc, intent, _, userID := newTestAssistanceService(t, 0)
		intent.ExpiresAt = time.Now().Add(-time.Minute)
		_, err := svc.SaveDrafts(intent.ID, userID, nil)
		requireAssistErr(t, err, http.StatusConflict, AssistErrIntentStatus)
		assert.True(t, svc.intents.(*fakeIntentStore).expiredCalled)
	})
	t.Run("intent changed during save", func(t *testing.T) {
		svc, intent, store, userID := newTestAssistanceService(t, 0)
		store.replaceErr = database.ErrIntentChanged
		_, err := svc.SaveDrafts(intent.ID, userID, nil)
		requireAssistErr(t, err, http.StatusConflict, AssistErrIntentChanged)
	})
	t.Run("database rejects a duplicate", func(t *testing.T) {
		svc, intent, store, userID := newTestAssistanceService(t, 0)
		store.replaceErr = database.ErrDuplicateAssistanceDraft
		_, err := svc.SaveDrafts(intent.ID, userID, nil)
		requireAssistErr(t, err, http.StatusUnprocessableEntity, AssistErrDuplicateTraveler)
	})
}

func TestSaveDrafts_DraftValidation(t *testing.T) {
	tooLong := strings.Repeat("a", 301)
	exactly300Multibyte := strings.Repeat("é", 300)

	tests := []struct {
		name   string
		saQty  int
		drafts func() []models.AssistanceDraftInput
		code   string // empty = accepted
	}{
		{"no consent (T07)", 0, func() []models.AssistanceDraftInput {
			d := busDraft("t1", "bus_outbound", tTrip1, tSeatA)
			d.Consent = false
			return []models.AssistanceDraftInput{d}
		}, AssistErrConsentRequired},
		{"notes over 300 characters", 0, func() []models.AssistanceDraftInput {
			d := busDraft("t1", "bus_outbound", tTrip1, tSeatA)
			d.Notes = &tooLong
			return []models.AssistanceDraftInput{d}
		}, AssistErrNotesTooLong},
		{"notes of 300 multibyte characters are allowed", 0, func() []models.AssistanceDraftInput {
			d := busDraft("t1", "bus_outbound", tTrip1, tSeatA)
			d.Notes = &exactly300Multibyte
			return []models.AssistanceDraftInput{d}
		}, ""},
		{"unknown assistance type", 0, func() []models.AssistanceDraftInput {
			d := busDraft("t1", "bus_outbound", tTrip1, tSeatA)
			d.AssistanceType = "jetpack"
			return []models.AssistanceDraftInput{d}
		}, AssistErrInvalidAssistanceType},
		{"missing traveler_ref", 0, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{busDraft("  ", "bus_outbound", tTrip1, tSeatA)}
		}, AssistErrTravelerRefRequired},
		{"unknown service type", 0, func() []models.AssistanceDraftInput {
			d := busDraft("t1", "bus_outbound", tTrip1, tSeatA)
			d.ServiceType = "train"
			return []models.AssistanceDraftInput{d}
		}, AssistErrInvalidServiceType},
		{"bus draft without seat", 0, func() []models.AssistanceDraftInput {
			d := busDraft("t1", "bus_outbound", tTrip1, tSeatA)
			d.TripSeatID = nil
			return []models.AssistanceDraftInput{d}
		}, AssistErrInvalidFields},
		{"bus draft with a lounge field", 0, func() []models.AssistanceDraftInput {
			d := busDraft("t1", "bus_outbound", tTrip1, tSeatA)
			d.LoungeGuestPosition = intp(1)
			return []models.AssistanceDraftInput{d}
		}, AssistErrInvalidFields},
		{"trip not on the intent", 0, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{busDraft("t1", "bus_outbound", uuid.NewString(), tSeatA)}
		}, AssistErrTripNotOnIntent},
		{"seat not on that trip", 0, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{busDraft("t1", "bus_outbound", tTrip1, tSeatC)}
		}, AssistErrTripNotOnIntent},
		{"trip under the wrong segment", 0, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{busDraft("t1", "bus_return", tTrip1, tSeatA)}
		}, AssistErrTripNotOnIntent},
		{"owner has no active tier (T04)", 0, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{busDraft("t1", "bus_return", tTripRet, tSeatR)}
		}, AssistErrNoActiveTier},
		{"same traveler twice on a trip (C2)", 0, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{
				busDraft("t1", "bus_outbound", tTrip1, tSeatA),
				busDraft("t1", "bus_outbound", tTrip1, tSeatB),
			}
		}, AssistErrDuplicateTraveler},
		{"same seat twice", 0, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{
				busDraft("t1", "bus_outbound", tTrip1, tSeatA),
				busDraft("t2", "bus_outbound", tTrip1, tSeatA),
			}
		}, AssistErrDuplicateSeat},
		{"lounge visit not on the intent", 1, func() []models.AssistanceDraftInput {
			d := loungeDraft("t1", 1)
			d.SegmentKey = "lounge_post_outbound"
			return []models.AssistanceDraftInput{d}
		}, AssistErrLoungeNotOnIntent},
		{"lounge draft without guest position", 1, func() []models.AssistanceDraftInput {
			d := loungeDraft("t1", 1)
			d.LoungeGuestPosition = nil
			return []models.AssistanceDraftInput{d}
		}, AssistErrInvalidFields},
		{"guest position past the guest count", 1, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{loungeDraft("t1", 3)}
		}, AssistErrInvalidGuestPosition},
		{"same traveler twice in a lounge visit (C2)", 2, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{loungeDraft("t1", 1), loungeDraft("t1", 2)}
		}, AssistErrDuplicateTraveler},
		{"same guest twice", 2, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{loungeDraft("t1", 1), loungeDraft("t2", 1)}
		}, AssistErrDuplicateGuest},
		{"fewer drafts than assistance pre-orders (T06)", 2, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{loungeDraft("t1", 1)}
		}, AssistErrQuantityMismatch},
		{"lounge draft with no assistance pre-order (T06)", 0, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{loungeDraft("t1", 1)}
		}, AssistErrQuantityMismatch},
		{"empty list while assistance is pre-ordered (T06)", 1, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{}
		}, AssistErrQuantityMismatch},
		{"drafts match the pre-order quantity (T06)", 1, func() []models.AssistanceDraftInput {
			return []models.AssistanceDraftInput{loungeDraft("t1", 2)}
		}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, intent, store, userID := newTestAssistanceService(t, tt.saQty)
			_, err := svc.SaveDrafts(intent.ID, userID, tt.drafts())
			if tt.code == "" {
				require.NoError(t, err)
				return
			}
			requireAssistErr(t, err, http.StatusUnprocessableEntity, tt.code)
			assert.Equal(t, 0, store.calls, "nothing may be saved when a draft is rejected")
		})
	}
}

func TestSaveDrafts_AssistanceProductOfAnotherLoungeDoesNotCount(t *testing.T) {
	svc, intent, store, userID := newTestAssistanceService(t, 1)
	store.saProducts = map[string]string{tSAProduct: uuid.NewString()}

	_, err := svc.SaveDrafts(intent.ID, userID, []models.AssistanceDraftInput{loungeDraft("t1", 1)})
	requireAssistErr(t, err, http.StatusUnprocessableEntity, AssistErrQuantityMismatch)
}

// ----------------------------------------------------------------------------
// Totals shared with add-lounge
// ----------------------------------------------------------------------------

func TestPricingSnapshotRecalculateTotal(t *testing.T) {
	p := models.PricingSnapshot{
		BusFare: 2000, PreLoungeFare: 600, TransitLoungeFare: 50, PostLoungeFare: 400,
		ReturnPreLoungeFare: 10, ReturnPostLoungeFare: 20, BusAssistanceFare: 250,
		DiscountApplied: &models.IntentDiscountInfo{DiscountAmount: 100},
	}
	assert.Equal(t, 3230.0, p.RecalculateTotal())

	// A lounge change keeps the bus assistance line.
	p.PreLoungeFare = 0
	assert.Equal(t, 2630.0, p.RecalculateTotal())

	assert.Equal(t, 0.0, models.PricingSnapshot{BusFare: 50, DiscountApplied: &models.IntentDiscountInfo{DiscountAmount: 80}}.RecalculateTotal())
	assert.Equal(t, 0.3, models.PricingSnapshot{BusFare: 0.1, PreLoungeFare: 0.2}.RecalculateTotal())
}
