package lounge_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeLoungePricing is an in-memory loungePricingStore.
type fakeLoungePricing struct {
	lounges  map[uuid.UUID]*models.Lounge
	prices   map[string]string // "<lounge id>|<pricing type>" -> price per guest
	products map[uuid.UUID]*models.LoungeProduct

	loungeErr, priceErr, productErr error
	productLookups                  int
}

func (f *fakeLoungePricing) GetLoungeByID(id uuid.UUID) (*models.Lounge, error) {
	if f.loungeErr != nil {
		return nil, f.loungeErr
	}
	return f.lounges[id], nil
}

func (f *fakeLoungePricing) GetLoungePrice(loungeID uuid.UUID, pricingType string) (string, error) {
	if f.priceErr != nil {
		return "0.00", f.priceErr
	}
	switch pricingType {
	case "1_hour", "2_hours", "3_hours", "until_bus":
	default:
		// Same as the repository.
		return "0.00", fmt.Errorf("invalid pricing type: %s", pricingType)
	}
	if p, ok := f.prices[loungeID.String()+"|"+pricingType]; ok {
		return p, nil
	}
	return "0.00", nil // the lounge has no price for this pricing type (NULL)
}

func (f *fakeLoungePricing) GetProductByID(productID uuid.UUID) (*models.LoungeProduct, error) {
	f.productLookups++
	if f.productErr != nil {
		return nil, f.productErr
	}
	return f.products[productID], nil
}

// pricingFixture: lounge A charges 1000 a guest for 1 hour and sells Special
// Assistance at 1500, a drink at 200 and a free service at 0. Lounge B sells
// its own assistance.
type pricingFixture struct {
	store                           *fakeLoungePricing
	svc                             *services.BookingOrchestratorService
	loungeA, loungeB                uuid.UUID
	assistA, drinkA, freeA, assistB uuid.UUID
}

func newPricingFixture() *pricingFixture {
	f := &pricingFixture{
		loungeA: uuid.New(), loungeB: uuid.New(),
		assistA: uuid.New(), drinkA: uuid.New(), freeA: uuid.New(), assistB: uuid.New(),
	}
	product := func(id, lounge uuid.UUID, name, price string, typ models.LoungeProductType) *models.LoungeProduct {
		return &models.LoungeProduct{ID: id, LoungeID: lounge, Name: name, Price: price, ProductType: typ,
			IsActive: true, IsAvailable: true, IsPreOrderable: true}
	}
	f.store = &fakeLoungePricing{
		lounges: map[uuid.UUID]*models.Lounge{
			f.loungeA: {ID: f.loungeA, LoungeName: "Lounge A", Status: models.LoungeStatusApproved, IsOperational: true},
			f.loungeB: {ID: f.loungeB, LoungeName: "Lounge B", Status: models.LoungeStatusApproved, IsOperational: true},
		},
		prices: map[string]string{
			f.loungeA.String() + "|1_hour":  "1000.00",
			f.loungeA.String() + "|2_hours": "1800.00",
			f.loungeB.String() + "|1_hour":  "700.00",
		},
		products: map[uuid.UUID]*models.LoungeProduct{
			f.assistA: product(f.assistA, f.loungeA, "Special Assistance", "1500.00", models.LoungeProductTypeService),
			f.drinkA:  product(f.drinkA, f.loungeA, "Tea", "200.00", models.LoungeProductTypeProduct),
			f.freeA:   product(f.freeA, f.loungeA, "Wheelchair at the door", "0.00", models.LoungeProductTypeService),
			f.assistB: product(f.assistB, f.loungeB, "Special Assistance", "1500.00", models.LoungeProductTypeService),
		},
	}
	f.svc = services.NewBookingOrchestratorForTest(nil, f.store)
	return f
}

func guestsNamed(names ...string) []models.LoungeIntentGuestRequest {
	out := make([]models.LoungeIntentGuestRequest, len(names))
	for i, n := range names {
		out[i] = models.LoungeIntentGuestRequest{GuestName: n}
	}
	return out
}

