package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/pkg/sms"
)

// BookingOrchestratorConfig holds configuration for the orchestrator
type BookingOrchestratorConfig struct {
	IntentTTL       time.Duration // How long intents are valid (default 10 min)
	PaymentTimeout  time.Duration // How long to wait for payment (default 15 min)
	DefaultCurrency string        // Default currency (default LKR)
}

// DefaultOrchestratorConfig returns default configuration
func DefaultOrchestratorConfig() BookingOrchestratorConfig {
	return BookingOrchestratorConfig{
		IntentTTL:       10 * time.Minute,
		PaymentTimeout:  15 * time.Minute,
		DefaultCurrency: "LKR",
	}
}

// BookingOrchestratorService handles the Intent → Payment → Confirm booking flow
type BookingOrchestratorService struct {
	intentRepo           *database.BookingIntentRepository
	tripSeatRepo         *database.TripSeatRepository
	scheduledTripRepo    *database.ScheduledTripRepository
	appBookingRepo       *database.AppBookingRepository
	loungeBookingRepo    *database.LoungeBookingRepository
	loungeRepo           *database.LoungeRepository
	loungePricing        loungePricingStore // lounge, lounge price and products, for pricing a lounge
	assistanceActivator  draftActivator     // assistance drafts activated on confirmation (SCRUM-14)
	busOwnerRouteRepo    *database.BusOwnerRouteRepository
	transportBookingRepo *database.TransportBookingRepository
	passengerRepo        *database.PassengerRepository
	transactionRepo      database.TransactionRepository
	payableService       *PAYableService
	walletService        *WalletService
	smsGateway           sms.SMSGateway
	config               BookingOrchestratorConfig
	logger               *logrus.Logger
}

// NewBookingOrchestratorService creates a new orchestrator service
func NewBookingOrchestratorService(
	intentRepo *database.BookingIntentRepository,
	tripSeatRepo *database.TripSeatRepository,
	scheduledTripRepo *database.ScheduledTripRepository,
	appBookingRepo *database.AppBookingRepository,
	loungeBookingRepo *database.LoungeBookingRepository,
	loungeRepo *database.LoungeRepository,
	busOwnerRouteRepo *database.BusOwnerRouteRepository,
	transportBookingRepo *database.TransportBookingRepository,
	passengerRepo *database.PassengerRepository,
	transactionRepo database.TransactionRepository,
	assistanceRepo *database.AssistanceRepository,
	payableService *PAYableService,
	walletService *WalletService,
	smsGateway sms.SMSGateway,
	config BookingOrchestratorConfig,
	logger *logrus.Logger,
) *BookingOrchestratorService {
	svc := &BookingOrchestratorService{
		intentRepo:           intentRepo,
		tripSeatRepo:         tripSeatRepo,
		scheduledTripRepo:    scheduledTripRepo,
		appBookingRepo:       appBookingRepo,
		loungeBookingRepo:    loungeBookingRepo,
		loungeRepo:           loungeRepo,
		loungePricing:        loungePricingRepos{lounges: loungeRepo, bookings: loungeBookingRepo},
		busOwnerRouteRepo:    busOwnerRouteRepo,
		transportBookingRepo: transportBookingRepo,
		passengerRepo:        passengerRepo,
		transactionRepo:      transactionRepo,
		payableService:       payableService,
		walletService:        walletService,
		smsGateway:           smsGateway,
		config:               config,
		logger:               logger,
	}
	if assistanceRepo != nil { // a nil pointer in the interface would not compare as nil
		svc.assistanceActivator = assistanceRepo
	}
	return svc
}

// getLoyaltyTierAndDiscount calculates tier name and bus fare discount percentage based on points
func getLoyaltyTierAndDiscount(points int) (string, float64) {
	if points >= 500 {
		return "Platinum", 15.0
	} else if points >= 400 {
		return "Gold", 10.0
	} else if points >= 200 {
		return "Silver", 5.0
	} else if points >= 100 {
		return "Bronze", 2.0
	}
	return "Blue", 0.0
}

// ============================================================================
// CREATE INTENT (Phase 1)
// ============================================================================

// CreateIntent creates a new booking intent with TTL-based holds
func (s *BookingOrchestratorService) CreateIntent(
	userID uuid.UUID,
	req *models.CreateBookingIntentRequest,
) (*models.BookingIntentResponse, error) {
	// 1. Check idempotency key if provided
	if req.IdempotencyKey != nil && *req.IdempotencyKey != "" {
		existing, err := s.intentRepo.GetIntentByIdempotencyKey(*req.IdempotencyKey, userID)
		if err != nil {
			return nil, fmt.Errorf("failed to check idempotency: %w", err)
		}
		if existing != nil {
			// Return existing intent
			return s.buildIntentResponse(existing), nil
		}
	}

	// 2. Validate request
	if err := req.Validate(); err != nil {
		return nil, err
	}

	expiresAt := time.Now().Add(s.config.IntentTTL)

	// 3. Build intent object
	intent := &models.BookingIntent{
		UserID:         userID,
		IntentType:     req.IntentType,
		Status:         models.IntentStatusHeld,
		Currency:       s.config.DefaultCurrency,
		ExpiresAt:      expiresAt,
		IdempotencyKey: req.IdempotencyKey,
	}

	// Fetch user details for defaults if missing
	userEmail, userGender, err := s.passengerRepo.GetUserEmailAndGender(userID)
	if err != nil {
		s.logger.WithError(err).Warn("Failed to fetch user email and gender for defaults")
	}

	// Capture passenger details from request if provided
	if req.Bus != nil {
		pName := req.Bus.PassengerName
		pPhone := req.Bus.PassengerPhone
		intent.PassengerName = &pName
		intent.PassengerPhone = &pPhone

		// Set defaults for email and gender if not provided
		if req.Bus.PassengerEmail == nil || *req.Bus.PassengerEmail == "" {
			req.Bus.PassengerEmail = userEmail
		}
		for i := range req.Bus.Seats {
			if req.Bus.Seats[i].PassengerGender == nil || *req.Bus.Seats[i].PassengerGender == "" {
				req.Bus.Seats[i].PassengerGender = userGender
			}
		}

		if req.ReturnBus != nil {
			if req.ReturnBus.PassengerEmail == nil || *req.ReturnBus.PassengerEmail == "" {
				req.ReturnBus.PassengerEmail = userEmail
			}
			for i := range req.ReturnBus.Seats {
				if req.ReturnBus.Seats[i].PassengerGender == nil || *req.ReturnBus.Seats[i].PassengerGender == "" {
					req.ReturnBus.Seats[i].PassengerGender = userGender
				}
			}
		}

		for legIdx := range req.Bus.Legs {
			for i := range req.Bus.Legs[legIdx].Seats {
				if req.Bus.Legs[legIdx].Seats[i].PassengerGender == nil || *req.Bus.Legs[legIdx].Seats[i].PassengerGender == "" {
					req.Bus.Legs[legIdx].Seats[i].PassengerGender = userGender
				}
			}
		}
	} else if req.PreTripLounge != nil && len(req.PreTripLounge.Guests) > 0 {
		gName := req.PreTripLounge.Guests[0].GuestName
		gPhone := req.PreTripLounge.Guests[0].GuestPhone
		intent.PassengerName = &gName
		intent.PassengerPhone = gPhone
	}

	// Initialize Legs array
	intent.Legs = make([]models.BookingIntentLeg, 0)
	var seq int = 1

	// 4. Process bus intent (if present)
	var totalBusFare float64
	var returnBusFare float64
	if req.Bus != nil {
		busPayload, busFare, err := s.processBusIntent(req.Bus, expiresAt)
		if err != nil {
			return nil, err
		}

		busJson, _ := json.Marshal(busPayload)
		intent.Legs = append(intent.Legs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeBusOutbound,
			LegIntent:       busJson,
			Fare:            busFare,
			SequenceOrder:   seq,
		})
		seq++
		totalBusFare += busFare

		if req.ReturnBus != nil {
			returnBusPayload, retFare, err := s.processBusIntent(req.ReturnBus, expiresAt)
			if err != nil {
				return nil, err
			}
			retJson, _ := json.Marshal(returnBusPayload)
			intent.Legs = append(intent.Legs, models.BookingIntentLeg{
				ID:              uuid.New(),
				BookingIntentID: intent.ID,
				LegType:         models.LegTypeBusReturn,
				LegIntent:       retJson,
				Fare:            retFare,
				SequenceOrder:   seq,
			})
			seq++
			returnBusFare = retFare
			totalBusFare += retFare
		}
	}

	var preLoungeFare float64
	var returnPreLoungeFare float64
	var transitLoungeFare float64
	var postLoungeFare float64
	var returnPostLoungeFare float64

	// 5. Process pre-trip lounge intent (if present)
	if req.PreTripLounge != nil {
		loungePayload, loungeFare, err := s.processLoungeIntent(req.PreTripLounge, intent.ID, expiresAt, "pre_trip")
		if err != nil {
			return nil, err
		}
		loungeJson, _ := json.Marshal(loungePayload)
		intent.Legs = append(intent.Legs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeLoungePreOutbound,
			LegIntent:       loungeJson,
			Fare:            loungeFare,
			SequenceOrder:   seq,
		})
		seq++
		preLoungeFare = loungeFare
	}

	if req.ReturnPreTripLounge != nil {
		returnPreLoungePayload, returnFare, err := s.processLoungeIntent(req.ReturnPreTripLounge, intent.ID, expiresAt, "return_pre_trip")
		if err != nil {
			return nil, err
		}
		retLoungeJson, _ := json.Marshal(returnPreLoungePayload)
		intent.Legs = append(intent.Legs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeLoungePreReturn,
			LegIntent:       retLoungeJson,
			Fare:            returnFare,
			SequenceOrder:   seq,
		})
		seq++
		returnPreLoungeFare = returnFare
	}

	// 6. Process transit lounge intent (if present)
	if req.TransitLounge != nil {
		loungePayload, loungeFare, err := s.processLoungeIntent(req.TransitLounge, intent.ID, expiresAt, "transit")
		if err != nil {
			return nil, err
		}
		transitJson, _ := json.Marshal(loungePayload)
		intent.Legs = append(intent.Legs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeTransitLounge,
			LegIntent:       transitJson,
			Fare:            loungeFare,
			SequenceOrder:   seq,
		})
		seq++
		transitLoungeFare = loungeFare
	}

	// 7. Process post-trip lounge intent (if present)
	if req.PostTripLounge != nil {
		loungePayload, loungeFare, err := s.processLoungeIntent(req.PostTripLounge, intent.ID, expiresAt, "post_trip")
		if err != nil {
			return nil, err
		}
		postJson, _ := json.Marshal(loungePayload)
		intent.Legs = append(intent.Legs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeLoungePostOutbound,
			LegIntent:       postJson,
			Fare:            loungeFare,
			SequenceOrder:   seq,
		})
		seq++
		postLoungeFare = loungeFare
	}

	if req.ReturnPostTripLounge != nil {
		returnPostLoungePayload, returnFare, err := s.processLoungeIntent(req.ReturnPostTripLounge, intent.ID, expiresAt, "return_post_trip")
		if err != nil {
			return nil, err
		}
		retPostJson, _ := json.Marshal(returnPostLoungePayload)
		intent.Legs = append(intent.Legs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeLoungePostReturn,
			LegIntent:       retPostJson,
			Fare:            returnFare,
			SequenceOrder:   seq,
		})
		seq++
		returnPostLoungeFare = returnFare
	}

	// 8. Calculate totals and check for loyalty tier discount
	subtotalAmount := totalBusFare + preLoungeFare + transitLoungeFare + postLoungeFare + returnPreLoungeFare + returnPostLoungeFare

	var discountApplied *models.IntentDiscountInfo
	loyaltyDiscountAmount := 0.0

	// Check passenger loyalty tier if there is bus fare (discounts apply to bus fares)
	if totalBusFare > 0 {
		points, err := s.passengerRepo.GetLoyaltyPoints(userID)
		if err != nil {
			s.logger.WithError(err).Warn("Failed to retrieve passenger loyalty points for discount")
		} else if points >= 100 {
			tierName, discountPct := getLoyaltyTierAndDiscount(points)
			if discountPct > 0 {
				loyaltyDiscountAmount = math.Round((totalBusFare*(discountPct/100.0))*100) / 100.0
				discountApplied = &models.IntentDiscountInfo{
					Code:           fmt.Sprintf("LOYALTY_%s", strings.ToUpper(tierName)),
					DiscountType:   "percentage",
					DiscountValue:  discountPct,
					DiscountAmount: loyaltyDiscountAmount,
				}
				s.logger.WithFields(logrus.Fields{
					"user_id":         userID,
					"points":          points,
					"tier":            tierName,
					"discount_pct":    discountPct,
					"discount_amount": loyaltyDiscountAmount,
				}).Info("Applied passenger loyalty discount to bus fare")
			}
		}
	}

	intent.TotalAmount = subtotalAmount - loyaltyDiscountAmount
	if intent.TotalAmount < 0 {
		intent.TotalAmount = 0
	}

	intent.PricingSnapshot = models.PricingSnapshot{
		BusFare:              totalBusFare,
		ReturnBusFare:        returnBusFare,
		PreLoungeFare:        preLoungeFare,
		ReturnPreLoungeFare:  returnPreLoungeFare,
		TransitLoungeFare:    transitLoungeFare,
		PostLoungeFare:       postLoungeFare,
		ReturnPostLoungeFare: returnPostLoungeFare,
		Total:                intent.TotalAmount,
		Currency:             intent.Currency,
		CalculatedAt:         time.Now(),
		DiscountApplied:      discountApplied,
	}

	// 8. Save intent to database
	if err := s.intentRepo.CreateIntent(intent); err != nil {
		// Rollback any holds we made
		s.rollbackHolds(intent.ID)
		return nil, fmt.Errorf("failed to create intent: %w", err)
	}

	// 9. Now that we have the intent ID, hold seats and lounge capacity
	if req.Bus != nil {
		var seatIDs []string
		for _, seat := range req.Bus.Seats {
			seatIDs = append(seatIDs, seat.TripSeatID)
		}
		if req.ReturnBus != nil {
			for _, seat := range req.ReturnBus.Seats {
				seatIDs = append(seatIDs, seat.TripSeatID)
			}
		}

		heldCount, err := s.intentRepo.HoldSeatsForIntent(intent.ID, seatIDs, expiresAt)
		if err != nil {
			s.rollbackHolds(intent.ID)
			s.intentRepo.UpdateIntentExpired(intent.ID)
			return nil, fmt.Errorf("failed to hold seats: %w", err)
		}

		if heldCount < len(seatIDs) {
			// Some seats couldn't be held - they were taken
			s.rollbackHolds(intent.ID)
			s.intentRepo.UpdateIntentExpired(intent.ID)

			// Find which seats were taken
			_, unavailable, _ := s.intentRepo.CheckSeatsAvailableForHold(seatIDs)
			return nil, s.buildPartialAvailabilityError(unavailable, nil, nil)
		}
	}

	// 10. Create lounge capacity holds
	if req.PreTripLounge != nil {
		err := s.createLoungeHold(intent.ID, req.PreTripLounge, expiresAt, "pre_trip")
		if err != nil {
			s.rollbackHolds(intent.ID)
			s.intentRepo.UpdateIntentExpired(intent.ID)
			return nil, err
		}
	}
	if req.ReturnPreTripLounge != nil {
		err := s.createLoungeHold(intent.ID, req.ReturnPreTripLounge, expiresAt, "return_pre_trip")
		if err != nil {
			s.rollbackHolds(intent.ID)
			s.intentRepo.UpdateIntentExpired(intent.ID)
			return nil, err
		}
	}
	if req.TransitLounge != nil {
		err := s.createLoungeHold(intent.ID, req.TransitLounge, expiresAt, "transit")
		if err != nil {
			s.rollbackHolds(intent.ID)
			s.intentRepo.UpdateIntentExpired(intent.ID)
			return nil, err
		}
	}
	if req.PostTripLounge != nil {
		err := s.createLoungeHold(intent.ID, req.PostTripLounge, expiresAt, "post_trip")
		if err != nil {
			s.rollbackHolds(intent.ID)
			s.intentRepo.UpdateIntentExpired(intent.ID)
			return nil, err
		}
	}
	if req.ReturnPostTripLounge != nil {
		err := s.createLoungeHold(intent.ID, req.ReturnPostTripLounge, expiresAt, "return_post_trip")
		if err != nil {
			s.rollbackHolds(intent.ID)
			s.intentRepo.UpdateIntentExpired(intent.ID)
			return nil, err
		}
	}

	s.logger.WithFields(logrus.Fields{
		"intent_id":    intent.ID,
		"user_id":      userID,
		"intent_type":  intent.IntentType,
		"total_amount": intent.TotalAmount,
		"expires_at":   expiresAt,
	}).Info("Booking intent created successfully")

	return s.buildIntentResponse(intent), nil
}

