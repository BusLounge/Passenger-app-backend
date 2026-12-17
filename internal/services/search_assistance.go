package services

import (
	"github.com/google/uuid"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// ============================================================================
// SPECIAL ASSISTANCE IN SEARCH RESULTS (SCRUM-13)
//
// Each trip shows whether its bus offers Special Assistance and the price per
// traveler. It is filled in once the results are built, whatever search path
// found them, with one lookup for the whole page. The lookup is the one that
// prices assistance drafts (SCRUM-12), so the price shown is the price charged.
// ============================================================================

// tripAssistanceTierStore finds the active assistance tier of each trip's bus
// owner. Trips without one are left out of the map.
type tripAssistanceTierStore interface {
	GetActiveTiersForTrips(tripIDs []string) (map[string]database.TripAssistanceTier, error)
}

// addAssistanceAvailability sets assistance_available and assistance_price on
// every result and on the legs of transit results. If the lookup fails, search
// still answers: every trip is shown without assistance and the error is logged.
func (s *SearchService) addAssistanceAvailability(results []models.TripResult) {
	if len(results) == 0 || s.assistanceTiers == nil {
		return
	}

	seen := make(map[uuid.UUID]bool)
	var tripIDs []string
	add := func(r *models.TripResult) {
		if r == nil || r.TripID == uuid.Nil || seen[r.TripID] {
			return
		}
		seen[r.TripID] = true
		tripIDs = append(tripIDs, r.TripID.String())
	}
	for i := range results {
		if isTransitResult(&results[i]) {
			add(results[i].Leg1)
			add(results[i].Leg2)
		} else {
			add(&results[i])
		}
	}

	tiers, err := s.assistanceTiers.GetActiveTiersForTrips(tripIDs)
	if err != nil {
		if s.logger != nil {
			s.logger.WithError(err).WithField("trips", len(tripIDs)).
				Warn("Could not look up special assistance for search results; showing none")
		}
		return
	}
	for i := range results {
		applyTripAssistance(&results[i], tiers)
	}
}

// isTransitResult reports whether a result is a journey of two buses. Its own
// trip ID isn't a bus to look up (some search paths give it a new random ID);
// its legs are.
func isTransitResult(r *models.TripResult) bool {
	return r.Leg1 != nil || r.Leg2 != nil
}

// applyTripAssistance sets the assistance fields of one result from the tiers.
func applyTripAssistance(r *models.TripResult, tiers map[string]database.TripAssistanceTier) {
	if !isTransitResult(r) {
		tier, ok := tiers[r.TripID.String()]
		r.AssistanceAvailable = ok
		r.AssistancePrice = nil
		if ok {
			price := tier.Price
			r.AssistancePrice = &price
		}
		return
	}

	// A transit journey offers assistance only when every bus on it does, and
	// costs what each bus charges.
	available := true
	var total float64
	for _, leg := range []*models.TripResult{r.Leg1, r.Leg2} {
		if leg == nil {
			continue
		}
		applyTripAssistance(leg, tiers)
		if !leg.AssistanceAvailable {
			available = false
			continue
		}
		total += *leg.AssistancePrice
	}
	r.AssistanceAvailable = available
	r.AssistancePrice = nil
	if available {
		r.AssistancePrice = &total
	}
}
