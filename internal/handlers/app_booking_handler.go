package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/middleware"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/smarttransit/sms-auth-backend/pkg/sms"
)

// AppBookingHandler handles passenger app booking operations
type AppBookingHandler struct {
	bookingRepo   *database.AppBookingRepository
	tripRepo      *database.ScheduledTripRepository
	tripSeatRepo  *database.TripSeatRepository
	routeRepo     *database.BusOwnerRouteRepository
	walletService *services.WalletService
	smsGateway    sms.SMSGateway
	logger        *logrus.Logger
	assistance    bookingAssistanceStore // assistance requests in booking details (SCRUM-14)
}

// NewAppBookingHandler creates a new AppBookingHandler
func NewAppBookingHandler(
	bookingRepo *database.AppBookingRepository,
	tripRepo *database.ScheduledTripRepository,
	tripSeatRepo *database.TripSeatRepository,
	routeRepo *database.BusOwnerRouteRepository,
	walletService *services.WalletService,
	smsGateway sms.SMSGateway,
	logger *logrus.Logger,
	assistanceRepo *database.AssistanceRepository,
) *AppBookingHandler {
	h := &AppBookingHandler{
		bookingRepo:   bookingRepo,
		tripRepo:      tripRepo,
		tripSeatRepo:  tripSeatRepo,
		routeRepo:     routeRepo,
		walletService: walletService,
		smsGateway:    smsGateway,
		logger:        logger,
	}
	if assistanceRepo != nil { // a nil pointer in the interface would not compare as nil
		h.assistance = assistanceRepo
	}
	return h
}