// processBusIntent validates and processes bus intent, returns payload and fare
func (s *BookingOrchestratorService) processBusIntent(
	req *models.BusIntentRequest,
	expiresAt time.Time,
) (*models.BusIntentPayload, float64, error) {
	// 1. Get scheduled trip details
	trip, err := s.scheduledTripRepo.GetByID(req.ScheduledTripID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get scheduled trip: %w", err)
	}
	if trip == nil {
		return nil, 0, fmt.Errorf("scheduled trip not found")
	}

	// 2. Check trip is still bookable
	if trip.Status != models.ScheduledTripStatusScheduled && trip.Status != models.ScheduledTripStatusConfirmed {
		return nil, 0, fmt.Errorf("trip is not available for booking (status: %s)", trip.Status)
	}
	if trip.DepartureDatetime.Before(time.Now()) {
		return nil, 0, fmt.Errorf("trip has already departed")
	}

	// 3. Get seat IDs and check availability
	seatIDs := make([]string, len(req.Seats))
	for i, seat := range req.Seats {
		seatIDs[i] = seat.TripSeatID
	}

	available, unavailable, err := s.intentRepo.CheckSeatsAvailableForHold(seatIDs)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to check seat availability: %w", err)
	}
	if len(unavailable) > 0 {
		return nil, 0, s.buildPartialAvailabilityError(unavailable, nil, nil)
	}

	// 4. Get seat prices
	seats, err := s.tripSeatRepo.GetByIDs(available)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get seat details: %w", err)
	}

	// Build seat map for quick lookup
	seatMap := make(map[string]models.TripSeat)
	for _, seat := range seats {
		seatMap[seat.ID] = seat
	}

	// 5. Build payload with prices
	var totalFare float64
	intentSeats := make([]models.BusIntentSeat, len(req.Seats))
	for i, reqSeat := range req.Seats {
		seat, exists := seatMap[reqSeat.TripSeatID]
		if !exists {
			return nil, 0, fmt.Errorf("seat %s not found", reqSeat.TripSeatID)
		}

		intentSeats[i] = models.BusIntentSeat{
			TripSeatID:      reqSeat.TripSeatID,
			SeatNumber:      seat.SeatNumber,
			SeatType:        seat.SeatType,
			SeatPrice:       seat.SeatPrice,
			PassengerName:   reqSeat.PassengerName,
			PassengerPhone:  reqSeat.PassengerPhone,
			PassengerGender: reqSeat.PassengerGender,
			IsPrimary:       reqSeat.IsPrimary,
		}
		totalFare += seat.SeatPrice
	}

	// 6. Get trip info for display
	tripInfo := &models.BusIntentTripInfo{
		DepartureDatetime: trip.DepartureDatetime,
	}

	// Get route name
	if trip.BusOwnerRouteID != nil {
		route, err := s.busOwnerRouteRepo.GetByID(*trip.BusOwnerRouteID)
		if err == nil && route != nil {
			if route.MasterRouteID != "" {
				// Has master route - would need another lookup for route name
				tripInfo.RouteName = route.CustomRouteName
			} else {
				tripInfo.RouteName = route.CustomRouteName
			}
		}
	}

	// 5a. Build legs payload if present
	var legsPayload []models.BusIntentLegPayload
	if len(req.Legs) > 0 {
		for _, legReq := range req.Legs {
			legSeats := make([]models.BusIntentSeat, len(legReq.Seats))
			for j, reqSeat := range legReq.Seats {
				seat, exists := seatMap[reqSeat.TripSeatID]
				if !exists {
					return nil, 0, fmt.Errorf("seat %s not found in leg", reqSeat.TripSeatID)
				}
				legSeats[j] = models.BusIntentSeat{
					TripSeatID:      reqSeat.TripSeatID,
					SeatNumber:      seat.SeatNumber,
					SeatType:        seat.SeatType,
					SeatPrice:       seat.SeatPrice,
					PassengerName:   reqSeat.PassengerName,
					PassengerPhone:  reqSeat.PassengerPhone,
					PassengerGender: reqSeat.PassengerGender,
					IsPrimary:       reqSeat.IsPrimary,
				}
			}
			legsPayload = append(legsPayload, models.BusIntentLegPayload{
				ScheduledTripID:   legReq.ScheduledTripID,
				BoardingStopID:    legReq.BoardingStopID,
				BoardingStopName:  legReq.BoardingStopName,
				AlightingStopID:   legReq.AlightingStopID,
				AlightingStopName: legReq.AlightingStopName,
				Seats:             legSeats,
			})
		}
	}

	payload := &models.BusIntentPayload{
		ScheduledTripID:   req.ScheduledTripID,
		BoardingStopID:    req.BoardingStopID,
		BoardingStopName:  req.BoardingStopName,
		AlightingStopID:   req.AlightingStopID,
		AlightingStopName: req.AlightingStopName,
		Seats:             intentSeats,
		PassengerName:     req.PassengerName,
		PassengerPhone:    req.PassengerPhone,
		PassengerEmail:    req.PassengerEmail,
		SpecialRequests:   req.SpecialRequests,
		SearchFromLounge:  req.SearchFromLounge,
		SearchToLounge:    req.SearchToLounge,
		TripInfo:          tripInfo,
		Legs:              legsPayload,
	}

	return payload, totalFare, nil
}

// processLoungeIntent validates and processes lounge intent, returns payload and fare
func (s *BookingOrchestratorService) processLoungeIntent(
	req *models.LoungeIntentRequest,
	intentID uuid.UUID,
	expiresAt time.Time,
	loungeType string, // "pre_trip", "transit", or "post_trip"
) (*models.LoungeIntentPayload, float64, error) {
	// 1. Get lounge details
	loungeID, err := uuid.Parse(req.LoungeID)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid lounge_id for %s lounge", loungeType)
	}

	lounge, err := s.loungePricing.GetLoungeByID(loungeID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get lounge: %w", err)
	}
	if lounge == nil {
		return nil, 0, fmt.Errorf("lounge not found")
	}

	// 2. Check if lounge is approved and operational
	if lounge.Status != "approved" {
		return nil, 0, fmt.Errorf("lounge is not available for booking (status: %s)", lounge.Status)
	}
	if !lounge.IsOperational {
		return nil, 0, fmt.Errorf("lounge is temporarily closed")
	}

	// 3. Get lounge price based on pricing type
	priceStr, err := s.loungePricing.GetLoungePrice(loungeID, req.PricingType)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get lounge price: %w", err)
	}

	var pricePerGuest float64
	fmt.Sscanf(priceStr, "%f", &pricePerGuest)

	// 3. Build guests list
	guests := make([]models.LoungeIntentGuest, len(req.Guests))
	for i, g := range req.Guests {
		guests[i] = models.LoungeIntentGuest{
			GuestName:  g.GuestName,
			GuestPhone: g.GuestPhone,
			IsPrimary:  i == 0, // First guest is primary
		}
	}
	guestCount := len(guests)

	// 4. Calculate lounge base price
	basePrice := pricePerGuest * float64(guestCount)

	// 5. Process pre-orders if any
	var preOrderTotal float64
	preOrders := make([]models.LoungeIntentPreOrder, 0)
	for _, po := range req.PreOrders {
		// A zero or negative quantity would lower the price. CreateIntent's
		// binding already refuses it; add-lounge payloads aren't bound that way.
		if po.Quantity < 1 {
			return nil, 0, invalidPreOrder(po.ProductID, models.PreOrderInvalidQuantity,
				"pre-order quantity for product %s at the %s lounge must be at least 1", po.ProductID, loungeType)
		}
		// Refuse (422) a product of another lounge, an inactive one, or an
		// unknown one, instead of charging for it or dropping it silently.
		product, err := s.lookUpPreOrderProduct(po.ProductID, loungeID, loungeType)
		if err != nil {
			return nil, 0, err
		}

		var unitPrice float64
		fmt.Sscanf(product.Price, "%f", &unitPrice)

		preOrders = append(preOrders, models.LoungeIntentPreOrder{
			ProductID:   po.ProductID,
			ProductName: product.Name,
			ProductType: string(product.ProductType),
			ImageURL:    product.ImageURL,
			Quantity:    po.Quantity,
			UnitPrice:   unitPrice,
			TotalPrice:  unitPrice * float64(po.Quantity),
		})
		preOrderTotal += unitPrice * float64(po.Quantity)
	}

	var transportCost float64
	if req.TransportCost != nil && *req.TransportCost != "" {
		fmt.Sscanf(*req.TransportCost, "%f", &transportCost)
	}

	totalPrice := basePrice + preOrderTotal + transportCost

	// 6. Build payload
	payload := &models.LoungeIntentPayload{
		LoungeID:                  req.LoungeID,
		LoungeName:                lounge.LoungeName,
		PricingType:               req.PricingType,
		Date:                      req.Date,
		CheckInTime:               req.CheckInTime,
		CheckOutTime:              req.CheckOutTime,
		GuestCount:                guestCount,
		Guests:                    guests,
		PreOrders:                 preOrders,
		PricePerGuest:             pricePerGuest,
		BasePrice:                 basePrice,
		PreOrderTotal:             preOrderTotal,
		TotalPrice:                totalPrice,
		TransportType:             req.TransportType,
		TransportPickupLocation:   req.TransportPickupLocation,
		TransportPickupLocationID: req.TransportPickupLocationID,
		TransportCost:             req.TransportCost,
		TransportTime:             req.TransportTime,
	}

	return payload, totalPrice, nil
}

