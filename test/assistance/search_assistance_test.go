package assistance_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTierStore is an in-memory tripAssistanceTierStore.
type fakeTierStore struct {
	tiers map[string]database.TripAssistanceTier
	err   error
	calls [][]string
}

func (f *fakeTierStore) GetActiveTiersForTrips(tripIDs []string) (map[string]database.TripAssistanceTier, error) {
	f.calls = append(f.calls, tripIDs)
	if f.err != nil {
		return nil, f.err
	}
	out := make(map[string]database.TripAssistanceTier)
	for _, id := range tripIDs {
		if t, ok := f.tiers[id]; ok {
			out[id] = t
		}
	}
	return out, nil
}

// searchTiers: trip "assist1" is on ASSIST-1 (125), "plus" on ASSIST-PLUS (175),
// "free" on the Free tier (0); "none" has no agreement.
type searchTiers struct {
	assist1, plus, free, none uuid.UUID
	store                     *fakeTierStore
	svc                       *services.SearchService
}

func newSearchTiers() *searchTiers {
	f := &searchTiers{assist1: uuid.New(), plus: uuid.New(), free: uuid.New(), none: uuid.New()}
	f.store = &fakeTierStore{tiers: map[string]database.TripAssistanceTier{
		f.assist1.String(): {TripID: f.assist1.String(), PricingPlanID: "assist-1", Price: 125},
		f.plus.String():    {TripID: f.plus.String(), PricingPlanID: "assist-plus", Price: 175},
		f.free.String():    {TripID: f.free.String(), PricingPlanID: "free", Price: 0},
	}}
	f.svc = services.NewSearchServiceForTest(f.store)
	return f
}

func transit(leg1, leg2 uuid.UUID) models.TripResult {
	return models.TripResult{
		TripID:    uuid.New(), // some search paths give the journey a random ID
		IsTransit: true,
		Leg1:      &models.TripResult{TripID: leg1},
		Leg2:      &models.TripResult{TripID: leg2},
	}
}

func requirePrice(t *testing.T, want float64, got *float64) {
	t.Helper()
	require.NotNil(t, got, "assistance_price should be set")
	assert.Equal(t, want, *got)
}

func TestAddAssistanceAvailabilityDirectTrips(t *testing.T) {
	f := newSearchTiers()
	results := []models.TripResult{{TripID: f.assist1}, {TripID: f.plus}, {TripID: f.free}, {TripID: f.none}}

	f.svc.AddAssistanceAvailabilityForTest(results)

	assert.True(t, results[0].AssistanceAvailable)
	requirePrice(t, 125, results[0].AssistancePrice)
	assert.True(t, results[1].AssistanceAvailable)
	requirePrice(t, 175, results[1].AssistancePrice)

	assert.True(t, results[2].AssistanceAvailable, "the Free tier is available")
	requirePrice(t, 0, results[2].AssistancePrice)

	assert.False(t, results[3].AssistanceAvailable, "no agreement, no assistance")
	assert.Nil(t, results[3].AssistancePrice)

	require.Len(t, f.store.calls, 1, "one lookup for the whole page")
}

func TestAddAssistanceAvailabilityTransitJourneys(t *testing.T) {
	t.Run("both buses offer it: available, priced as both buses together", func(t *testing.T) {
		f := newSearchTiers()
		results := []models.TripResult{transit(f.assist1, f.plus)}

		f.svc.AddAssistanceAvailabilityForTest(results)

		assert.True(t, results[0].AssistanceAvailable)
		requirePrice(t, 300, results[0].AssistancePrice)
		assert.True(t, results[0].Leg1.AssistanceAvailable)
		requirePrice(t, 125, results[0].Leg1.AssistancePrice)
		assert.True(t, results[0].Leg2.AssistanceAvailable)
		requirePrice(t, 175, results[0].Leg2.AssistancePrice)
	})

	t.Run("one bus doesn't: the journey isn't, each leg says which", func(t *testing.T) {
		f := newSearchTiers()
		results := []models.TripResult{transit(f.assist1, f.none)}

		f.svc.AddAssistanceAvailabilityForTest(results)

		assert.False(t, results[0].AssistanceAvailable)
		assert.Nil(t, results[0].AssistancePrice)
		assert.True(t, results[0].Leg1.AssistanceAvailable)
		requirePrice(t, 125, results[0].Leg1.AssistancePrice)
		assert.False(t, results[0].Leg2.AssistanceAvailable)
		assert.Nil(t, results[0].Leg2.AssistancePrice)
	})

	t.Run("free on one bus, paid on the other", func(t *testing.T) {
		f := newSearchTiers()
		results := []models.TripResult{transit(f.free, f.assist1)}

		f.svc.AddAssistanceAvailabilityForTest(results)

		assert.True(t, results[0].AssistanceAvailable)
		requirePrice(t, 125, results[0].AssistancePrice)
	})

	t.Run("only the legs are looked up, not the journey's own id", func(t *testing.T) {
		f := newSearchTiers()
		results := []models.TripResult{transit(f.assist1, f.plus)}

		f.svc.AddAssistanceAvailabilityForTest(results)

		require.Len(t, f.store.calls, 1)
		assert.ElementsMatch(t, []string{f.assist1.String(), f.plus.String()}, f.store.calls[0])
	})
}