// CreateBooking creates a new bus booking
// @Summary Create a new bus booking
// @Description Create a new bus booking with seat selection (passenger app)
// @Tags App Bookings
// @Accept json
// @Produce json
// @Param request body models.CreateAppBookingRequest true "Booking request"
// @Success 201 {object} models.BookingResponse "Booking created successfully"
// @Failure 400 {object} map[string]interface{} "Invalid request"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 409 {object} map[string]interface{} "Seats not available"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings [post]
func (h *AppBookingHandler) CreateBooking(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req models.CreateAppBookingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body", "details": err.Error()})
		return
	}

	if err := req.Validate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Get trip details
	trip, err := h.tripRepo.GetByID(req.ScheduledTripID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Trip not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get trip details"})
		return
	}

	// Check trip is bookable
	if !trip.IsBookable {
		c.JSON(http.StatusBadRequest, gin.H{"error": "This trip is not available for booking"})
		return
	}

	// Check trip is not in the past
	if trip.DepartureDatetime.Before(time.Now()) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Cannot book a trip that has already departed"})
		return
	}

	// Check seat availability
	tripSeatIDs := make([]string, len(req.Seats))
	for i, seat := range req.Seats {
		tripSeatIDs[i] = seat.TripSeatID
	}

	availableSeats, err := h.bookingRepo.CheckSeatAvailability(tripSeatIDs)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}

	if len(availableSeats) != len(req.Seats) {
		c.JSON(http.StatusConflict, gin.H{"error": "Some seats are no longer available"})
		return
	}

	// Build seat price map
	seatPriceMap := make(map[string]float64)
	for _, seat := range availableSeats {
		seatPriceMap[seat.ID] = seat.SeatPrice
	}

	// Get route info
	var routeName string
	if trip.BusOwnerRouteID != nil {
		route, err := h.routeRepo.GetByID(*trip.BusOwnerRouteID)
		if err == nil {
			routeName = route.CustomRouteName
		}
	}
	if routeName == "" {
		routeName = "Unknown Route"
	}

	// Calculate totals
	var totalFare float64
	for i := range req.Seats {
		price := seatPriceMap[req.Seats[i].TripSeatID]
		if price == 0 {
			price = trip.BaseFare // Fallback to base fare
		}
		req.Seats[i].SeatPrice = price
		totalFare += price
	}

	// Build master booking
	// Default to collect_on_bus since there's no online payment integration yet
	booking := &models.MasterBooking{
		UserID:           userCtx.UserID.String(),
		BookingType:      models.BookingTypeBusOnly,
		Subtotal:         totalFare,
		TotalAmount:      totalFare,
		PaymentStatus:    models.MasterPaymentCollectOnBus,
		BookingStatus:    models.MasterBookingConfirmed,
		PassengerName:    req.PassengerName,
		PassengerPhone:   req.PassengerPhone,
		PassengerEmail:   req.PassengerEmail,
		BookingSource:    models.BookingSourceApp,
		DeviceInfo:       req.DeviceInfo,
		SearchFromLounge: req.SearchFromLounge,
		SearchToLounge:   req.SearchToLounge,
	}

	// Build bus booking (normalized - only store IDs, not denormalized data)
	busBooking := &models.BusBooking{
		ScheduledTripID: req.ScheduledTripID,
		BoardingStopID:  req.BoardingStopID,
		AlightingStopID: req.AlightingStopID,
		NumberOfSeats:   len(req.Seats),
		FarePerSeat:     trip.BaseFare,
		TotalFare:       totalFare,
		Status:          models.BusBookingPending,
		SpecialRequests: req.SpecialRequests,
		// Denormalized fields for response only (not stored in DB)
		RouteName:         routeName,
		BoardingStopName:  req.BoardingStopName,
		AlightingStopName: req.AlightingStopName,
		DepartureDatetime: &trip.DepartureDatetime,
	}

	// Build seat records (normalized - seat info from trip_seats)
	seats := make([]models.BusBookingSeat, len(req.Seats))
	for i, seatReq := range req.Seats {
		seats[i] = models.BusBookingSeat{
			TripSeatID:         &seatReq.TripSeatID,
			PassengerName:      seatReq.PassengerName,
			PassengerPhone:     seatReq.PassengerPhone,
			PassengerEmail:     seatReq.PassengerEmail,
			PassengerGender:    seatReq.PassengerGender,
			PassengerNIC:       seatReq.PassengerNIC,
			IsPrimaryPassenger: seatReq.IsPrimary,
			Status:             models.SeatBookingPending,
			// Denormalized fields for response only (not stored in DB)
			SeatNumber: seatReq.SeatNumber,
			SeatType:   seatReq.SeatType,
			SeatPrice:  seatReq.SeatPrice,
		}
	}

	// Create booking
	response, err := h.bookingRepo.CreateBooking(booking, []*models.BusBooking{busBooking}, [][]models.BusBookingSeat{seats}, h.tripSeatRepo)
	if err != nil {
		fmt.Printf("Error creating booking: %v\n", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create booking", "details": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, response)
}

// GetMyBookings retrieves bookings for the authenticated user
// @Summary Get my bookings
// @Description Get all bookings for the authenticated passenger
// @Tags App Bookings
// @Produce json
// @Param limit query int false "Limit" default(20)
// @Param offset query int false "Offset" default(0)
// @Success 200 {array} models.BookingListItem "List of bookings"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings [get]
func (h *AppBookingHandler) GetMyBookings(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	status := c.Query("status")

	var bookings []models.BookingListItem
	var err error

	if status == "upcoming" {
		bookings, err = h.bookingRepo.GetUpcomingBookingsByUserID(userCtx.UserID.String(), limit, offset)
	} else if status == "not_completed" {
		bookings, err = h.bookingRepo.GetNotCompletedBookingsByUserID(userCtx.UserID.String(), limit, offset)
	} else if status == "completed" {
		bookings, err = h.bookingRepo.GetCompletedBookingsByUserID(userCtx.UserID.String(), limit, offset)
	} else if status == "cancelled" {
		bookings, err = h.bookingRepo.GetExpiredOrCancelledBookingsByUserID(userCtx.UserID.String(), limit, offset)
	} else {
		bookings, err = h.bookingRepo.GetBookingsByUserID(userCtx.UserID.String(), limit, offset)
	}

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get bookings"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"bookings": bookings,
		"limit":    limit,
		"offset":   offset,
	})
}