// createLoungeHold creates a lounge capacity hold
func (s *BookingOrchestratorService) createLoungeHold(
	intentID uuid.UUID,
	req *models.LoungeIntentRequest,
	expiresAt time.Time,
	loungeType string,
) error {
	loungeID, _ := uuid.Parse(req.LoungeID)
	guestCount := len(req.Guests)

	// For now, use current date. In production, this would come from trip info
	date := time.Now()
	timeSlotStart := "09:00"
	timeSlotEnd := "12:00"

	// Check capacity
	available, err := s.intentRepo.GetLoungeCapacityAvailable(loungeID, date, timeSlotStart, timeSlotEnd)
	if err != nil {
		return fmt.Errorf("failed to check lounge capacity: %w", err)
	}
	if available < guestCount {
		return fmt.Errorf("lounge does not have enough capacity (available: %d, requested: %d)", available, guestCount)
	}

	// Create hold
	hold := &models.LoungeCapacityHold{
		LoungeID:      loungeID,
		IntentID:      intentID,
		Date:          date,
		TimeSlotStart: timeSlotStart,
		TimeSlotEnd:   timeSlotEnd,
		GuestsCount:   guestCount,
		HeldUntil:     expiresAt,
	}

	return s.intentRepo.CreateLoungeCapacityHold(hold)
}

// ============================================================================
// INITIATE PAYMENT (Phase 2)
// ============================================================================

// InitiatePayment initiates payment for an intent
func (s *BookingOrchestratorService) InitiatePayment(
	intentID uuid.UUID,
	userID uuid.UUID,
) (*models.InitiatePaymentResponse, error) {
	// 1. Get intent
	intent, err := s.intentRepo.GetIntentByID(intentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get intent: %w", err)
	}
	if intent == nil {
		return nil, fmt.Errorf("intent not found")
	}

	// 2. Verify ownership
	if intent.UserID != userID {
		return nil, fmt.Errorf("unauthorized: intent belongs to another user")
	}

	// 3. Check can initiate payment
	if !intent.CanInitiatePayment() {
		if intent.IsExpired() {
			return nil, fmt.Errorf("intent has expired")
		}
		return nil, fmt.Errorf("intent is not in valid state for payment (status: %s)", intent.Status)
	}

	// 4. Generate payment reference (using intent ID as invoice ID)
	paymentRef := fmt.Sprintf("INT-%s", intent.ID.String()[:8])
	amountStr := fmt.Sprintf("%.2f", intent.TotalAmount)

	// 5. Update intent to payment_pending
	if err := s.intentRepo.UpdateIntentPaymentPending(intent.ID); err != nil {
		return nil, fmt.Errorf("failed to update intent: %w", err)
	}

	// 6. Build payment response
	var response *models.InitiatePaymentResponse

	// Check if PAYable service is configured
	if s.payableService != nil && s.payableService.IsConfigured() {
		// Use real PAYable integration
		var pName, pPhone string
		if intent.PassengerName != nil {
			pName = *intent.PassengerName
		}
		if intent.PassengerPhone != nil {
			pPhone = *intent.PassengerPhone
		}

		payableParams := &InitiatePaymentParams{
			InvoiceID:        paymentRef,
			Amount:           amountStr,
			CurrencyCode:     intent.Currency,
			CustomerName:     pName,
			CustomerPhone:    pPhone,
			OrderDescription: fmt.Sprintf("Bus Booking - %s", paymentRef),
		}

		payableResp, err := s.payableService.InitiatePayment(payableParams)
		if err != nil {
			s.logger.WithError(err).Error("Failed to initiate PAYable payment")
			// Don't fail completely - return a response that allows retry
			return nil, fmt.Errorf("payment gateway error: %w", err)
		}

		response = &models.InitiatePaymentResponse{
			PaymentURL:      payableResp.PaymentPage,
			InvoiceID:       paymentRef,
			Amount:          amountStr,
			Currency:        intent.Currency,
			UID:             payableResp.UID,
			StatusIndicator: payableResp.StatusIndicator,
			ExpiresAt:       intent.ExpiresAt,
		}

		// Store UID and StatusIndicator for webhook verification
		if err := s.intentRepo.UpdateIntentPaymentUID(intent.ID, payableResp.UID, payableResp.StatusIndicator); err != nil {
			s.logger.WithError(err).Warn("Failed to store payment UID - webhook verification may fail")
		}

		s.logger.WithFields(logrus.Fields{
			"intent_id":    intentID,
			"payment_ref":  paymentRef,
			"amount":       intent.TotalAmount,
			"uid":          payableResp.UID,
			"payment_page": payableResp.PaymentPage,
			"environment":  s.payableService.GetEnvironment(),
		}).Info("PAYable payment initiated for booking intent")
	} else {
		// Development mode - return placeholder URL
		s.logger.Warn("PAYable service not configured - using placeholder payment URL")
		response = &models.InitiatePaymentResponse{
			PaymentURL: fmt.Sprintf("https://gateway.payable.lk/pay/%s", paymentRef),
			InvoiceID:  paymentRef,
			Amount:     amountStr,
			Currency:   intent.Currency,
			ExpiresAt:  intent.ExpiresAt,
		}

		s.logger.WithFields(logrus.Fields{
			"intent_id":   intentID,
			"payment_ref": paymentRef,
			"amount":      intent.TotalAmount,
			"mode":        "placeholder",
		}).Info("Payment initiated for booking intent (placeholder mode)")
	}

	return response, nil
}

// ============================================================================
// CONFIRM BOOKING (Phase 3)
// ============================================================================