func (f *pricingFixture) price(t *testing.T, req *models.LoungeIntentRequest) (*models.LoungeIntentPayload, float64, error) {
	t.Helper()
	return f.svc.ProcessLoungeIntentForTest(req, uuid.New(), time.Now().Add(time.Hour), "pre_trip")
}

func requireInvalidPreOrder(t *testing.T, err error, reason, productID string) {
	t.Helper()
	var invalid *models.InvalidPreOrderError
	require.True(t, errors.As(err, &invalid), "want an InvalidPreOrderError, got %v", err)
	assert.Equal(t, reason, invalid.Reason)
	assert.Equal(t, productID, invalid.ProductID)
}

func TestProcessLoungeIntentPricesFromTheDatabase(t *testing.T) {
	t.Run("lounge price times the guests, plus each pre-order at the product's price", func(t *testing.T) {
		f := newPricingFixture()
		got, total, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "1_hour", Date: "2026-12-18", CheckInTime: "08:00",
			Guests: guestsNamed("Ann", "Ben"),
			PreOrders: []models.LoungeIntentPreOrderRequest{
				{ProductID: f.assistA.String(), Quantity: 2},
				{ProductID: f.drinkA.String(), Quantity: 1},
			},
		})
		require.NoError(t, err)

		assert.Equal(t, 1000.0, got.PricePerGuest)
		assert.Equal(t, 2, got.GuestCount)
		assert.Equal(t, 2000.0, got.BasePrice)
		assert.Equal(t, 3200.0, got.PreOrderTotal)
		assert.Equal(t, 5200.0, got.TotalPrice)
		assert.Equal(t, 5200.0, total, "the returned fare is the payload's total")

		require.Len(t, got.PreOrders, 2)
		assert.Equal(t, models.LoungeIntentPreOrder{
			ProductID: f.assistA.String(), ProductName: "Special Assistance", ProductType: "service",
			Quantity: 2, UnitPrice: 1500, TotalPrice: 3000,
		}, got.PreOrders[0])
		assert.Equal(t, 200.0, got.PreOrders[1].UnitPrice)
		assert.Equal(t, "Lounge A", got.LoungeName)
		assert.Equal(t, "2026-12-18", got.Date)
		assert.Equal(t, "08:00", got.CheckInTime)
	})

	t.Run("the pricing type picks the lounge's price", func(t *testing.T) {
		f := newPricingFixture()
		got, _, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "2_hours", Guests: guestsNamed("Ann")})
		require.NoError(t, err)
		assert.Equal(t, 1800.0, got.PricePerGuest)
		assert.Equal(t, 1800.0, got.TotalPrice)
	})

	t.Run("a service the lounge prices at 0 is free", func(t *testing.T) {
		f := newPricingFixture()
		got, total, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "1_hour", Guests: guestsNamed("Ann"),
			PreOrders: []models.LoungeIntentPreOrderRequest{{ProductID: f.freeA.String(), Quantity: 1}},
		})
		require.NoError(t, err)
		require.Len(t, got.PreOrders, 1)
		assert.Equal(t, 0.0, got.PreOrders[0].UnitPrice)
		assert.Equal(t, 0.0, got.PreOrderTotal)
		assert.Equal(t, 1000.0, total)
	})

	t.Run("a lounge with no price for the pricing type is priced at 0", func(t *testing.T) {
		f := newPricingFixture()
		got, _, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "until_bus", Guests: guestsNamed("Ann")})
		require.NoError(t, err)
		assert.Equal(t, 0.0, got.TotalPrice)
	})

	t.Run("the guest count is the guests listed and the first is primary", func(t *testing.T) {
		f := newPricingFixture()
		got, _, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "1_hour", Guests: guestsNamed("Ann", "Ben", "Cal")})
		require.NoError(t, err)
		assert.Equal(t, 3, got.GuestCount)
		assert.Equal(t, 3000.0, got.BasePrice)
		require.Len(t, got.Guests, 3)
		assert.True(t, got.Guests[0].IsPrimary)
		assert.False(t, got.Guests[1].IsPrimary)
		assert.False(t, got.Guests[2].IsPrimary)
	})
}