func TestAddAssistanceAvailabilityLooksUpEachTripOnce(t *testing.T) {
	f := newSearchTiers()
	shared := &models.TripResult{TripID: f.assist1} // the hub search reuses a leg in several journeys
	results := []models.TripResult{
		{TripID: f.assist1},
		{TripID: uuid.New(), IsTransit: true, Leg1: shared, Leg2: &models.TripResult{TripID: f.plus}},
		{TripID: uuid.New(), IsTransit: true, Leg1: shared, Leg2: &models.TripResult{TripID: f.free}},
	}

	f.svc.AddAssistanceAvailabilityForTest(results)

	require.Len(t, f.store.calls, 1)
	assert.ElementsMatch(t, []string{f.assist1.String(), f.plus.String(), f.free.String()}, f.store.calls[0])
	requirePrice(t, 300, results[1].AssistancePrice)
	requirePrice(t, 125, results[2].AssistancePrice)
}

func TestAddAssistanceAvailabilityWhenTheLookupFails(t *testing.T) {
	f := newSearchTiers()
	f.store.err = errors.New("db down")
	results := []models.TripResult{{TripID: f.assist1}, transit(f.assist1, f.plus)}

	assert.NotPanics(t, func() { f.svc.AddAssistanceAvailabilityForTest(results) })

	for _, r := range []models.TripResult{results[0], results[1], *results[1].Leg1, *results[1].Leg2} {
		assert.False(t, r.AssistanceAvailable)
		assert.Nil(t, r.AssistancePrice)
	}
}

func TestAddAssistanceAvailabilityNothingToDo(t *testing.T) {
	t.Run("no results: no lookup", func(t *testing.T) {
		f := newSearchTiers()
		f.svc.AddAssistanceAvailabilityForTest(nil)
		assert.Empty(t, f.store.calls)
	})

	t.Run("no tier store: results untouched", func(t *testing.T) {
		results := []models.TripResult{{TripID: uuid.New()}}
		assert.NotPanics(t, func() { (&services.SearchService{}).AddAssistanceAvailabilityForTest(results) })
		assert.False(t, results[0].AssistanceAvailable)
	})

	t.Run("a nil repository is not used", func(t *testing.T) {
		s := services.NewSearchService(nil, nil, nil)
		assert.Nil(t, s.AssistanceTiersForTest())
	})
}

func TestTripResultAssistanceJSON(t *testing.T) {
	f := newSearchTiers()
	results := []models.TripResult{{TripID: f.free}, {TripID: f.none}}
	f.svc.AddAssistanceAvailabilityForTest(results)

	decode := func(r models.TripResult) map[string]any {
		b, err := json.Marshal(r)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(b, &m))
		return m
	}

	free := decode(results[0])
	assert.Equal(t, true, free["assistance_available"])
	assert.Equal(t, 0.0, free["assistance_price"], "free shows as 0, not missing")

	none := decode(results[1])
	assert.Equal(t, false, none["assistance_available"])
	price, present := none["assistance_price"]
	assert.True(t, present, "assistance_price is always sent")
	assert.Nil(t, price, "and is null when assistance isn't offered")
}