// ConfirmBooking confirms a booking intent after payment
func (s *BookingOrchestratorService) ConfirmBooking(
	intentID uuid.UUID,
	userID uuid.UUID,
	paymentReference *string,
	paymentGateway *string,
) (*models.ConfirmBookingResponse, error) {
	// 1. Get intent
	intent, err := s.intentRepo.GetIntentByID(intentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get intent: %w", err)
	}
	if intent == nil {
		return nil, fmt.Errorf("intent not found")
	}

	// Log the intent state for debugging - using Info level for visibility
	confirmFields := logrus.Fields{
		"intent_id":                 intent.ID,
		"intent_type":               intent.IntentType,
		"status":                    intent.Status,
		"has_bus_intent":            intent.GetBusIntent() != nil,
		"has_pre_lounge_intent":     intent.GetPreTripLoungeIntent() != nil,
		"has_transit_lounge_intent": intent.GetTransitLoungeIntent() != nil,
		"has_post_lounge_intent":    intent.GetPostTripLoungeIntent() != nil,
		"pre_lounge_fare":           intent.PricingSnapshot.PreLoungeFare,
		"transit_lounge_fare":       intent.PricingSnapshot.TransitLoungeFare,
		"post_lounge_fare":          intent.PricingSnapshot.PostLoungeFare,
		"total_amount":              intent.TotalAmount,
	}
	// Add lounge IDs if present for detailed diagnosis
	if intent.GetPreTripLoungeIntent() != nil {
		confirmFields["pre_lounge_id"] = intent.GetPreTripLoungeIntent().LoungeID
		confirmFields["pre_lounge_name"] = intent.GetPreTripLoungeIntent().LoungeName
	}
	if intent.GetPostTripLoungeIntent() != nil {
		confirmFields["post_lounge_id"] = intent.GetPostTripLoungeIntent().LoungeID
	}
	s.logger.WithFields(confirmFields).Info("ConfirmBooking: Retrieved intent for confirmation")

	// 2. Verify ownership
	if intent.UserID != userID {
		return nil, fmt.Errorf("unauthorized: intent belongs to another user")
	}

	// 3. Check if already confirmed
	if intent.Status == models.IntentStatusConfirmed {
		// Return existing bookings (idempotent)
		return s.buildConfirmResponse(intent), nil
	}

	// 4. Check can confirm
	if !intent.CanConfirm() {
		if intent.IsExpired() {
			return nil, fmt.Errorf("intent has expired, seats have been released")
		}
		return nil, fmt.Errorf("intent cannot be confirmed (status: %s)", intent.Status)
	}

	// 5. Handle internal wallet payment
	if paymentGateway != nil && *paymentGateway == "internal_wallet" {
		if s.walletService == nil {
			return nil, fmt.Errorf("wallet service not configured")
		}
		// Deduct balance (nothing to deduct when discounts bring the total to zero)
		if intent.TotalAmount != 0 {
			err := s.walletService.DeductBalance(
				userID,
				intent.TotalAmount,
				intent.ID.String(),
				fmt.Sprintf("Booking Payment: %s", intent.ID.String()[:8]),
			)
			if err != nil {
				s.logger.WithError(err).Warn("Failed to deduct wallet balance during confirm")
				return nil, fmt.Errorf("wallet payment failed: %w", err)
			}
		}

		// Map payment status for internal wallet
		if err := s.intentRepo.UpdateIntentPaymentSuccess(intent.ID); err != nil {
			s.logger.WithError(err).Warn("Failed to update payment status after wallet deduction")
		}
	} else {
		// 5b. Verify payment for external gateways
		// For now, we trust the payment reference
		if paymentReference != nil && *paymentReference != "" {
			if err := s.intentRepo.UpdateIntentPaymentSuccess(intent.ID); err != nil {
				s.logger.WithError(err).Warn("Failed to update payment status")
			}

			pg := "payhere"
			if paymentGateway != nil && *paymentGateway != "" {
				pg = *paymentGateway
			}

			refID := intent.ID
			subtotal := intent.TotalAmount
			discountAmount := 0.0
			if intent.PricingSnapshot.DiscountApplied != nil {
				discountAmount = intent.PricingSnapshot.DiscountApplied.DiscountAmount
				subtotal = intent.TotalAmount + discountAmount
			}
			globalTx := &models.Transaction{
				UserID:            userID,
				ReferenceType:     "booking", // Refers to a booking intent in this phase
				ReferenceID:       &refID,
				PaymentSource:     pg,
				ProviderReference: paymentReference,
				Subtotal:          subtotal,
				TaxAmount:         0,
				TotalAmount:       intent.TotalAmount,
				PriceBreakdown: models.TransactionPriceBreakdown{
					"payment_amount":  intent.TotalAmount,
					"discount_amount": discountAmount,
				},
				Status: "success",
			}
			if err := s.transactionRepo.CreateTransaction(nil, globalTx); err != nil {
				s.logger.WithError(err).Warn("Failed to create global transaction for external gateway")
			}
		}
	}

	// 6. Mark as confirming
	if err := s.intentRepo.UpdateIntentStatus(intent.ID, models.IntentStatusConfirming); err != nil {
		return nil, fmt.Errorf("failed to update intent status: %w", err)
	}

	// 7. Create actual bookings in a transaction
	var busBookingID, preLoungeBookingID, transitLoungeBookingID, postLoungeBookingID *uuid.UUID
	var returnBusBookingID, returnPreLoungeBookingID, returnPostLoungeBookingID *uuid.UUID
	_, _, _ = returnBusBookingID, returnPreLoungeBookingID, returnPostLoungeBookingID
	var masterRef string
	var masterBookingID *uuid.UUID
	// Lounge bookings created below, for activating lounge assistance drafts
	var confirmedLounges []database.ConfirmedLoungeBooking

	// Create bus booking if present
	if intent.GetBusIntent() != nil {
		busBooking, bookingRef, masterID, err := s.createBusBookingFromIntent(intent, paymentReference, paymentGateway)
		if err != nil {
			// Mark as confirmation failed
			s.intentRepo.UpdateIntentConfirmationFailed(intent.ID)
			return nil, fmt.Errorf("failed to create bus booking: %w", err)
		}
		busBookingUUID, _ := uuid.Parse(busBooking.ID)
		busBookingID = &busBookingUUID
		masterRef = bookingRef
		masterBookingID = masterID
	} else {
		// For intents without a bus booking (e.g. lounge_only), we must still create a master booking record.
		pName := ""
		if intent.PassengerName != nil {
			pName = *intent.PassengerName
		} else if intent.GetPreTripLoungeIntent() != nil && len(intent.GetPreTripLoungeIntent().Guests) > 0 {
			pName = intent.GetPreTripLoungeIntent().Guests[0].GuestName
		}

		pPhone := ""
		if intent.PassengerPhone != nil {
			pPhone = *intent.PassengerPhone
		}

		bType := models.BookingTypeLoungeOnly
		if intent.IntentType != models.IntentTypeLoungeOnly {
			bType = models.BookingType(intent.IntentType)
		}

		now := time.Now()
		masterBooking := &models.MasterBooking{
			UserID:           intent.UserID.String(),
			BookingType:      bType,
			BookingIntentID:  intent.ID.String(),
			Subtotal:         intent.TotalAmount,
			TotalAmount:      intent.TotalAmount,
			PaymentStatus:    models.MasterPaymentPaid,
			PaymentGateway:   paymentGateway,
			PaymentReference: paymentReference,
			PaymentMethod:    paymentGateway, // Fallback mapping as method is not explicitly passed
			PaidAt:           &now,
			BookingStatus:    models.MasterBookingConfirmed,
			PassengerName:    pName,
			PassengerPhone:   pPhone,
			BookingSource:    models.BookingSourceApp,
		}

		userEmail, _, _ := s.passengerRepo.GetUserEmailAndGender(intent.UserID)
		masterBooking.PassengerEmail = userEmail

		response, err := s.appBookingRepo.CreateBooking(masterBooking, nil, nil, s.tripSeatRepo)
		if err != nil {
			s.intentRepo.UpdateIntentConfirmationFailed(intent.ID)
			return nil, fmt.Errorf("failed to create master booking: %w", err)
		}
		masterID, _ := uuid.Parse(response.Booking.ID)
		masterBookingID = &masterID
		masterRef = response.Booking.BookingReference
	}

	// Create pre-trip lounge booking if present
	if intent.GetPreTripLoungeIntent() != nil {
		// Determine booking type: standalone for lounge-only, pre_trip when with bus
		loungeBookingType := "pre_trip"
		if intent.IntentType == models.IntentTypeLoungeOnly {
			loungeBookingType = "standalone"
		}

		s.logger.WithFields(logrus.Fields{
			"intent_id":    intent.ID,
			"lounge_id":    intent.GetPreTripLoungeIntent().LoungeID,
			"lounge_name":  intent.GetPreTripLoungeIntent().LoungeName,
			"total_price":  intent.GetPreTripLoungeIntent().TotalPrice,
			"booking_type": loungeBookingType,
		}).Info("Creating lounge booking from intent")

		preLoungeBooking, err := s.createLoungeBookingFromIntent(intent, intent.GetPreTripLoungeIntent(), loungeBookingType, masterBookingID, busBookingID)
		if err != nil {
			s.logger.WithFields(logrus.Fields{
				"error":        err.Error(),
				"intent_id":    intent.ID,
				"lounge_id":    intent.GetPreTripLoungeIntent().LoungeID,
				"booking_type": loungeBookingType,
			}).Error("Failed to create lounge booking")

			// For lounge_only intents, if lounge booking fails, the whole intent fails
			if intent.IntentType == models.IntentTypeLoungeOnly {
				s.intentRepo.UpdateIntentConfirmationFailed(intent.ID)
				return nil, fmt.Errorf("failed to create lounge booking: %w", err)
			}
			// For combined intents, continue - at least bus booking is created
		} else {
			id := preLoungeBooking.ID
			preLoungeBookingID = &id
			confirmedLounges = append(confirmedLounges, confirmedLounge(models.LegTypeLoungePreOutbound, preLoungeBooking))
			s.logger.WithFields(logrus.Fields{
				"pre_lounge_booking_id": id,
				"booking_reference":     preLoungeBooking.BookingReference,
			}).Info("Pre-trip lounge booking created successfully")
			if masterRef == "" {
				masterRef = preLoungeBooking.BookingReference
			}

			// Create return pre-trip lounge booking if present
			if intent.GetPreTripLoungeIntent().ReturnLounge != nil {
				returnPreBooking, err := s.createLoungeBookingFromIntent(intent, intent.GetPreTripLoungeIntent().ReturnLounge, "return_pre_trip", masterBookingID, busBookingID)
				if err != nil {
					s.logger.WithError(err).Error("Failed to create return pre-trip lounge booking")
				} else {
					id := returnPreBooking.ID
					returnPreLoungeBookingID = &id
					confirmedLounges = append(confirmedLounges, confirmedLounge(models.LegTypeLoungePreReturn, returnPreBooking))
					// We don't link the return lounge booking ID back to the intents table since it requires no schema changes
					s.logger.WithField("return_pre_lounge_booking_id", returnPreBooking.ID).Info("Return pre-trip lounge booking inserted successfully")

					// Confirm the hold & status separately (usually handled via returned ID, we'll manually apply it since it isn't in intent table)
					s.loungeBookingRepo.UpdateLoungeBookingStatus(returnPreBooking.ID, models.LoungeBookingStatusConfirmed)
					s.loungeBookingRepo.UpdatePaymentStatus(returnPreBooking.ID, models.LoungePaymentPaid)
				}
			}

			// Create transport booking if requested
			if err := s.createTransportBookingFromIntent(intent, intent.GetPreTripLoungeIntent(), masterBookingID, "pre_trip"); err != nil {
				s.logger.WithError(err).Error("Failed to create transport booking for pre-trip lounge")
			}
		}
	} else {
		s.logger.WithField("intent_id", intent.ID).Info("No pre-trip lounge intent found - skipping lounge booking creation")
	}

	// Create transit lounge booking if present
	if intent.GetTransitLoungeIntent() != nil {
		s.logger.WithFields(logrus.Fields{
			"intent_id":   intent.ID,
			"lounge_id":   intent.GetTransitLoungeIntent().LoungeID,
			"lounge_name": intent.GetTransitLoungeIntent().LoungeName,
			"total_price": intent.GetTransitLoungeIntent().TotalPrice,
		}).Info("Creating transit lounge booking from intent")

		transitLoungeBooking, err := s.createLoungeBookingFromIntent(intent, intent.GetTransitLoungeIntent(), "transit", masterBookingID, busBookingID)
		if err != nil {
			s.logger.WithError(err).Error("Failed to create transit lounge booking")
		} else {
			id := transitLoungeBooking.ID
			transitLoungeBookingID = &id
			confirmedLounges = append(confirmedLounges, confirmedLounge(models.LegTypeTransitLounge, transitLoungeBooking))
			if masterRef == "" {
				masterRef = transitLoungeBooking.BookingReference
			}

			// Create transport booking if requested
			if err := s.createTransportBookingFromIntent(intent, intent.GetTransitLoungeIntent(), masterBookingID, "transit"); err != nil {
				s.logger.WithError(err).Error("Failed to create transport booking for transit lounge")
			}
		}
	}

	// Create post-trip lounge booking if present
	if intent.GetPostTripLoungeIntent() != nil {
		postLoungeBooking, err := s.createLoungeBookingFromIntent(intent, intent.GetPostTripLoungeIntent(), "post_trip", masterBookingID, busBookingID)
		if err != nil {
			s.logger.WithFields(logrus.Fields{
				"error":     err.Error(),
				"intent_id": intent.ID,
				"lounge_id": intent.GetPostTripLoungeIntent().LoungeID,
			}).Error("Failed to create post-trip lounge booking")
		} else {
			id := postLoungeBooking.ID
			postLoungeBookingID = &id
			confirmedLounges = append(confirmedLounges, confirmedLounge(models.LegTypeLoungePostOutbound, postLoungeBooking))
			if masterRef == "" {
				masterRef = postLoungeBooking.BookingReference
			}

			// Create return post-trip lounge booking if present
			if intent.GetPostTripLoungeIntent().ReturnLounge != nil {
				returnPostBooking, err := s.createLoungeBookingFromIntent(intent, intent.GetPostTripLoungeIntent().ReturnLounge, "return_post_trip", masterBookingID, busBookingID)
				if err != nil {
					s.logger.WithError(err).Error("Failed to create return post-trip lounge booking")
				} else {
					id := returnPostBooking.ID
					returnPostLoungeBookingID = &id
					confirmedLounges = append(confirmedLounges, confirmedLounge(models.LegTypeLoungePostReturn, returnPostBooking))
					s.logger.WithField("return_post_lounge_booking_id", returnPostBooking.ID).Info("Return post-trip lounge booking inserted successfully")

					s.loungeBookingRepo.UpdateLoungeBookingStatus(returnPostBooking.ID, models.LoungeBookingStatusConfirmed)
					s.loungeBookingRepo.UpdatePaymentStatus(returnPostBooking.ID, models.LoungePaymentPaid)
				}
			}

			// Create transport booking if requested
			if err := s.createTransportBookingFromIntent(intent, intent.GetPostTripLoungeIntent(), masterBookingID, "post_trip"); err != nil {
				s.logger.WithError(err).Error("Failed to create transport booking for post-trip lounge")
			}
		}
	}

	// 8. Mark intent as confirmed and, in the same transaction, turn its
	// assistance drafts into requests linked to the bookings just created
	// (SCRUM-14). Drafts whose lounge booking failed above are expired.
	if err := s.confirmIntentWithAssistance(intent.ID, masterBookingID, confirmedLounges); err != nil {
		return nil, fmt.Errorf("failed to mark intent as confirmed: %w", err)
	}

	// 9. Confirm lounge holds (convert from held to confirmed)
	s.intentRepo.ConfirmLoungeHoldsForIntent(intent.ID)

	// 10. Update lounge booking statuses and payment status to confirmed/paid
	if preLoungeBookingID != nil {
		if err := s.loungeBookingRepo.UpdateLoungeBookingStatus(*preLoungeBookingID, models.LoungeBookingStatusConfirmed); err != nil {
			s.logger.WithError(err).WithField("lounge_booking_id", preLoungeBookingID).Error("Failed to update pre-lounge booking status")
		}
		if err := s.loungeBookingRepo.UpdatePaymentStatus(*preLoungeBookingID, models.LoungePaymentPaid); err != nil {
			s.logger.WithError(err).WithField("lounge_booking_id", preLoungeBookingID).Error("Failed to update pre-lounge payment status")
		}
	}
	if transitLoungeBookingID != nil {
		if err := s.loungeBookingRepo.UpdateLoungeBookingStatus(*transitLoungeBookingID, models.LoungeBookingStatusConfirmed); err != nil {
			s.logger.WithError(err).WithField("lounge_booking_id", transitLoungeBookingID).Error("Failed to update transit-lounge booking status")
		}
		if err := s.loungeBookingRepo.UpdatePaymentStatus(*transitLoungeBookingID, models.LoungePaymentPaid); err != nil {
			s.logger.WithError(err).WithField("lounge_booking_id", transitLoungeBookingID).Error("Failed to update transit-lounge payment status")
		}
	}
	if postLoungeBookingID != nil {
		if err := s.loungeBookingRepo.UpdateLoungeBookingStatus(*postLoungeBookingID, models.LoungeBookingStatusConfirmed); err != nil {
			s.logger.WithError(err).WithField("lounge_booking_id", postLoungeBookingID).Error("Failed to update post-lounge booking status")
		}
		if err := s.loungeBookingRepo.UpdatePaymentStatus(*postLoungeBookingID, models.LoungePaymentPaid); err != nil {
			s.logger.WithError(err).WithField("lounge_booking_id", postLoungeBookingID).Error("Failed to update post-lounge payment status")
		}
	}

	// 11. Refresh intent to get booking IDs
	intent, _ = s.intentRepo.GetIntentByID(intentID)

	// 12. Award loyalty points based on total amount (1 point per 100 LKR spent, min 1 point)
	pointsToAward := int(intent.TotalAmount / 100)
	if pointsToAward < 1 {
		pointsToAward = 1
	}
	if err := s.passengerRepo.AddLoyaltyPoints(userID, pointsToAward, masterRef); err != nil {
		s.logger.WithError(err).Error("Failed to award loyalty points")
	} else {
		s.logger.WithFields(logrus.Fields{
			"points":    pointsToAward,
			"user_id":   userID,
			"reference": masterRef,
		}).Info("Loyalty points awarded successfully")
	}

	s.logger.WithFields(logrus.Fields{
		"intent_id":                 intentID,
		"master_reference":          masterRef,
		"bus_booking_id":            busBookingID,
		"pre_lounge_booking_id":     preLoungeBookingID,
		"transit_lounge_booking_id": transitLoungeBookingID,
		"post_lounge_booking_id":    postLoungeBookingID,
	}).Info("Booking confirmed successfully")

	// Send Booking Confirmation SMS via Intent Passenger Phone
	if s.smsGateway != nil && intent.PassengerPhone != nil && *intent.PassengerPhone != "" {
		s.logger.Info("Sending booking confirmation SMS notification via orchestrator")
		msg := fmt.Sprintf("Your booking is confirmed! Ref: %s. Total: %.2f", masterRef, intent.TotalAmount)
		go s.smsGateway.SendBulkSMS([]string{*intent.PassengerPhone}, msg)
	}

	return s.buildConfirmResponse(intent), nil
}