func TestProcessLoungeIntentRefusesBadPreOrders(t *testing.T) {
	for _, qty := range []int{0, -2} {
		t.Run(fmt.Sprintf("quantity %d is refused before the product is looked up", qty), func(t *testing.T) {
			f := newPricingFixture()
			_, _, err := f.price(t, &models.LoungeIntentRequest{
				LoungeID: f.loungeA.String(), PricingType: "1_hour", Guests: guestsNamed("Ann"),
				PreOrders: []models.LoungeIntentPreOrderRequest{{ProductID: f.assistA.String(), Quantity: qty}},
			})
			requireInvalidPreOrder(t, err, models.PreOrderInvalidQuantity, f.assistA.String())
			assert.Equal(t, 0, f.store.productLookups)
		})
	}

	t.Run("another lounge's product", func(t *testing.T) {
		f := newPricingFixture()
		_, _, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "1_hour", Guests: guestsNamed("Ann"),
			PreOrders: []models.LoungeIntentPreOrderRequest{{ProductID: f.assistB.String(), Quantity: 1}},
		})
		requireInvalidPreOrder(t, err, models.PreOrderOtherLounge, f.assistB.String())
	})

	t.Run("one bad pre-order refuses the lounge even after a good one", func(t *testing.T) {
		f := newPricingFixture()
		unknown := uuid.NewString()
		got, _, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "1_hour", Guests: guestsNamed("Ann"),
			PreOrders: []models.LoungeIntentPreOrderRequest{
				{ProductID: f.drinkA.String(), Quantity: 1},
				{ProductID: unknown, Quantity: 1},
			},
		})
		requireInvalidPreOrder(t, err, models.PreOrderProductNotFound, unknown)
		assert.Nil(t, got)
	})

	t.Run("malformed product id", func(t *testing.T) {
		f := newPricingFixture()
		_, _, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "1_hour", Guests: guestsNamed("Ann"),
			PreOrders: []models.LoungeIntentPreOrderRequest{{ProductID: "not-a-uuid", Quantity: 1}},
		})
		requireInvalidPreOrder(t, err, models.PreOrderInvalidProductID, "not-a-uuid")
	})

	t.Run("a database error is not reported as a bad pre-order", func(t *testing.T) {
		f := newPricingFixture()
		f.store.productErr = errors.New("connection reset")
		_, _, err := f.price(t, &models.LoungeIntentRequest{
			LoungeID: f.loungeA.String(), PricingType: "1_hour", Guests: guestsNamed("Ann"),
			PreOrders: []models.LoungeIntentPreOrderRequest{{ProductID: f.drinkA.String(), Quantity: 1}},
		})
		require.Error(t, err)
		var invalid *models.InvalidPreOrderError
		assert.False(t, errors.As(err, &invalid))
		assert.Contains(t, err.Error(), "connection reset")
	})
}

func TestProcessLoungeIntentRefusesBadLounges(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(f *pricingFixture, req *models.LoungeIntentRequest)
		wantErr string
	}{
		{"malformed lounge id", func(f *pricingFixture, req *models.LoungeIntentRequest) { req.LoungeID = "nope" },
			"invalid lounge_id for pre_trip lounge"},
		{"unknown lounge", func(f *pricingFixture, req *models.LoungeIntentRequest) { req.LoungeID = uuid.NewString() },
			"lounge not found"},
		{"lounge not approved", func(f *pricingFixture, req *models.LoungeIntentRequest) {
			f.store.lounges[f.loungeA].Status = models.LoungeStatusSuspended
		}, "lounge is not available for booking (status: suspended)"},
		{"lounge temporarily closed", func(f *pricingFixture, req *models.LoungeIntentRequest) {
			f.store.lounges[f.loungeA].IsOperational = false
		}, "lounge is temporarily closed"},
		{"unknown pricing type", func(f *pricingFixture, req *models.LoungeIntentRequest) { req.PricingType = "1_day" },
			"invalid pricing type: 1_day"},
		{"lounge lookup fails", func(f *pricingFixture, req *models.LoungeIntentRequest) {
			f.store.loungeErr = errors.New("db down")
		}, "failed to get lounge: db down"},
		{"price lookup fails", func(f *pricingFixture, req *models.LoungeIntentRequest) {
			f.store.priceErr = errors.New("db down")
		}, "failed to get lounge price: db down"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPricingFixture()
			req := &models.LoungeIntentRequest{LoungeID: f.loungeA.String(), PricingType: "1_hour", Guests: guestsNamed("Ann")}
			tt.mutate(f, req)
			got, total, err := f.price(t, req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Nil(t, got)
			assert.Equal(t, 0.0, total)
		})
	}
}

