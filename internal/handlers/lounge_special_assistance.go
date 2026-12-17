package handlers

import (
	"log"

	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// ============================================================================
// SPECIAL ASSISTANCE ON LOUNGES (SCRUM-13)
//
// The lounge list and details carry a special_assistance object, so the app
// knows before the passenger chooses whether a lounge sells the service, which
// product to pre-order and what it costs. It is looked up once per response,
// for all its lounges.
// ============================================================================

// loungeAssistanceStore finds the Special Assistance service of each lounge.
type loungeAssistanceStore interface {
	GetLoungeAssistanceServices(loungeIDs []uuid.UUID) (map[uuid.UUID]database.LoungeAssistanceService, error)
}

// loungeAssistance is the Special Assistance service of the lounges in one
// response, by lounge ID.
type loungeAssistance map[uuid.UUID]database.LoungeAssistanceService

// lookUpLoungeAssistance loads the Special Assistance service of the given
// lounges. If the lookup fails, the response still goes out: every lounge
// shows available: false and the error is logged.
func (h *LoungeHandler) lookUpLoungeAssistance(lounges []models.Lounge) loungeAssistance {
	if h.assistance == nil || len(lounges) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(lounges))
	for i, l := range lounges {
		ids[i] = l.ID
	}
	services, err := h.assistance.GetLoungeAssistanceServices(ids)
	if err != nil {
		log.Printf("WARNING: Failed to look up special assistance for %d lounge(s); showing none: %v", len(ids), err)
		return nil
	}
	return services
}

// of returns the special_assistance object of one lounge.
func (a loungeAssistance) of(loungeID uuid.UUID) models.LoungeSpecialAssistance {
	service, ok := a[loungeID]
	if !ok {
		return models.LoungeSpecialAssistance{}
	}
	productID := service.ProductID.String()
	price := service.Price
	return models.LoungeSpecialAssistance{Available: true, ProductID: &productID, Price: &price}
}