// createBusBookingFromIntent creates a bus booking from intent data
func (s *BookingOrchestratorService) createBusBookingFromIntent(intent *models.BookingIntent, paymentReference *string, paymentGateway *string) (*models.BusBooking, string, *uuid.UUID, error) {
	busIntent := intent.GetBusIntent()

	// Critical: scheduled_trip_id must be a valid non-empty UUID string.
	// If the JSONB payload was stored/retrieved incorrectly, this prevents
	// a cryptic PostgreSQL error: invalid input syntax for type uuid: ""
	if busIntent.ScheduledTripID == "" {
		s.logger.WithField("intent_id", intent.ID).Error("createBusBookingFromIntent: ScheduledTripID is empty in bus intent payload")
		return nil, "", nil, fmt.Errorf("failed to create bus booking: scheduled_trip_id is missing from intent payload")
	}

	// Determine booking type based on lounge intents
	bookingType := models.BookingTypeBusOnly
	if intent.GetPreTripLoungeIntent() != nil || intent.GetTransitLoungeIntent() != nil || intent.GetPostTripLoungeIntent() != nil {
		bookingType = models.BookingTypeBusWithLounge
	}

	discountAmount := 0.0
	var promoCode *string
	var promoDiscountType *string
	var promoDiscountValue float64

	if intent.PricingSnapshot.DiscountApplied != nil {
		discountAmount = intent.PricingSnapshot.DiscountApplied.DiscountAmount
		promoCode = &intent.PricingSnapshot.DiscountApplied.Code
		promoDiscountType = &intent.PricingSnapshot.DiscountApplied.DiscountType
		promoDiscountValue = intent.PricingSnapshot.DiscountApplied.DiscountValue
	}

	subtotal := intent.TotalAmount + discountAmount

	loungeTotal := 0.0
	loungeTransportTotal := 0.0
	preOrderTotal := 0.0

	if intent.GetPreTripLoungeIntent() != nil {
		loungeTotal += intent.GetPreTripLoungeIntent().BasePrice
		preOrderTotal += intent.GetPreTripLoungeIntent().PreOrderTotal
	}
	if intent.GetTransitLoungeIntent() != nil {
		loungeTotal += intent.GetTransitLoungeIntent().BasePrice
		preOrderTotal += intent.GetTransitLoungeIntent().PreOrderTotal
	}
	if intent.GetPostTripLoungeIntent() != nil {
		loungeTotal += intent.GetPostTripLoungeIntent().BasePrice
		preOrderTotal += intent.GetPostTripLoungeIntent().PreOrderTotal
	}

	for _, tr := range intent.GetTransportIntents() {
		loungeTransportTotal += tr.TransportPrice
	}

	now := time.Now()
	// Build master booking
	masterBooking := &models.MasterBooking{
		UserID:             intent.UserID.String(),
		BookingType:        bookingType,
		BookingIntentID:    intent.ID.String(),
		Subtotal:           subtotal,
		DiscountAmount:     discountAmount,
		TotalAmount:        intent.TotalAmount,
		PromoCode:          promoCode,
		PromoDiscountType:  promoDiscountType,
		PromoDiscountValue: promoDiscountValue,
		PaymentStatus:      models.MasterPaymentPaid, // Paid via intent
		PaymentGateway:     paymentGateway,
		PaymentReference:   paymentReference,
		PaymentMethod:      paymentGateway, // Fallback mapping
		PaidAt:             &now,
		BookingStatus:      models.MasterBookingConfirmed,
		PassengerName:      busIntent.PassengerName,
		PassengerPhone:     busIntent.PassengerPhone,
		PassengerEmail:     busIntent.PassengerEmail,
		BookingSource:      models.BookingSourceApp,
		SearchFromLounge:   busIntent.SearchFromLounge,
		SearchToLounge:     busIntent.SearchToLounge,
	}

	// Prepare multiple bus bookings if a return trip exists
	var busBookings []*models.BusBooking
	var allSeats [][]models.BusBookingSeat

	departureFare := intent.PricingSnapshot.BusFare
	if intent.PricingSnapshot.ReturnBusFare > 0 {
		departureFare = intent.PricingSnapshot.BusFare - intent.PricingSnapshot.ReturnBusFare
	}

	// Generate bookings for a payload (either forward or return)
	processPayload := func(payload *models.BusIntentPayload, payloadFare float64, isReturn bool) {
		if len(payload.Legs) > 0 {
			// Calculate total raw price for scaling
			var rawTotal float64
			for _, leg := range payload.Legs {
				for _, s := range leg.Seats {
					rawTotal += s.SeatPrice
				}
			}

			for _, leg := range payload.Legs {
				var legRawPrice float64
				for _, s := range leg.Seats {
					legRawPrice += s.SeatPrice
				}

				scaledFare := payloadFare
				if rawTotal > 0 {
					scaledFare = (legRawPrice / rawTotal) * payloadFare
				}
				if promoDiscountValue > 0 {
					scaledFare = scaledFare * (1.0 - (promoDiscountValue / 100.0))
				}

				book := &models.BusBooking{
					ScheduledTripID: leg.ScheduledTripID,
					BoardingStopID:  leg.BoardingStopID,
					AlightingStopID: leg.AlightingStopID,
					NumberOfSeats:   len(leg.Seats),
					FarePerSeat:     0,
					TotalFare:       scaledFare,
					Status:          models.BusBookingConfirmed,
					IsReturn:        isReturn,
				}
				if len(leg.Seats) > 0 {
					book.FarePerSeat = scaledFare / float64(len(leg.Seats))
				}
				if payload.SpecialRequests != nil {
					book.SpecialRequests = payload.SpecialRequests
				}

				legSeats := make([]models.BusBookingSeat, len(leg.Seats))
				for i, intentSeat := range leg.Seats {
					tripSeatID := intentSeat.TripSeatID // Capture by value

					pName := intentSeat.PassengerName
					if pName == "" {
						pName = payload.PassengerName
					}
					var pPhone *string
					if intentSeat.PassengerPhone == nil || *intentSeat.PassengerPhone == "" {
						phoneVal := payload.PassengerPhone
						pPhone = &phoneVal
					} else {
						pPhone = intentSeat.PassengerPhone
					}

					legSeats[i] = models.BusBookingSeat{
						TripSeatID:         &tripSeatID,
						PassengerName:      pName,
						PassengerPhone:     pPhone,
						PassengerGender:    intentSeat.PassengerGender,
						IsPrimaryPassenger: intentSeat.IsPrimary,
						Status:             models.SeatBookingBooked,
						SeatNumber:         intentSeat.SeatNumber,
						SeatType:           intentSeat.SeatType,
						SeatPrice:          intentSeat.SeatPrice,
					}
				}
				busBookings = append(busBookings, book)
				allSeats = append(allSeats, legSeats)
			}
		} else {
			book := &models.BusBooking{
				ScheduledTripID: payload.ScheduledTripID,
				BoardingStopID:  payload.BoardingStopID,
				AlightingStopID: payload.AlightingStopID,
				NumberOfSeats:   len(payload.Seats),
				FarePerSeat:     0,
				TotalFare:       payloadFare,
				Status:          models.BusBookingConfirmed,
				IsReturn:        isReturn,
			}
			if len(payload.Seats) > 0 {
				book.FarePerSeat = payloadFare / float64(len(payload.Seats))
			}
			if payload.SpecialRequests != nil {
				book.SpecialRequests = payload.SpecialRequests
			}

			legSeats := make([]models.BusBookingSeat, len(payload.Seats))
			for i, intentSeat := range payload.Seats {
				tripSeatID := intentSeat.TripSeatID // Capture by value

				pName := intentSeat.PassengerName
				if pName == "" {
					pName = payload.PassengerName
				}
				var pPhone *string
				if intentSeat.PassengerPhone == nil || *intentSeat.PassengerPhone == "" {
					phoneVal := payload.PassengerPhone
					pPhone = &phoneVal
				} else {
					pPhone = intentSeat.PassengerPhone
				}

				legSeats[i] = models.BusBookingSeat{
					TripSeatID:         &tripSeatID,
					PassengerName:      pName,
					PassengerPhone:     pPhone,
					PassengerGender:    intentSeat.PassengerGender,
					IsPrimaryPassenger: intentSeat.IsPrimary,
					Status:             models.SeatBookingBooked,
					SeatNumber:         intentSeat.SeatNumber,
					SeatType:           intentSeat.SeatType,
					SeatPrice:          intentSeat.SeatPrice,
				}
			}
			busBookings = append(busBookings, book)
			allSeats = append(allSeats, legSeats)
		}
	}

	// 1. Departure Bus Bookings
	processPayload(busIntent, departureFare, false)

	// 2. Return Bus Bookings (if any)
	if busIntent.ReturnTrip != nil {
		processPayload(busIntent.ReturnTrip, intent.PricingSnapshot.ReturnBusFare, true)
	}

	// Create booking
	response, err := s.appBookingRepo.CreateBooking(masterBooking, busBookings, allSeats, s.tripSeatRepo)
	if err != nil {
		return nil, "", nil, err
	}

	// Clear seat holds (they are now booked)
	s.intentRepo.ReleaseSeatHoldsForIntent(intent.ID)

	// Parse master booking ID
	masterID, _ := uuid.Parse(response.Booking.ID)

	return response.BusBooking, response.Booking.BookingReference, &masterID, nil
}

// createLoungeBookingFromIntent creates a lounge booking from intent data
func (s *BookingOrchestratorService) createLoungeBookingFromIntent(
	intent *models.BookingIntent,
	loungeIntent *models.LoungeIntentPayload,
	bookingType string,
	masterBookingID *uuid.UUID,
	busBookingID *uuid.UUID,
) (*models.LoungeBooking, error) {
	// Validate guests array
	if len(loungeIntent.Guests) == 0 {
		return nil, fmt.Errorf("lounge intent has no guests")
	}

	loungeID, err := uuid.Parse(loungeIntent.LoungeID)
	if err != nil {
		return nil, fmt.Errorf("invalid lounge ID: %w", err)
	}

	// Parse scheduled arrival from intent date/time
	scheduledArrival := time.Now().Add(time.Hour) // Default fallback

	if loungeIntent.Date != "" && loungeIntent.CheckInTime != "" {
		// Try to clean date in case it's an ISO string, we just want the first 10 chars for 2006-01-02
		dateStr := loungeIntent.Date
		if len(dateStr) >= 10 {
			dateStr = dateStr[:10]
		}

		timeStr := dateStr + " " + loungeIntent.CheckInTime

		formats := []string{
			"2006-01-02 15:04",
			"2006-01-02 15:04:05",
			"2006-01-02 03:04 PM",
			time.RFC3339,
		}

		for _, layout := range formats {
			if pt, err := time.ParseInLocation(layout, timeStr, time.Local); err == nil {
				scheduledArrival = pt
				break
			}
		}
	}

	// Build lounge booking
	booking := &models.LoungeBooking{
		UserID:           intent.UserID,
		LoungeID:         loungeID,
		MasterBookingID:  masterBookingID,
		BusBookingID:     busBookingID,
		ScheduledArrival: scheduledArrival,
		NumberOfGuests:   loungeIntent.GuestCount,
		PricingType:      loungeIntent.PricingType,
		PricePerGuest:    fmt.Sprintf("%.2f", loungeIntent.PricePerGuest),
		BasePrice:        fmt.Sprintf("%.2f", loungeIntent.BasePrice),
		PreOrderTotal:    fmt.Sprintf("%.2f", loungeIntent.PreOrderTotal),
		DiscountAmount:   "0.00", // Default to zero discount
		TotalAmount:      fmt.Sprintf("%.2f", loungeIntent.TotalPrice),
		LoungeName:       loungeIntent.LoungeName,
		PrimaryGuestName: loungeIntent.Guests[0].GuestName,
	}

	if loungeIntent.Guests[0].GuestPhone != nil {
		booking.PrimaryGuestPhone = *loungeIntent.Guests[0].GuestPhone
	}

	// Set booking type
	switch bookingType {
	case "pre_trip", "return_pre_trip":
		booking.BookingType = models.LoungeBookingPreTrip
	case "post_trip", "return_post_trip":
		booking.BookingType = models.LoungeBookingPostTrip
	case "transit":
		booking.BookingType = models.LoungeBookingTransit
	default:
		booking.BookingType = models.LoungeBookingStandalone
	}

	// Build guests
	guests := make([]models.LoungeBookingGuest, len(loungeIntent.Guests))
	for i, g := range loungeIntent.Guests {
		guests[i] = models.LoungeBookingGuest{
			GuestName:      g.GuestName,
			IsPrimaryGuest: g.IsPrimary,
		}
	}

	// Build pre-orders
	preOrders := make([]models.LoungeBookingPreOrder, len(loungeIntent.PreOrders))
	for i, po := range loungeIntent.PreOrders {
		productID, _ := uuid.Parse(po.ProductID)
		preOrders[i] = models.LoungeBookingPreOrder{
			ProductID:   productID,
			ProductName: po.ProductName,
			ProductType: po.ProductType,
			Quantity:    po.Quantity,
			UnitPrice:   fmt.Sprintf("%.2f", po.UnitPrice),
			TotalPrice:  fmt.Sprintf("%.2f", po.TotalPrice),
		}
	}

	// Create booking
	return s.loungeBookingRepo.CreateLoungeBooking(booking, guests, preOrders)
}