func TestPriceAddedLounge(t *testing.T) {
	t.Run("no lounge sent", func(t *testing.T) {
		f := newPricingFixture()
		got, err := f.svc.PriceAddedLoungeForTest(nil, uuid.New(), "transit")
		assert.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("a lounge without guests is refused", func(t *testing.T) {
		f := newPricingFixture()
		_, err := f.svc.PriceAddedLoungeForTest(&models.LoungeIntentPayload{
			LoungeID: f.loungeA.String(), PricingType: "1_hour"}, uuid.New(), "post_trip")
		require.Error(t, err)
		assert.Equal(t, "post_trip lounge: at least one guest is required", err.Error())
	})

	t.Run("the app's prices and guest count are ignored", func(t *testing.T) {
		f := newPricingFixture()
		address := "Main St"
		checkOut := "10:00"
		sent := &models.LoungeIntentPayload{
			LoungeID: f.loungeA.String(), LoungeName: "Cheap Lounge", LoungeAddress: &address,
			PricingType: "1_hour", Date: "2026-12-18", CheckInTime: "08:00", CheckOutTime: &checkOut,
			GuestCount: 1,
			Guests:     []models.LoungeIntentGuest{{GuestName: "Ann"}, {GuestName: "Ben"}, {GuestName: "Cal"}},
			PreOrders: []models.LoungeIntentPreOrder{
				{ProductID: f.assistA.String(), ProductName: "x", Quantity: 1, UnitPrice: 0, TotalPrice: 0},
			},
			PricePerGuest: 0, BasePrice: 0, PreOrderTotal: 0, TotalPrice: 0,
		}

		got, err := f.svc.PriceAddedLoungeForTest(sent, uuid.New(), "pre_trip")
		require.NoError(t, err)

		assert.Equal(t, 1000.0, got.PricePerGuest)
		assert.Equal(t, 3, got.GuestCount)
		assert.Equal(t, 3000.0, got.BasePrice)
		assert.Equal(t, 1500.0, got.PreOrderTotal)
		assert.Equal(t, 4500.0, got.TotalPrice)
		require.Len(t, got.PreOrders, 1)
		assert.Equal(t, 1500.0, got.PreOrders[0].UnitPrice)
		assert.Equal(t, "Special Assistance", got.PreOrders[0].ProductName)
		assert.Equal(t, "Lounge A", got.LoungeName, "the name comes from the lounge, not the app")

		assert.Equal(t, &address, got.LoungeAddress)
		assert.Equal(t, "2026-12-18", got.Date)
		assert.Equal(t, "08:00", got.CheckInTime)
		assert.Equal(t, &checkOut, got.CheckOutTime)
	})

	t.Run("a refused pre-order comes back as a bad pre-order", func(t *testing.T) {
		f := newPricingFixture()
		_, err := f.svc.PriceAddedLoungeForTest(&models.LoungeIntentPayload{
			LoungeID: f.loungeA.String(), PricingType: "1_hour",
			Guests:    []models.LoungeIntentGuest{{GuestName: "Ann"}},
			PreOrders: []models.LoungeIntentPreOrder{{ProductID: f.assistA.String(), Quantity: -2, UnitPrice: 1500}},
		}, uuid.New(), "pre_trip")
		requireInvalidPreOrder(t, err, models.PreOrderInvalidQuantity, f.assistA.String())
	})
}