// GetUpcomingBookings retrieves upcoming bookings for the authenticated user
// @Summary Get upcoming bookings
// @Description Get upcoming (not departed) bookings for the authenticated passenger
// @Tags App Bookings
// @Produce json
// @Success 200 {array} models.BookingListItem "List of upcoming bookings"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings/upcoming [get]
func (h *AppBookingHandler) GetUpcomingBookings(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bookings, err := h.bookingRepo.GetUpcomingBookingsByUserID(userCtx.UserID.String(), 100, 0)
	if err != nil {
		if h.logger != nil {
			h.logger.WithError(err).WithField("user_id", userCtx.UserID.String()).Error("Failed to get upcoming bookings")
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get bookings", "details": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"bookings": bookings})
}

// GetCompletedBookings retrieves completed bookings for the authenticated user
// @Summary Get completed bookings
// @Description Get completed bookings for the authenticated passenger
// @Tags App Bookings
// @Produce json
// @Success 200 {array} models.BookingListItem "List of completed bookings"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings/completed [get]
func (h *AppBookingHandler) GetCompletedBookings(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bookings, err := h.bookingRepo.GetCompletedBookingsByUserID(userCtx.UserID.String(), 100, 0)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get completed bookings", "details": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"bookings": bookings})
}

// GetExpiredOrCancelledBookings retrieves cancelled and expired bookings for the authenticated user
// @Summary Get cancelled/expired bookings
// @Description Get explicitly cancelled bookings and expired trips (departure_datetime < NOW()) for the authenticated passenger
// @Tags App Bookings
// @Produce json
// @Success 200 {array} models.BookingListItem "List of cancelled/expired bookings"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings/cancelled [get]
func (h *AppBookingHandler) GetExpiredOrCancelledBookings(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bookings, err := h.bookingRepo.GetExpiredOrCancelledBookingsByUserID(userCtx.UserID.String(), 100, 0)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get cancelled bookings", "details": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"bookings": bookings})
}

// GetBookingByID retrieves a specific booking
// @Summary Get booking by ID
// @Description Get booking details by ID, with its assistance_requests: each request's service, segment, traveler, type, status, price paid (bus) and history (SCRUM-14)
// @Tags App Bookings
// @Produce json
// @Param id path string true "Booking ID"
// @Success 200 {object} models.MasterBooking "Booking details"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 403 {object} map[string]interface{} "Forbidden"
// @Failure 404 {object} map[string]interface{} "Not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings/{id} [get]
func (h *AppBookingHandler) GetBookingByID(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bookingID := c.Param("id")
	booking, err := h.bookingRepo.GetBookingByID(bookingID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Booking not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get booking"})
		return
	}

	// Check ownership
	if booking.UserID != userCtx.UserID.String() {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized to view this booking"})
		return
	}

	c.JSON(http.StatusOK, h.withAssistanceRequests(booking))
}

// GetBookingByReference retrieves a booking by reference
// @Summary Get booking by reference
// @Description Get booking details by booking reference, with its assistance_requests (as GET /bookings/{id})
// @Tags App Bookings
// @Produce json
// @Param reference path string true "Booking Reference"
// @Success 200 {object} models.MasterBooking "Booking details"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 403 {object} map[string]interface{} "Forbidden"
// @Failure 404 {object} map[string]interface{} "Not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings/reference/{reference} [get]
func (h *AppBookingHandler) GetBookingByReference(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	reference := c.Param("reference")
	booking, err := h.bookingRepo.GetBookingByReference(reference)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Booking not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get booking"})
		return
	}

	// Check ownership
	if booking.UserID != userCtx.UserID.String() {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized to view this booking"})
		return
	}

	c.JSON(http.StatusOK, h.withAssistanceRequests(booking))
}

// ConfirmPayment confirms payment for a booking
// @Summary Confirm payment
// @Description Confirm payment for a booking
// @Tags App Bookings
// @Accept json
// @Produce json
// @Param id path string true "Booking ID"
// @Param request body models.ConfirmAppPaymentRequest true "Payment confirmation"
// @Success 200 {object} map[string]interface{} "Payment confirmed"
// @Failure 400 {object} map[string]interface{} "Invalid request"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 403 {object} map[string]interface{} "Forbidden"
// @Failure 404 {object} map[string]interface{} "Not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings/{id}/confirm-payment [post]
func (h *AppBookingHandler) ConfirmPayment(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bookingID := c.Param("id")

	var req models.ConfirmAppPaymentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body", "details": err.Error()})
		return
	}

	// Get booking and verify ownership
	booking, err := h.bookingRepo.GetBookingByID(bookingID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Booking not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get booking"})
		return
	}

	if booking.UserID != userCtx.UserID.String() {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
		return
	}

	if booking.PaymentStatus == models.MasterPaymentPaid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Payment already confirmed"})
		return
	}

	// Check if this is an internal_wallet payment
	gateway := req.PaymentGateway
	if gateway == "internal_wallet" {
		// Attempt to deduct the balance using WalletRepository directly (Or via a service)
		if h.walletService != nil {
			wallet, err := h.walletService.GetWalletData(userCtx.UserID)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get wallet for deduction"})
				return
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

			if foundBalance && balance < booking.TotalAmount {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Insufficient wallet balance"})
				return
			}

			reqAmt := booking.TotalAmount
			// Deduct the amount
			// Wait, we need a method to deduct balance in wallet repo.
			// If not available, we can mock it or use an inline query for completion.
			// The wallet repo has `DeductBalance(userID, amount, reference)`. Let's assume the walletService has it.
			// Actually we write a direct query for now or update service since we wrote WalletService.
			// I'll update WalletService in the next step to include DeductBalance if missing.
			if reqAmt != 0 {
				err = h.walletService.DeductBalance(userCtx.UserID, reqAmt, bookingID, "Booking Payment: "+booking.BookingReference)
				if err != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to deduct wallet balance"})
					return
				}
			}

			// Send Low Balance Notification if below 500 LKR
			if balance-reqAmt < 500 && h.smsGateway != nil {
				h.logger.Info("Sending low balance SMS notification")
				msg := "Your SmartTransit wallet balance is low. Please recharge to continue using E-Wallet seamlessly."
				// You usually need the phone number, let's use the booking PassengerPhone
				go h.smsGateway.SendBulkSMS([]string{booking.PassengerPhone}, msg)
			}
		}
	}

	// Update payment status
	err = h.bookingRepo.UpdatePaymentStatus(
		bookingID,
		models.MasterPaymentPaid,
		&req.PaymentMethod,
		&req.PaymentReference,
		&gateway,
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to confirm payment"})
		return
	}

	// Also update bus booking and seat statuses to confirmed/booked
	// (This would be done by the repository in a proper implementation)

	// Send Booking Confirmation SMS
	if h.smsGateway != nil {
		h.logger.Info("Sending booking confirmation SMS notification")
		msg := fmt.Sprintf("Your booking is confirmed! Reference: %s. Departure: %s", booking.BookingReference, booking.BusBooking.DepartureDatetime.Format("Jan 02 15:04"))
		go h.smsGateway.SendBulkSMS([]string{booking.PassengerPhone}, msg)
	}

	c.JSON(http.StatusOK, gin.H{
		"message":    "Payment confirmed successfully",
		"booking_id": bookingID,
		"status":     "confirmed",
	})
}