// createTransportBookingFromIntent creates a transport booking from lounge intent data
func (s *BookingOrchestratorService) createTransportBookingFromIntent(
	intent *models.BookingIntent,
	loungeIntent *models.LoungeIntentPayload,
	masterBookingID *uuid.UUID,
	loungeTransportType string,
) error {
	if loungeIntent.TransportType == nil || *loungeIntent.TransportType == "" {
		return nil // No transport requested
	}

	var transportPrice float64
	if loungeIntent.TransportCost != nil && *loungeIntent.TransportCost != "" {
		fmt.Sscanf(*loungeIntent.TransportCost, "%f", &transportPrice)
	}

	if transportPrice <= 0 {
		return nil // Invalid or zero price
	}

	var transportDate, transportTime time.Time
	if loungeIntent.TransportTime != nil && *loungeIntent.TransportTime != "" {
		// Attempt to parse ISO8601 from flutter
		parsedTime, err := time.Parse(time.RFC3339, *loungeIntent.TransportTime)
		if err == nil {
			transportDate = parsedTime
			transportTime = parsedTime
		} else {
			// Fallback if it's not full ISO8601, but flutter's 'yyyy-MM-dd HH:mm'
			parsedTime, err = time.ParseInLocation("2006-01-02 15:04", *loungeIntent.TransportTime, time.Local)
			if err == nil {
				transportDate = parsedTime
				transportTime = parsedTime
			} else {
				s.logger.WithError(err).Warn("Failed to parse transport time")
				transportDate = time.Now()
				transportTime = time.Now()
			}
		}
	} else {
		transportDate = time.Now()
		transportTime = time.Now()
	}

	var masterBookingIDStr *string
	if masterBookingID != nil {
		idStr := masterBookingID.String()
		masterBookingIDStr = &idStr
	}

	var loungeID *string
	if loungeIntent.LoungeID != "" {
		loungeID = &loungeIntent.LoungeID
	}

	transportBooking := &models.TransportBooking{
		BookingID:           masterBookingIDStr,
		UserID:              intent.UserID.String(),
		LoungeID:            loungeID,
		PickupLocationID:    loungeIntent.TransportPickupLocationID,
		VehicleType:         *loungeIntent.TransportType,
		VehicleQuantity:     1, // Default to 1
		TransportPrice:      transportPrice,
		TransportDate:       transportDate,
		TransportTime:       transportTime,
		Status:              models.TransportBookingPending,
		PaymentStatus:       models.TransportPaymentPaid,
		LoungeTransportType: &loungeTransportType,
	}

	err := s.transportBookingRepo.CreateTransportBooking(transportBooking)
	if err != nil {
		s.logger.WithError(err).Error("Failed to create transport booking")
		return err
	}

	// Trigger OneSignal Push Notification
	go func(uid string) {
		// Supabase Storage public URLs for notification assets
		bigPictureURL := "https://pttatcukzpceljcrwehk.supabase.co/storage/v1/object/public/app-assets/notification/notification_big_picture.png"
		busIconURL := "https://pttatcukzpceljcrwehk.supabase.co/storage/v1/object/public/app-assets/notification/only_bus_icon.png"

		payload := map[string]interface{}{
			"app_id":                    "953f9d46-26ca-4f7d-8690-c3cefd7c583f",
			"include_external_user_ids": []string{uid},
			"target_channel":            "push",
			"headings":                  map[string]string{"en": "Transport Booking Pending"},
			"contents":                  map[string]string{"en": "Your transport booking has been requested and is pending"},
			// Android notification icons & image
			"small_icon":  "ic_stat_onesignal_default", // Uses the Android drawable resource
			"large_icon":  busIconURL,                  // Bus icon shown in notification tray
			"big_picture": bigPictureURL,               // 1024x512 image shown when notification is expanded
			// iOS rich notification image
			"ios_attachments": map[string]string{"image": bigPictureURL},
		}

		jsonData, err := json.Marshal(payload)
		if err != nil {
			s.logger.WithError(err).Error("Failed to marshal OneSignal payload")
			return
		}

		req, err := http.NewRequest("POST", "https://onesignal.com/api/v1/notifications", bytes.NewBuffer(jsonData))
		if err != nil {
			s.logger.WithError(err).Error("Failed to create OneSignal request")
			return
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		restApiKey := os.Getenv("ONESIGNAL_REST_API_KEY")
		if restApiKey != "" {
			req.Header.Set("Authorization", "Basic "+restApiKey)
		}

		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			s.logger.WithError(err).Error("Failed to send OneSignal push")
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode >= 300 {
			s.logger.Errorf("OneSignal API returned status: %d", resp.StatusCode)
		} else {
			s.logger.Info("OneSignal push notification sent successfully")
		}
	}(intent.UserID.String())

	return nil
}

// ============================================================================
// GET INTENT STATUS
// ============================================================================

// GetIntentStatus returns the current status of an intent
func (s *BookingOrchestratorService) GetIntentStatus(
	intentID uuid.UUID,
	userID uuid.UUID,
) (*models.GetIntentStatusResponse, error) {
	intent, err := s.intentRepo.GetIntentByID(intentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get intent: %w", err)
	}
	if intent == nil {
		return nil, fmt.Errorf("intent not found")
	}

	// Verify ownership
	if intent.UserID != userID {
		return nil, fmt.Errorf("unauthorized")
	}

	response := &models.GetIntentStatusResponse{
		IntentID: intent.ID,
		Status:   intent.Status,
		PriceBreakdown: models.PriceBreakdown{
			BusFare:              intent.PricingSnapshot.BusFare,
			ReturnBusFare:        intent.PricingSnapshot.ReturnBusFare,
			PreLoungeFare:        intent.PricingSnapshot.PreLoungeFare,
			TransitLoungeFare:    intent.PricingSnapshot.TransitLoungeFare,
			PostLoungeFare:       intent.PricingSnapshot.PostLoungeFare,
			ReturnPreLoungeFare:  intent.PricingSnapshot.ReturnPreLoungeFare,
			ReturnPostLoungeFare: intent.PricingSnapshot.ReturnPostLoungeFare,
			BusAssistanceFare:    intent.PricingSnapshot.BusAssistanceFare,
			Total:                intent.TotalAmount,
			Currency:             intent.Currency,
			DiscountApplied:      intent.PricingSnapshot.DiscountApplied,
		},
		ExpiresAt: intent.ExpiresAt,
		IsExpired: intent.IsExpired(),
	}

	// Include bookings if confirmed
	if intent.Status == models.IntentStatusConfirmed {
		response.Bookings = s.buildConfirmResponse(intent)
	}

	return response, nil
}

// ============================================================================
// GET INTENT BY PAYMENT UID (for webhook processing)
// ============================================================================

// GetIntentByPaymentUID retrieves an intent by its PAYable payment UID
func (s *BookingOrchestratorService) GetIntentByPaymentUID(uid string) (*models.BookingIntent, error) {
	return s.intentRepo.GetIntentByPaymentUID(uid)
}

// (duplicate method removed)

// GetIntentByID retrieves an intent by its UUID
func (s *BookingOrchestratorService) GetIntentByID(intentID uuid.UUID) (*models.BookingIntent, error) {
	return s.intentRepo.GetIntentByID(intentID)
}

// ============================================================================
// ADD LOUNGE TO EXISTING INTENT
// ============================================================================

// AddLoungeToIntentRequest represents a request to add lounge(s) to an existing intent
type AddLoungeToIntentRequest struct {
	IntentID       uuid.UUID                   `json:"intent_id"`
	PreTripLounge  *models.LoungeIntentPayload `json:"pre_trip_lounge,omitempty"`
	PostTripLounge *models.LoungeIntentPayload `json:"post_trip_lounge,omitempty"`
}

// AddLoungeToIntent adds pre-trip and/or post-trip lounge to an existing bus intent
// This keeps the seat hold active and extends the expiration time
func (s *BookingOrchestratorService) AddLoungeToIntent(
	intentID uuid.UUID,
	userID uuid.UUID,
	preTripLounge *models.LoungeIntentPayload,
	transitLounge *models.LoungeIntentPayload,
	postTripLounge *models.LoungeIntentPayload,
	returnPreTripLounge *models.LoungeIntentPayload,
	returnPostTripLounge *models.LoungeIntentPayload,
) (*models.BookingIntentResponse, error) {
	// 1. Get and validate intent
	intent, err := s.intentRepo.GetIntentByID(intentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get intent: %w", err)
	}
	if intent == nil {
		return nil, fmt.Errorf("intent not found")
	}

	// Verify ownership
	if intent.UserID != userID {
		return nil, fmt.Errorf("unauthorized")
	}

	// Check status - can only add lounges to held intents
	if intent.Status != models.IntentStatusHeld {
		return nil, fmt.Errorf("can only add lounges to held intents, current status: %s", intent.Status)
	}

	// Check if expired
	if time.Now().After(intent.ExpiresAt) {
		s.intentRepo.UpdateIntentExpired(intent.ID)
		return nil, fmt.Errorf("intent has expired")
	}

	// Helper function to calculate checkout time from pricing type
	calculateCheckoutTime := func(checkInTime string, pricingType string) string {
		// Parse check-in time
		t, err := time.Parse("15:04", checkInTime)
		if err != nil {
			return checkInTime // Fallback to same time
		}

		// Add hours based on pricing type
		var duration time.Duration
		switch pricingType {
		case "1_hour":
			duration = 1 * time.Hour
		case "2_hours":
			duration = 2 * time.Hour
		case "3_hours":
			duration = 3 * time.Hour
		case "until_bus":
			duration = 2 * time.Hour // Default for until_bus
		default:
			duration = 2 * time.Hour
		}

		checkout := t.Add(duration)
		return checkout.Format("15:04")
	}

	// Helper to parse lounge date
	parseLoungeDate := func(dateStr string) time.Time {
		parsed, err := time.Parse("2006-01-02", dateStr)
		if err != nil {
			return time.Now()
		}
		return parsed
	}

	// 2. Price every lounge on the server, as CreateIntent does: the lounge must
	// be approved and open, pre-orders must be its own products, and the app's
	// prices are replaced with the lounge's. All lounges are checked before
	// anything is held, so a refused lounge leaves no capacity hold behind.
	for _, l := range []struct {
		payload **models.LoungeIntentPayload
		label   string
	}{
		{&preTripLounge, "pre_trip"},
		{&transitLounge, "transit"},
		{&postTripLounge, "post_trip"},
		{&returnPreTripLounge, "return_pre_trip"},
		{&returnPostTripLounge, "return_post_trip"},
	} {
		priced, priceErr := s.priceAddedLounge(*l.payload, intent.ID, l.label)
		if priceErr != nil {
			return nil, priceErr
		}
		*l.payload = priced
	}

	// 3. Hold capacity and take the fares calculated above
	var preLoungeFare, transitLoungeFare, postLoungeFare, returnPreLoungeFare, returnPostLoungeFare float64

	if preTripLounge != nil {
		loungeID, _ := uuid.Parse(preTripLounge.LoungeID)
		preLoungeFare = preTripLounge.TotalPrice
		// Create lounge capacity hold using actual lounge date/time
		expiresAt := time.Now().Add(s.config.IntentTTL)

		loungeDate := parseLoungeDate(preTripLounge.Date)
		checkInTime := preTripLounge.CheckInTime
		if checkInTime == "" {
			checkInTime = "09:00" // Default fallback
		}
		checkOutTime := calculateCheckoutTime(checkInTime, preTripLounge.PricingType)

		hold := &models.LoungeCapacityHold{
			ID:            uuid.New(),
			LoungeID:      loungeID,
			IntentID:      intent.ID,
			Date:          loungeDate,
			TimeSlotStart: checkInTime,
			TimeSlotEnd:   checkOutTime,
			GuestsCount:   preTripLounge.GuestCount,
			HeldUntil:     expiresAt,
			Status:        "held",
			CreatedAt:     time.Now(),
		}
		if err := s.intentRepo.CreateLoungeCapacityHold(hold); err != nil {
			s.logger.WithError(err).Warn("Failed to create pre-trip lounge hold")
		}
	}

	if transitLounge != nil {
		loungeID, _ := uuid.Parse(transitLounge.LoungeID)
		transitLoungeFare = transitLounge.TotalPrice
		// Create lounge capacity hold using actual lounge date/time
		expiresAt := time.Now().Add(s.config.IntentTTL)

		loungeDate := parseLoungeDate(transitLounge.Date)
		checkInTime := transitLounge.CheckInTime
		if checkInTime == "" {
			checkInTime = "09:00" // Default fallback
		}
		checkOutTime := calculateCheckoutTime(checkInTime, transitLounge.PricingType)

		hold := &models.LoungeCapacityHold{
			ID:            uuid.New(),
			LoungeID:      loungeID,
			IntentID:      intent.ID,
			Date:          loungeDate,
			TimeSlotStart: checkInTime,
			TimeSlotEnd:   checkOutTime,
			GuestsCount:   transitLounge.GuestCount,
			HeldUntil:     expiresAt,
			Status:        "held",
			CreatedAt:     time.Now(),
		}
		if err := s.intentRepo.CreateLoungeCapacityHold(hold); err != nil {
			s.logger.WithError(err).Warn("Failed to create transit lounge hold")
		}
	}

	if postTripLounge != nil {
		loungeID, _ := uuid.Parse(postTripLounge.LoungeID)
		postLoungeFare = postTripLounge.TotalPrice
		// Create lounge capacity hold using actual lounge date/time
		expiresAt := time.Now().Add(s.config.IntentTTL)

		loungeDate := parseLoungeDate(postTripLounge.Date)
		checkInTime := postTripLounge.CheckInTime
		if checkInTime == "" {
			checkInTime = "09:00" // Default fallback
		}
		checkOutTime := calculateCheckoutTime(checkInTime, postTripLounge.PricingType)

		hold := &models.LoungeCapacityHold{
			ID:            uuid.New(),
			LoungeID:      loungeID,
			IntentID:      intent.ID,
			Date:          loungeDate,
			TimeSlotStart: checkInTime,
			TimeSlotEnd:   checkOutTime,
			GuestsCount:   postTripLounge.GuestCount,
			HeldUntil:     expiresAt,
			Status:        "held",
			CreatedAt:     time.Now(),
		}
		if err := s.intentRepo.CreateLoungeCapacityHold(hold); err != nil {
			s.logger.WithError(err).Warn("Failed to create post-trip lounge hold")
		}
	}

	if returnPreTripLounge != nil {
		loungeID, _ := uuid.Parse(returnPreTripLounge.LoungeID)
		returnPreLoungeFare = returnPreTripLounge.TotalPrice
		expiresAt := time.Now().Add(s.config.IntentTTL)

		loungeDate := parseLoungeDate(returnPreTripLounge.Date)
		checkInTime := returnPreTripLounge.CheckInTime
		if checkInTime == "" {
			checkInTime = "09:00"
		}
		checkOutTime := calculateCheckoutTime(checkInTime, returnPreTripLounge.PricingType)

		hold := &models.LoungeCapacityHold{
			ID:            uuid.New(),
			LoungeID:      loungeID,
			IntentID:      intent.ID,
			Date:          loungeDate,
			TimeSlotStart: checkInTime,
			TimeSlotEnd:   checkOutTime,
			GuestsCount:   returnPreTripLounge.GuestCount,
			HeldUntil:     expiresAt,
			Status:        "held",
			CreatedAt:     time.Now(),
		}
		if err := s.intentRepo.CreateLoungeCapacityHold(hold); err != nil {
			s.logger.WithError(err).Warn("Failed to create return pre-trip lounge hold")
		}
	}

	if returnPostTripLounge != nil {
		loungeID, _ := uuid.Parse(returnPostTripLounge.LoungeID)
		returnPostLoungeFare = returnPostTripLounge.TotalPrice
		expiresAt := time.Now().Add(s.config.IntentTTL)

		loungeDate := parseLoungeDate(returnPostTripLounge.Date)
		checkInTime := returnPostTripLounge.CheckInTime
		if checkInTime == "" {
			checkInTime = "09:00"
		}
		checkOutTime := calculateCheckoutTime(checkInTime, returnPostTripLounge.PricingType)

		hold := &models.LoungeCapacityHold{
			ID:            uuid.New(),
			LoungeID:      loungeID,
			IntentID:      intent.ID,
			Date:          loungeDate,
			TimeSlotStart: checkInTime,
			TimeSlotEnd:   checkOutTime,
			GuestsCount:   returnPostTripLounge.GuestCount,
			HeldUntil:     expiresAt,
			Status:        "held",
			CreatedAt:     time.Now(),
		}
		if err := s.intentRepo.CreateLoungeCapacityHold(hold); err != nil {
			s.logger.WithError(err).Warn("Failed to create return post-trip lounge hold")
		}
	}

	// Calculate missing fares from previous state to not override them with 0
	if preLoungeFare == 0 {
		preLoungeFare = intent.PricingSnapshot.PreLoungeFare
	}
	if transitLoungeFare == 0 {
		transitLoungeFare = intent.PricingSnapshot.TransitLoungeFare
	}
	if postLoungeFare == 0 {
		postLoungeFare = intent.PricingSnapshot.PostLoungeFare
	}
	if returnPreLoungeFare == 0 {
		returnPreLoungeFare = intent.PricingSnapshot.ReturnPreLoungeFare
	}
	if returnPostLoungeFare == 0 {
		returnPostLoungeFare = intent.PricingSnapshot.ReturnPostLoungeFare
	}

	// 4. Update intent with lounge data
	newExpiresAt := time.Now().Add(s.config.IntentTTL) // Extend the hold timer

	// Prepare updated pricing snapshot. It is copied from the intent, so lines
	// this call doesn't change (bus fare, discount, bus assistance) are kept.
	updatedSnapshot := intent.PricingSnapshot
	updatedSnapshot.PreLoungeFare = preLoungeFare
	updatedSnapshot.TransitLoungeFare = transitLoungeFare
	updatedSnapshot.PostLoungeFare = postLoungeFare
	updatedSnapshot.ReturnPreLoungeFare = returnPreLoungeFare
	updatedSnapshot.ReturnPostLoungeFare = returnPostLoungeFare
	newTotal := updatedSnapshot.RecalculateTotal()
	updatedSnapshot.Total = newTotal
	updatedSnapshot.CalculatedAt = time.Now()

	s.logger.WithFields(logrus.Fields{
		"intent_id":              intent.ID,
		"has_pre_lounge":         preTripLounge != nil,
		"has_transit_lounge":     transitLounge != nil,
		"has_post_lounge":        postTripLounge != nil,
		"has_return_pre_lounge":  returnPreTripLounge != nil,
		"has_return_post_lounge": returnPostTripLounge != nil,
		"new_total":              newTotal,
	}).Info("AddLoungeToIntent: Saving lounge data to intent")

	// Prepare new legs
	var newLegs []models.BookingIntentLeg
	maxSeq := 1
	for _, leg := range intent.Legs {
		if leg.SequenceOrder >= maxSeq {
			maxSeq = leg.SequenceOrder + 1
		}
	}

	if preTripLounge != nil {
		loungeJson, _ := json.Marshal(preTripLounge)
		newLegs = append(newLegs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeLoungePreOutbound,
			LegIntent:       loungeJson,
			Fare:            preTripLounge.TotalPrice,
			SequenceOrder:   maxSeq,
			CreatedAt:       time.Now(),
		})
		maxSeq++
	}

	if transitLounge != nil {
		loungeJson, _ := json.Marshal(transitLounge)
		newLegs = append(newLegs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeTransitLounge,
			LegIntent:       loungeJson,
			Fare:            transitLounge.TotalPrice,
			SequenceOrder:   maxSeq,
			CreatedAt:       time.Now(),
		})
		maxSeq++
	}

	if postTripLounge != nil {
		loungeJson, _ := json.Marshal(postTripLounge)
		newLegs = append(newLegs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeLoungePostOutbound,
			LegIntent:       loungeJson,
			Fare:            postTripLounge.TotalPrice,
			SequenceOrder:   maxSeq,
			CreatedAt:       time.Now(),
		})
		maxSeq++
	}

	if returnPreTripLounge != nil {
		loungeJson, _ := json.Marshal(returnPreTripLounge)
		newLegs = append(newLegs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeLoungePreReturn,
			LegIntent:       loungeJson,
			Fare:            returnPreTripLounge.TotalPrice,
			SequenceOrder:   maxSeq,
			CreatedAt:       time.Now(),
		})
		maxSeq++
	}

	if returnPostTripLounge != nil {
		loungeJson, _ := json.Marshal(returnPostTripLounge)
		newLegs = append(newLegs, models.BookingIntentLeg{
			ID:              uuid.New(),
			BookingIntentID: intent.ID,
			LegType:         models.LegTypeLoungePostReturn,
			LegIntent:       loungeJson,
			Fare:            returnPostTripLounge.TotalPrice,
			SequenceOrder:   maxSeq,
			CreatedAt:       time.Now(),
		})
		maxSeq++
	}

	// Persist the changes to the database
	err = s.intentRepo.UpdateIntentPricingAndLegs(intent.ID, newTotal, updatedSnapshot, newExpiresAt, newLegs)
	if err != nil {
		return nil, fmt.Errorf("failed to update intent with lounges: %w", err)
	}

	// Also update the loaded intent so the response is correct
	intent.TotalAmount = newTotal
	intent.PricingSnapshot = updatedSnapshot
	intent.ExpiresAt = newExpiresAt
	intent.Legs = append(intent.Legs, newLegs...)

	s.logger.WithField("intent_id", intent.ID).Info("AddLoungeToIntent: Lounge data saved successfully")

	// 5. Extend seat holds to match new expiration
	if err := s.intentRepo.ExtendSeatHolds(intent.ID, newExpiresAt); err != nil {
		s.logger.WithError(err).Warn("Failed to extend seat holds")
	}

	// 6. Fetch updated intent and verify lounge data was saved
	updatedIntent, err := s.intentRepo.GetIntentByID(intent.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get updated intent: %w", err)
	}

	// Log verification of saved data
	verifyFields := logrus.Fields{
		"intent_id":                 updatedIntent.ID,
		"intent_type":               updatedIntent.IntentType,
		"has_pre_lounge_intent":     updatedIntent.GetPreTripLoungeIntent() != nil,
		"has_transit_lounge_intent": updatedIntent.GetTransitLoungeIntent() != nil,
		"has_post_lounge_intent":    updatedIntent.GetPostTripLoungeIntent() != nil,
		"pre_lounge_fare":           updatedIntent.PricingSnapshot.PreLoungeFare,
		"transit_lounge_fare":       updatedIntent.PricingSnapshot.TransitLoungeFare,
		"post_lounge_fare":          updatedIntent.PricingSnapshot.PostLoungeFare,
		"total_amount":              updatedIntent.TotalAmount,
	}
	// Add lounge IDs if present for confirmation
	if updatedIntent.GetPreTripLoungeIntent() != nil {
		verifyFields["pre_lounge_id"] = updatedIntent.GetPreTripLoungeIntent().LoungeID
		verifyFields["pre_lounge_name"] = updatedIntent.GetPreTripLoungeIntent().LoungeName
	}
	if updatedIntent.GetPostTripLoungeIntent() != nil {
		verifyFields["post_lounge_id"] = updatedIntent.GetPostTripLoungeIntent().LoungeID
	}
	s.logger.WithFields(verifyFields).Info("AddLoungeToIntent: Verified saved intent data")

	return s.buildIntentResponse(updatedIntent), nil
}

