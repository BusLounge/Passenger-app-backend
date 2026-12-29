package lounge_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckPreOrderProduct(t *testing.T) {
	lounge := uuid.New()
	otherLounge := uuid.New()
	const id = "11111111-2222-3333-4444-555555555555"

	product := func(mod func(p *models.LoungeProduct)) *models.LoungeProduct {
		p := &models.LoungeProduct{LoungeID: lounge, Name: "Tea",
			IsActive: true, IsAvailable: true, IsPreOrderable: false}
		if mod != nil {
			mod(p)
		}
		return p
	}

	tests := []struct {
		name    string
		product *models.LoungeProduct
		reason  string // "" = allowed
	}{
		{"active and available", product(nil), ""},
		{"active, not available now but pre-orderable", product(func(p *models.LoungeProduct) {
			p.IsAvailable, p.IsPreOrderable = false, true
		}), ""},
		{"special package of this lounge (active)", product(func(p *models.LoungeProduct) {
			p.ProductType, p.IsAvailable, p.IsPreOrderable = models.LoungeProductTypePackage, true, true
		}), ""},
		{"not found", nil, models.PreOrderProductNotFound},
		{"another lounge's product", product(func(p *models.LoungeProduct) { p.LoungeID = otherLounge }), models.PreOrderOtherLounge},
		{"inactive", product(func(p *models.LoungeProduct) { p.IsActive = false }), models.PreOrderProductInactive},
		{"inactive special package", product(func(p *models.LoungeProduct) {
			p.ProductType, p.IsActive, p.IsAvailable, p.IsPreOrderable = models.LoungeProductTypePackage, false, false, true
		}), models.PreOrderProductInactive},
		{"neither available nor pre-orderable", product(func(p *models.LoungeProduct) {
			p.IsAvailable, p.IsPreOrderable = false, false
		}), models.PreOrderNotOrderable},
		// Another lounge's product is refused even when it is also inactive:
		// the lounge check comes first, so the message names the real problem.
		{"another lounge's inactive product", product(func(p *models.LoungeProduct) {
			p.LoungeID, p.IsActive = otherLounge, false
		}), models.PreOrderOtherLounge},
		// Lounges list special assistance as an amenity; it isn't sold.
		{"old Special Assistance service", product(func(p *models.LoungeProduct) {
			p.Name = "Special Assistance"
			p.ProductType = models.LoungeProductTypeService
			p.CategoryID = uuid.MustParse(models.SpecialAssistanceCategoryID)
		}), models.PreOrderAssistanceNotSold},
		{"old Special Assistance service of another lounge", product(func(p *models.LoungeProduct) {
			p.LoungeID = otherLounge
			p.CategoryID = uuid.MustParse(models.SpecialAssistanceCategoryID)
		}), models.PreOrderAssistanceNotSold},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := services.CheckPreOrderProductForTest(id, tt.product, lounge, "pre_trip")
			if tt.reason == "" {
				assert.NoError(t, err)
				return
			}
			var perr *models.InvalidPreOrderError
			require.True(t, errors.As(err, &perr), "want *models.InvalidPreOrderError, got %T: %v", err, err)
			assert.Equal(t, tt.reason, perr.Reason)
			assert.Equal(t, id, perr.ProductID)
			assert.Contains(t, perr.Message, "pre_trip")
		})
	}
}