// CancelBooking cancels a booking
// @Summary Cancel booking
// @Description Cancel a booking and release seats. Special Assistance requests on the cancelled booking or legs that are still requested or acknowledged are cancelled too; when refund_amount is sent, 90% of their bus assistance price is added to it (assistance_refund_amount) (SCRUM-14)
// @Tags App Bookings
// @Accept json
// @Produce json
// @Param id path string true "Booking ID"
// @Param request body models.CancelAppBookingRequest true "Cancellation reason"
// @Success 200 {object} map[string]interface{} "Booking cancelled"
// @Failure 400 {object} map[string]interface{} "Cannot cancel"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 403 {object} map[string]interface{} "Forbidden"
// @Failure 404 {object} map[string]interface{} "Not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings/{id}/cancel [post]
func (h *AppBookingHandler) CancelBooking(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bookingID := c.Param("id")

	var req models.CancelAppBookingRequest
	c.ShouldBindJSON(&req) // Reason is optional

	// Get booking and verify ownership
	booking, err := h.bookingRepo.GetBookingByID(bookingID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Booking not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get booking"})
		return
	}

	if booking.UserID != userCtx.UserID.String() {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
		return
	}

	if !booking.CanBeCancelled() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Booking cannot be cancelled"})
		return
	}

	// Cancel booking with legs and refund
	reason := &req.Reason
	if req.Reason == "" {
		reason = nil
	}

	requestRefund := true
	if req.RequestRefund != nil {
		requestRefund = *req.RequestRefund
	}

	refundDest := req.RefundDestination
	if refundDest == "" {
		refundDest = "wallet"
	}

	refundAmount := req.RefundAmount
	if !requestRefund {
		refundAmount = 0
	} else if refundAmount <= 0 {
		refundAmount = booking.TotalAmount * cancellationRefundRate
	}

	result, err := h.bookingRepo.CancelBooking(
		bookingID,
		userCtx.UserID.String(),
		reason,
		req.CancelLegs,
		refundAmount,
		refundDest,
		requestRefund,
		assistanceRefundRate(requestRefund, req.RefundAmount),
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to cancel booking", "details": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":                       "Cancellation processed successfully",
		"booking_id":                    bookingID,
		"refund_needed":                 booking.IsPaid(),
		"refund_amount":                 result.RefundAmount,
		"refund_destination":            refundDest,
		"refund":                        result.Refund,
		"assistance_requests_cancelled": result.AssistanceCancelled,
		"assistance_refund_amount":      result.AssistanceRefund,
	})
}