// ============================================================================
// CANCEL INTENT
// ============================================================================

// CancelIntent cancels a booking intent and releases all holds
func (s *BookingOrchestratorService) CancelIntent(intentID uuid.UUID, userID uuid.UUID) error {
	intent, err := s.intentRepo.GetIntentByID(intentID)
	if err != nil {
		return fmt.Errorf("failed to get intent: %w", err)
	}
	if intent == nil {
		return fmt.Errorf("intent not found")
	}

	// Verify ownership
	if intent.UserID != userID {
		return fmt.Errorf("unauthorized")
	}

	// Check if can cancel
	if intent.Status == models.IntentStatusConfirmed {
		return fmt.Errorf("cannot cancel confirmed intent, use booking cancellation instead")
	}
	if intent.Status == models.IntentStatusExpired || intent.Status == models.IntentStatusCancelled {
		return nil // Already cancelled/expired
	}

	// Release all holds
	s.rollbackHolds(intentID)

	// Mark as cancelled
	return s.intentRepo.UpdateIntentCancelled(intentID)
}

// ============================================================================
// HELPER METHODS
// ============================================================================

func (s *BookingOrchestratorService) rollbackHolds(intentID uuid.UUID) {
	if err := s.intentRepo.ReleaseSeatHoldsForIntent(intentID); err != nil {
		s.logger.WithError(err).WithField("intent_id", intentID).Error("Failed to release seat holds")
	}
	if err := s.intentRepo.ReleaseLoungeHoldsForIntent(intentID); err != nil {
		s.logger.WithError(err).WithField("intent_id", intentID).Error("Failed to release lounge holds")
	}
}

func (s *BookingOrchestratorService) buildIntentResponse(intent *models.BookingIntent) *models.BookingIntentResponse {
	ttl := int(time.Until(intent.ExpiresAt).Seconds())
	if ttl < 0 {
		ttl = 0
	}

	return &models.BookingIntentResponse{
		IntentID: intent.ID,
		Status:   string(intent.Status),
		PriceBreakdown: models.PriceBreakdown{
			BusFare:              intent.PricingSnapshot.BusFare,
			ReturnBusFare:        intent.PricingSnapshot.ReturnBusFare,
			PreLoungeFare:        intent.PricingSnapshot.PreLoungeFare,
			TransitLoungeFare:    intent.PricingSnapshot.TransitLoungeFare,
			PostLoungeFare:       intent.PricingSnapshot.PostLoungeFare,
			ReturnPreLoungeFare:  intent.PricingSnapshot.ReturnPreLoungeFare,
			ReturnPostLoungeFare: intent.PricingSnapshot.ReturnPostLoungeFare,
			BusAssistanceFare:    intent.PricingSnapshot.BusAssistanceFare,
			Total:                intent.TotalAmount,
			Currency:             intent.Currency,
			DiscountApplied:      intent.PricingSnapshot.DiscountApplied,
		},
		ExpiresAt:                 intent.ExpiresAt,
		TTLSeconds:                ttl,
		SeatAvailabilityChecked:   intent.GetBusIntent() != nil,
		LoungeAvailabilityChecked: intent.GetPreTripLoungeIntent() != nil || intent.GetTransitLoungeIntent() != nil || intent.GetPostTripLoungeIntent() != nil || intent.GetReturnPreTripLoungeIntent() != nil || intent.GetReturnPostTripLoungeIntent() != nil,
	}
}

