package handlers

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeLoungeAssistance is an in-memory loungeAssistanceStore.
type fakeLoungeAssistance struct {
	services map[uuid.UUID]database.LoungeAssistanceService
	err      error
	calls    [][]uuid.UUID
}

func (f *fakeLoungeAssistance) GetLoungeAssistanceServices(ids []uuid.UUID) (map[uuid.UUID]database.LoungeAssistanceService, error) {
	f.calls = append(f.calls, ids)
	if f.err != nil {
		return nil, f.err
	}
	out := make(map[uuid.UUID]database.LoungeAssistanceService)
	for _, id := range ids {
		if s, ok := f.services[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}

// Lounge A sells assistance at 1500, lounge F sells it for free, lounge B doesn't sell it.
func newLoungeAssistanceFixture() (h *LoungeHandler, store *fakeLoungeAssistance, a, f, b uuid.UUID, productA uuid.UUID) {
	a, f, b, productA = uuid.New(), uuid.New(), uuid.New(), uuid.New()
	store = &fakeLoungeAssistance{services: map[uuid.UUID]database.LoungeAssistanceService{
		a: {LoungeID: a, ProductID: productA, Price: 1500},
		f: {LoungeID: f, ProductID: uuid.New(), Price: 0},
	}}
	return &LoungeHandler{assistance: store}, store, a, f, b, productA
}

func loungesWithIDs(ids ...uuid.UUID) []models.Lounge {
	out := make([]models.Lounge, len(ids))
	for i, id := range ids {
		out[i] = models.Lounge{ID: id}
	}
	return out
}

func TestLoungeSpecialAssistance(t *testing.T) {
	t.Run("a lounge that sells it shows the product and its price", func(t *testing.T) {
		h, _, a, _, _, productA := newLoungeAssistanceFixture()
		got := h.lookUpLoungeAssistance(loungesWithIDs(a)).of(a)
		assert.True(t, got.Available)
		require.NotNil(t, got.ProductID)
		assert.Equal(t, productA.String(), *got.ProductID)
		require.NotNil(t, got.Price)
		assert.Equal(t, 1500.0, *got.Price)
	})

	t.Run("a free service is available at 0", func(t *testing.T) {
		h, _, _, f, _, _ := newLoungeAssistanceFixture()
		got := h.lookUpLoungeAssistance(loungesWithIDs(f)).of(f)
		assert.True(t, got.Available)
		require.NotNil(t, got.Price)
		assert.Equal(t, 0.0, *got.Price)
	})

	t.Run("a lounge that doesn't sell it is not available, with no product or price", func(t *testing.T) {
		h, _, _, _, b, _ := newLoungeAssistanceFixture()
		got := h.lookUpLoungeAssistance(loungesWithIDs(b)).of(b)
		assert.Equal(t, models.LoungeSpecialAssistance{}, got)
	})

	t.Run("one lookup for a whole list", func(t *testing.T) {
		h, store, a, f, b, _ := newLoungeAssistanceFixture()
		idx := h.lookUpLoungeAssistance(loungesWithIDs(a, f, b))
		require.Len(t, store.calls, 1)
		assert.ElementsMatch(t, []uuid.UUID{a, f, b}, store.calls[0])
		assert.True(t, idx.of(a).Available)
		assert.True(t, idx.of(f).Available)
		assert.False(t, idx.of(b).Available)
	})

	t.Run("an empty list makes no lookup", func(t *testing.T) {
		h, store, _, _, _, _ := newLoungeAssistanceFixture()
		assert.Nil(t, h.lookUpLoungeAssistance(nil))
		assert.Empty(t, store.calls)
	})

	t.Run("if the lookup fails every lounge shows not available", func(t *testing.T) {
		h, store, a, _, _, _ := newLoungeAssistanceFixture()
		store.err = errors.New("db down")
		var got models.LoungeSpecialAssistance
		assert.NotPanics(t, func() { got = h.lookUpLoungeAssistance(loungesWithIDs(a)).of(a) })
		assert.False(t, got.Available)
	})

	t.Run("no store configured: not available, no panic", func(t *testing.T) {
		a := uuid.New()
		got := (&LoungeHandler{}).lookUpLoungeAssistance(loungesWithIDs(a)).of(a)
		assert.False(t, got.Available)
	})

	t.Run("a nil repository is not used", func(t *testing.T) {
		assert.Nil(t, NewLoungeHandler(nil, nil, nil, nil).assistance)
	})
}

func TestLoungeSpecialAssistanceJSON(t *testing.T) {
	h, _, a, _, b, productA := newLoungeAssistanceFixture()
	idx := h.lookUpLoungeAssistance(loungesWithIDs(a, b))

	decode := func(id uuid.UUID) map[string]any {
		raw, err := json.Marshal(gin.H{"special_assistance": idx.of(id)})
		require.NoError(t, err)
		var m map[string]map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		return m["special_assistance"]
	}

	assert.Equal(t, map[string]any{"available": true, "product_id": productA.String(), "price": 1500.0}, decode(a))
	assert.Equal(t, map[string]any{"available": false, "product_id": nil, "price": nil}, decode(b),
		"product_id and price are always sent, null when not available")
}