// cancellationRefundRate is the share of a cancelled booking's price refunded:
// 90%, after the 10% cancellation fee. The passenger app applies the same fee
// when it works out refund_amount.
const cancellationRefundRate = 0.90

// assistanceRefundRate returns the share of the cancelled bus assistance price
// (price_paid of the Special Assistance requests cancelled) to add to the
// refund (SCRUM-14).
//
// The app sends refund_amount as 90% of the cancelled legs' prices, and a bus
// leg's price is its fare without assistance, so the assistance is added at
// the same rate. With no refund_amount sent, the refund is 90% of the booking
// total, which already includes the assistance, so nothing is added.
func assistanceRefundRate(requestRefund bool, appRefundAmount float64) float64 {
	if !requestRefund || appRefundAmount <= 0 {
		return 0
	}
	return cancellationRefundRate
}

// CancelTransportBooking cancels a transport booking
// @Summary Cancel transport booking
// @Description Cancel a specific transport booking
// @Tags App Bookings
// @Accept json
// @Produce json
// @Param id path string true "Transport Booking ID"
// @Param request body models.CancelAppBookingRequest true "Cancellation reason"
// @Success 200 {object} map[string]interface{} "Transport Booking cancelled"
// @Failure 400 {object} map[string]interface{} "Cannot cancel"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 403 {object} map[string]interface{} "Forbidden"
// @Failure 404 {object} map[string]interface{} "Not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Security BearerAuth
// @Router /api/v1/bookings/transport/{id}/cancel [post]
func (h *AppBookingHandler) CancelTransportBooking(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	transportID := c.Param("id")

	var req models.CancelAppBookingRequest
	c.ShouldBindJSON(&req) // Reason is optional

	reason := &req.Reason
	if req.Reason == "" {
		reason = nil
	}

	err := h.bookingRepo.CancelTransportBooking(transportID, userCtx.UserID.String(), reason)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to cancel transport booking", "details": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":      "Transport booking cancelled successfully",
		"transport_id": transportID,
	})
}

// GetBookingQR retrieves QR code for a booking
// @Summary Get booking QR code
// @Description Get QR code data for boarding
// @Tags App Bookings
// @Produce json
// @Param id path string true "Booking ID"
// @Success 200 {object} map[string]interface{} "QR code data"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 403 {object} map[string]interface{} "Forbidden"
// @Failure 404 {object} map[string]interface{} "Not found"
// @Security BearerAuth
// @Router /api/v1/bookings/{id}/qr [get]
func (h *AppBookingHandler) GetBookingQR(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bookingID := c.Param("id")
	booking, err := h.bookingRepo.GetBookingByID(bookingID)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "Booking not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get booking"})
		return
	}

	if booking.UserID != userCtx.UserID.String() {
		c.JSON(http.StatusForbidden, gin.H{"error": "Not authorized"})
		return
	}

	if booking.QRCodeData == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "QR code not available"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"qr_code":            *booking.QRCodeData,
		"booking_reference":  booking.BookingReference,
		"passenger_name":     booking.PassengerName,
		"route_name":         booking.BusBooking.RouteName,
		"departure_datetime": booking.BusBooking.DepartureDatetime,
		"seats":              len(booking.BusBooking.Seats),
	})
}

// GetCancelledBookingsWithRefunds retrieves cancelled bookings with refund tracking details
func (h *AppBookingHandler) GetCancelledBookingsWithRefunds(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	bookings, err := h.bookingRepo.GetCancelledBookingsWithRefundsByUserID(userCtx.UserID.String(), 100, 0)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get cancelled bookings with refunds", "details": err.Error()})
		return
	}

	var totalRefunded, totalPending float64
	for _, b := range bookings {
		if b.RefundStatus == "completed" {
			totalRefunded += b.RefundAmount
		} else if b.RefundStatus == "pending" {
			totalPending += b.RefundAmount
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"cancelled_bookings": bookings,
		"summary": models.CancelledBookingsSummary{
			TotalCancelled:     len(bookings),
			TotalRefunded:      totalRefunded,
			TotalPendingRefund: totalPending,
		},
	})
}