func (s *BookingOrchestratorService) buildConfirmResponse(intent *models.BookingIntent) *models.ConfirmBookingResponse {
	response := &models.ConfirmBookingResponse{
		TotalPaid: intent.TotalAmount,
		Currency:  intent.Currency,
	}

	s.logger.WithFields(logrus.Fields{
		"intent_id": intent.ID,
	}).Info("Building confirm response")

	masterBooking, err := s.appBookingRepo.GetBookingByIntentID(intent.ID.String())
	if err == nil && masterBooking != nil {
		response.MasterReference = masterBooking.BookingReference

		// Bus booking (if present)
		if masterBooking.BusBooking != nil {
			busUUID, _ := uuid.Parse(masterBooking.BusBooking.ID)
			qr := masterBooking.BookingReference
			if masterBooking.QRCodeData != nil && *masterBooking.QRCodeData != "" {
				qr = *masterBooking.QRCodeData
			}
			response.BusBooking = &models.ConfirmedBusBooking{
				ID:          busUUID,
				Reference:   masterBooking.BookingReference,
				QRCode:      qr,
				TotalAmount: masterBooking.BusBooking.TotalFare,
				IsReturn:    masterBooking.BusBooking.IsReturn,
			}
		}

		// Lounge bookings
		for _, lb := range masterBooking.LoungeBookings {
			lbTotal, _ := strconv.ParseFloat(lb.TotalAmount, 64)
			var lID *uuid.UUID
			if lb.LoungeID != uuid.Nil {
				lIDCopy := lb.LoungeID
				lID = &lIDCopy
			}

			// Format lightweight QR payload:
			// {"type":"lounge_booking","booking_reference":"BL-...","master_reference":"MB-..."}
			qrPayload := map[string]string{
				"type":              "lounge_booking",
				"booking_reference": lb.BookingReference,
				"master_reference":  masterBooking.BookingReference,
			}
			qrBytes, _ := json.Marshal(qrPayload)
			qrStr := string(qrBytes)

			confirmedLounge := &models.ConfirmedLoungeBooking{
				ID:          lb.ID,
				Reference:   lb.BookingReference,
				QRCode:      &qrStr,
				TotalAmount: lbTotal,
				LoungeID:    lID,
				LoungeName:  lb.LoungeName,
			}

			switch lb.BookingType {
			case models.LoungeBookingPreTrip, models.LoungeBookingStandalone:
				if response.PreLoungeBooking == nil {
					response.PreLoungeBooking = confirmedLounge
				}
			case "transit":
				if response.TransitLoungeBooking == nil {
					response.TransitLoungeBooking = confirmedLounge
				}
			case models.LoungeBookingPostTrip:
				if response.PostLoungeBooking == nil {
					response.PostLoungeBooking = confirmedLounge
				}
			case "return_pre_trip":
				if response.ReturnPreLoungeBooking == nil {
					response.ReturnPreLoungeBooking = confirmedLounge
				}
			case "return_post_trip":
				if response.ReturnPostLoungeBooking == nil {
					response.ReturnPostLoungeBooking = confirmedLounge
				}
			default:
				if response.PreLoungeBooking == nil {
					response.PreLoungeBooking = confirmedLounge
				}
			}
		}
	}

	// Fallback if master reference is still empty: check pre-lounge booking or intent
	if response.MasterReference == "" && response.PreLoungeBooking != nil {
		response.MasterReference = response.PreLoungeBooking.Reference
	}

	return response
}

func (s *BookingOrchestratorService) buildPartialAvailabilityError(
	unavailableSeats []string,
	unavailablePreLounge *models.UnavailableReason,
	unavailablePostLounge *models.UnavailableReason,
) *models.PartialAvailabilityError {
	err := &models.PartialAvailabilityError{
		Message:     "Some items are no longer available",
		Available:   models.AvailabilityStatus{},
		Unavailable: models.UnavailableItems{},
	}

	if len(unavailableSeats) > 0 {
		err.Unavailable.Bus = &models.UnavailableReason{
			Reason:     "seats_taken",
			Details:    fmt.Sprintf("%d seat(s) are no longer available", len(unavailableSeats)),
			TakenSeats: unavailableSeats,
		}
	}

	if unavailablePreLounge != nil {
		err.Unavailable.PreLounge = unavailablePreLounge
	}

	if unavailablePostLounge != nil {
		err.Unavailable.PostLounge = unavailablePostLounge
	}

	return err
}

// GetIntentsByUser retrieves all intents for a user with pagination
func (s *BookingOrchestratorService) GetIntentsByUser(userID uuid.UUID, limit, offset int) ([]*models.BookingIntent, error) {
	return s.intentRepo.GetIntentsByUserID(userID, limit, offset)
}

// AddTransportToBooking creates a transport booking and handles its payment initiation
// Returns a map with payment redirect data or direct success message
func (s *BookingOrchestratorService) AddTransportToBooking(
	userID string,
	masterBookingID *string,
	loungeBookingID *string,
	req *models.AddTransportRequest,
) (map[string]interface{}, error) {
	s.logger.WithFields(logrus.Fields{
		"user_id":         userID,
		"master_id":       masterBookingID,
		"lounge_id":       loungeBookingID,
		"payment_method":  req.PaymentMethod,
		"transport_price": req.TransportPrice,
	}).Info("Adding transport to booking")

	// 1. Create the transport booking record
	transportDate, err := time.Parse("2006-01-02", req.TransportDate)
	if err != nil {
		return nil, fmt.Errorf("invalid transport_date format: %v", err)
	}

	timeStr := req.TransportTime
	if strings.Contains(timeStr, "T") {
		parts := strings.Split(timeStr, "T")
		if len(parts) == 2 && len(parts[1]) >= 5 {
			timeStr = parts[1][:5]
		}
	}
	transportTime, err := time.Parse("15:04", timeStr)
	if err != nil {
		return nil, fmt.Errorf("invalid transport_time format: %v", err)
	}

	// Combine date and time
	combinedTime := time.Date(transportDate.Year(), transportDate.Month(), transportDate.Day(),
		transportTime.Hour(), transportTime.Minute(), 0, 0, time.UTC)

	bookingID := uuid.New().String()
	cancellationReason := ""
	refundStatus := ""

	if masterBookingID == nil && req.MasterBookingID != "" {
		masterBookingID = &req.MasterBookingID
	}
	if masterBookingID == nil && loungeBookingID != nil {
		if lUUID, parseErr := uuid.Parse(*loungeBookingID); parseErr == nil {
			if lb, err := s.loungeBookingRepo.GetLoungeBookingByID(lUUID); err == nil && lb != nil && lb.MasterBookingID != nil {
				mID := lb.MasterBookingID.String()
				masterBookingID = &mID
			}
		}
	}

	var targetLoungeID *string
	if req.LoungeID != "" {
		targetLoungeID = &req.LoungeID
	} else if loungeBookingID != nil && *loungeBookingID != "" {
		if lUUID, parseErr := uuid.Parse(*loungeBookingID); parseErr == nil {
			if lb, err := s.loungeBookingRepo.GetLoungeBookingByID(lUUID); err == nil && lb != nil && lb.LoungeID != uuid.Nil {
				pLoungeID := lb.LoungeID.String()
				targetLoungeID = &pLoungeID
			}
		}
		if targetLoungeID == nil {
			targetLoungeID = loungeBookingID
		}
	} else if req.LoungeBookingID != "" {
		if lUUID, parseErr := uuid.Parse(req.LoungeBookingID); parseErr == nil {
			if lb, err := s.loungeBookingRepo.GetLoungeBookingByID(lUUID); err == nil && lb != nil && lb.LoungeID != uuid.Nil {
				pLoungeID := lb.LoungeID.String()
				targetLoungeID = &pLoungeID
			}
		}
		if targetLoungeID == nil {
			targetLoungeID = &req.LoungeBookingID
		}
	}

	// If targetLoungeID is still missing but we have masterBookingID, find the corresponding lounge booking
	if targetLoungeID == nil && masterBookingID != nil {
		if mUUID, parseErr := uuid.Parse(*masterBookingID); parseErr == nil {
			if lbs, err := s.loungeBookingRepo.GetLoungeBookingsByBookingID(mUUID.String()); err == nil {
				targetType := "pre_trip"
				if req.LoungeTransportType != "" {
					targetType = req.LoungeTransportType
				} else if !req.IsPreTrip {
					targetType = "post_trip"
				}
				for _, lb := range lbs {
					if string(lb.BookingType) == targetType || (targetType == "pre_trip" && string(lb.BookingType) == "standalone") {
						pLoungeID := lb.LoungeID.String()
						targetLoungeID = &pLoungeID
						break
					}
				}
			}
		}
	}

	var loungeTransportType *string
	if req.LoungeTransportType != "" {
		loungeTransportType = &req.LoungeTransportType
	} else if req.IsPreTrip {
		pre := "pre_trip"
		loungeTransportType = &pre
	} else {
		post := "post_trip"
		loungeTransportType = &post
	}

	// Generate Invoice ID (max 20 characters for PAYable: TRP- + 12 chars = 16 chars)
	invoiceID := fmt.Sprintf("TRP-%s", bookingID[0:12])

	transportBooking := &models.TransportBooking{
		ID:                       bookingID,
		BookingID:                masterBookingID,
		UserID:                   userID,
		LoungeID:                 targetLoungeID,
		PickupLocationID:         &req.PickupLocationID,
		VehicleType:              req.VehicleType,
		VehicleQuantity:          req.VehicleQuantity,
		TransportPrice:           req.TransportPrice,
		TransportDate:            transportDate,
		TransportTime:            combinedTime,
		EstimatedDurationMinutes: &req.EstimatedDurationMinutes,
		Status:                   models.TransportBookingPending,
		PaymentStatus:            models.TransportPaymentPending,
		BookingReference:         invoiceID,
		PaymentReference:         &invoiceID,
		LoungeTransportType:      loungeTransportType,
		CancellationReason:       &cancellationReason,
		RefundStatus:             &refundStatus,
		RefundAmount:             0,
	}

	// 2. Handle Payment Logic
	if req.PaymentMethod == "wallet" {
		// Quick Wallet Deduction
		wallet, err := s.walletService.GetWalletData(uuid.MustParse(userID))
		if err != nil {
			return nil, fmt.Errorf("failed to fetch wallet: %v", err)
		}

		var balance float64
		var foundBalance bool
		if wMap, ok := wallet["wallet"].(map[string]interface{}); ok {
			if b, ok := wMap["balance"].(float64); ok {
				balance = b
				foundBalance = true
			}
		}
		if !foundBalance {
			if b, ok := wallet["balance"].(float64); ok {
				balance = b
				foundBalance = true
			}
		}

		if foundBalance && balance < req.TransportPrice {
			return nil, fmt.Errorf("insufficient wallet balance")
		}

		err = s.walletService.DeductBalance(
			uuid.MustParse(userID),
			req.TransportPrice,
			bookingID,
			"Transport Addon Payment",
		)
		if err != nil {
			return nil, fmt.Errorf("wallet deduction failed: %v", err)
		}

		transportBooking.Status = models.TransportBookingConfirmed
		transportBooking.PaymentStatus = models.TransportPaymentPaid

		err = s.transportBookingRepo.CreateTransportBooking(transportBooking)
		if err != nil {
			return nil, fmt.Errorf("failed to save transport booking: %v", err)
		}

		return map[string]interface{}{
			"message":      "Transport booked and paid successfully via wallet",
			"transport_id": bookingID,
			"status":       "paid",
		}, nil

	} else if req.PaymentMethod == "card" || req.PaymentMethod == "card_on_delivery" || req.PaymentMethod == "payment_gateway" {
		// Assume PAYable for online payment
		err = s.transportBookingRepo.CreateTransportBooking(transportBooking)
		if err != nil {
			return nil, fmt.Errorf("failed to save transport booking: %v", err)
		}

		// Initiate PAYable Request
		payResp, err := s.payableService.InitiatePayment(&InitiatePaymentParams{
			InvoiceID:        invoiceID,
			Amount:           fmt.Sprintf("%.2f", req.TransportPrice),
			CurrencyCode:     "LKR",
			CustomerName:     req.PassengerName,
			CustomerPhone:    req.PassengerPhone,
			CustomerEmail:    "customer@smarttransit.lk",
			OrderDescription: "Transport Addon",
		})
		if err != nil {
			return nil, fmt.Errorf("failed to initiate payment gateway: %v", err)
		}

		return map[string]interface{}{
			"message":           "Payment initiated",
			"transport_id":      bookingID,
			"status":            "pending",
			"payment_url":       payResp.PaymentPage,
			"payment_reference": invoiceID,
		}, nil
	}

	// Default: Cash or other deferred payments
	transportBooking.Status = models.TransportBookingPending
	// The driver/app handles actual completion of cash payment.

	err = s.transportBookingRepo.CreateTransportBooking(transportBooking)
	if err != nil {
		return nil, fmt.Errorf("failed to save transport booking: %v", err)
	}

	return map[string]interface{}{
		"message":      "Transport booked via cash/default successfully",
		"transport_id": bookingID,
		"status":       "pending",
	}, nil
}

// ConfirmTransportPayment confirms a transport booking payment by transport ID
func (s *BookingOrchestratorService) ConfirmTransportPayment(transportID string, paymentRef string) error {
	return s.transportBookingRepo.ConfirmTransportPayment(transportID, paymentRef)
}

// ConfirmTransportPaymentByRef confirms a transport booking payment by booking_reference
func (s *BookingOrchestratorService) ConfirmTransportPaymentByRef(reference string, paymentRef string) error {
	return s.transportBookingRepo.ConfirmTransportPaymentByRef(reference, paymentRef)
}
