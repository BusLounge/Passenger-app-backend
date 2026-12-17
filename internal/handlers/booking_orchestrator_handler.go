package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/middleware"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
)

// BookingOrchestratorHandler handles booking intent and confirmation endpoints
type BookingOrchestratorHandler struct {
	orchestratorService *services.BookingOrchestratorService
	payableService      *services.PAYableService
	payhereService      *services.PayHereService
	walletService       *services.WalletService
	paymentAuditRepo    *database.PaymentAuditRepository
	logger              *logrus.Logger
}

// NewBookingOrchestratorHandler creates a new BookingOrchestratorHandler
func NewBookingOrchestratorHandler(
	orchestratorService *services.BookingOrchestratorService,
	payableService *services.PAYableService,
	payhereService *services.PayHereService,
	walletService *services.WalletService,
	paymentAuditRepo *database.PaymentAuditRepository,
	logger *logrus.Logger,
) *BookingOrchestratorHandler {
	return &BookingOrchestratorHandler{
		orchestratorService: orchestratorService,
		payableService:      payableService,
		payhereService:      payhereService,
		walletService:       walletService,
		paymentAuditRepo:    paymentAuditRepo,
		logger:              logger,
	}
}

// writeInvalidPreOrder answers 422 when err is a refused lounge pre-order
// (another lounge's product, an inactive one, or an unknown one) and reports
// whether it did.
func writeInvalidPreOrder(c *gin.Context, err error) bool {
	var preOrderErr *models.InvalidPreOrderError
	if !errors.As(err, &preOrderErr) {
		return false
	}
	c.JSON(http.StatusUnprocessableEntity, gin.H{
		"error":      preOrderErr.Message,
		"code":       "INVALID_PRE_ORDER",
		"reason":     preOrderErr.Reason,
		"product_id": preOrderErr.ProductID,
	})
	return true
}

// ============================================================================
// CREATE INTENT - POST /api/v1/booking/intent
// ============================================================================

// CreateIntent creates a new booking intent with TTL-based seat/lounge holding
// @Summary Create booking intent
// @Description Creates a booking intent, holds seats/lounges for TTL period
// @Tags Booking Orchestration
// @Accept json
// @Produce json
// @Param Authorization header string true "Bearer token"
// @Param request body models.CreateBookingIntentRequest true "Booking intent request"
// @Success 201 {object} models.BookingIntentResponse
// @Failure 400 {object} map[string]interface{} "Validation error or seats unavailable"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 409 {object} models.PartialAvailabilityError "Partial availability"
// @Failure 422 {object} map[string]interface{} "A lounge pre-order names a product the lounge doesn't sell (code INVALID_PRE_ORDER)"
// @Router /booking/intent [post]
func (h *BookingOrchestratorHandler) CreateIntent(c *gin.Context) {
	// Get user context from middleware
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	userID := userCtx.UserID

	// Parse request body
	var req models.CreateBookingIntentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}

	// Create intent
	response, err := h.orchestratorService.CreateIntent(userID, &req)
	if err != nil {
		// Check if it's a partial availability error
		if partialErr, ok := err.(*models.PartialAvailabilityError); ok {
			c.JSON(http.StatusConflict, gin.H{
				"error":       "partial_availability",
				"available":   partialErr.Available,
				"unavailable": partialErr.Unavailable,
				"message":     partialErr.Message,
			})
			return
		}
		if writeInvalidPreOrder(c, err) {
			return
		}

		h.logger.WithError(err).Error("Failed to create booking intent")
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, response)
}

// ============================================================================
// INITIATE PAYMENT - POST /api/v1/booking/intent/:intent_id/initiate-payment
// ============================================================================

// InitiatePayment initiates payment for a booking intent
// @Summary Initiate payment for intent
// @Description Returns payment gateway URL and details
// @Tags Booking Orchestration
// @Accept json
// @Produce json
// @Param Authorization header string true "Bearer token"
// @Param intent_id path string true "Intent ID"
// @Success 200 {object} models.InitiatePaymentResponse
// @Failure 400 {object} map[string]interface{} "Intent expired or invalid state"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 404 {object} map[string]interface{} "Intent not found"
// @Router /booking/intent/{intent_id}/initiate-payment [post]
func (h *BookingOrchestratorHandler) InitiatePayment(c *gin.Context) {
	// Get user context from middleware
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	userID := userCtx.UserID

	// Parse intent ID from URL
	intentIDStr := c.Param("intent_id")
	intentID, err := uuid.Parse(intentIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid intent_id"})
		return
	}

	// Initiate payment
	response, err := h.orchestratorService.InitiatePayment(intentID, userID)
	if err != nil {
		if err.Error() == "intent not found" {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if err.Error() == "unauthorized: intent belongs to another user" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, response)
}

// ============================================================================
// CONFIRM BOOKING - POST /api/v1/booking/confirm
// ============================================================================

// ConfirmBooking confirms a booking intent after payment
// @Summary Confirm booking after payment
// @Description Creates actual bookings from the intent
// @Tags Booking Orchestration
// @Accept json
// @Produce json
// @Param Authorization header string true "Bearer token"
// @Param request body models.ConfirmBookingRequest true "Confirm booking request"
// @Success 200 {object} models.ConfirmBookingResponse
// @Failure 400 {object} map[string]interface{} "Intent expired or invalid state"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 402 {object} map[string]interface{} "Payment not verified"
// @Failure 404 {object} map[string]interface{} "Intent not found"
// @Failure 409 {object} map[string]interface{} "Seats no longer available"
// @Router /booking/confirm [post]
func (h *BookingOrchestratorHandler) ConfirmBooking(c *gin.Context) {
	// Get user context from middleware
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	userID := userCtx.UserID

	// Parse request body
	var req models.ConfirmBookingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}

	// Parse intent ID
	intentID, err := uuid.Parse(req.IntentID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid intent_id"})
		return
	}

	// Confirm booking
	response, err := h.orchestratorService.ConfirmBooking(intentID, userID, req.PaymentReference, req.PaymentGateway)
	if err != nil {
		if err.Error() == "intent not found" {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if err.Error() == "unauthorized: intent belongs to another user" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}
		if err.Error() == "intent has expired, seats have been released" {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":   "intent_expired",
				"message": err.Error(),
			})
			return
		}

		h.logger.WithError(err).Error("Failed to confirm booking")
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, response)
}

// ============================================================================
// GET INTENT STATUS - GET /api/v1/booking/intent/:intent_id
// ============================================================================

// GetIntentStatus retrieves the current status of a booking intent
// @Summary Get booking intent status
// @Description Returns intent details including status, pricing, and bookings if confirmed
// @Tags Booking Orchestration
// @Produce json
// @Param Authorization header string true "Bearer token"
// @Param intent_id path string true "Intent ID"
// @Success 200 {object} models.GetIntentStatusResponse
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 404 {object} map[string]interface{} "Intent not found"
// @Router /booking/intent/{intent_id} [get]
func (h *BookingOrchestratorHandler) GetIntentStatus(c *gin.Context) {
	// Get user context from middleware
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	userID := userCtx.UserID

	// Parse intent ID from URL
	intentIDStr := c.Param("intent_id")
	intentID, err := uuid.Parse(intentIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid intent_id"})
		return
	}

	// Get status
	response, err := h.orchestratorService.GetIntentStatus(intentID, userID)
	if err != nil {
		if err.Error() == "intent not found" {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if err.Error() == "unauthorized" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, response)
}

// ============================================================================
// CANCEL INTENT - POST /api/v1/booking/intent/:intent_id/cancel
// ============================================================================

// CancelIntent cancels a booking intent and releases all holds
// @Summary Cancel booking intent
// @Description Cancels intent and releases all seat/lounge holds
// @Tags Booking Orchestration
// @Produce json
// @Param Authorization header string true "Bearer token"
// @Param intent_id path string true "Intent ID"
// @Success 200 {object} map[string]interface{} "Intent cancelled"
// @Failure 400 {object} map[string]interface{} "Cannot cancel confirmed intent"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 404 {object} map[string]interface{} "Intent not found"
// @Router /booking/intent/{intent_id}/cancel [post]
func (h *BookingOrchestratorHandler) CancelIntent(c *gin.Context) {
	// Get user context from middleware
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	userID := userCtx.UserID

	// Parse intent ID from URL
	intentIDStr := c.Param("intent_id")
	intentID, err := uuid.Parse(intentIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid intent_id"})
		return
	}

	// Cancel intent
	err = h.orchestratorService.CancelIntent(intentID, userID)
	if err != nil {
		if err.Error() == "intent not found" {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if err.Error() == "unauthorized" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":   "Booking intent cancelled successfully",
		"intent_id": intentID,
	})
}

// ============================================================================
// ADD LOUNGE TO INTENT - PATCH /api/v1/booking/intent/{intent_id}/add-lounge
// ============================================================================

// AddLoungeToIntentRequest represents the request to add lounges to an existing intent
type AddLoungeToIntentRequest struct {
	PreTripLounge        *models.LoungeIntentPayload `json:"pre_trip_lounge,omitempty"`
	TransitLounge        *models.LoungeIntentPayload `json:"transit_lounge,omitempty"`
	PostTripLounge       *models.LoungeIntentPayload `json:"post_trip_lounge,omitempty"`
	ReturnPreTripLounge  *models.LoungeIntentPayload `json:"return_pre_trip_lounge,omitempty"`
	ReturnPostTripLounge *models.LoungeIntentPayload `json:"return_post_trip_lounge,omitempty"`
}

// AddLoungeToIntent adds pre-trip and/or post-trip lounge to an existing bus intent
// This keeps the seat hold active and extends the expiration time
// @Summary Add lounge to existing intent
// @Description Adds lounge(s) to an existing bus-only intent, extending the hold timer.
// @Description Prices are calculated on the server, as in create-intent: the lounge's price for the pricing type times the guests, plus each pre-order at the product's price.
// @Description Prices sent in the request (price_per_guest, base_price, pre_order_total, total_price, and pre-order unit_price/total_price) are ignored.
// @Tags Booking Orchestration
// @Accept json
// @Produce json
// @Param Authorization header string true "Bearer token"
// @Param intent_id path string true "Intent ID"
// @Param request body AddLoungeToIntentRequest true "Lounge(s) to add"
// @Success 200 {object} models.BookingIntentResponse "Updated intent with lounges"
// @Failure 400 {object} map[string]interface{} "Invalid request or intent status"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 404 {object} map[string]interface{} "Intent not found"
// @Failure 422 {object} map[string]interface{} "A lounge pre-order names a product the lounge doesn't sell (code INVALID_PRE_ORDER)"
// @Router /booking/intent/{intent_id}/add-lounge [patch]
func (h *BookingOrchestratorHandler) AddLoungeToIntent(c *gin.Context) {
	// Get user context from middleware
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	userID := userCtx.UserID

	// Parse intent ID from URL
	intentIDStr := c.Param("intent_id")
	intentID, err := uuid.Parse(intentIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid intent_id"})
		return
	}

	// Parse request body
	var req AddLoungeToIntentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: " + err.Error()})
		return
	}

	// Validate at least one lounge is provided
	if req.PreTripLounge == nil && req.TransitLounge == nil && req.PostTripLounge == nil && req.ReturnPreTripLounge == nil && req.ReturnPostTripLounge == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "at least one lounge (pre_trip_lounge, transit_lounge, post_trip_lounge, return_pre_trip_lounge, or return_post_trip_lounge) must be provided"})
		return
	}

	// Add lounges to intent
	response, err := h.orchestratorService.AddLoungeToIntent(intentID, userID, req.PreTripLounge, req.TransitLounge, req.PostTripLounge, req.ReturnPreTripLounge, req.ReturnPostTripLounge)
	if err != nil {
		if writeInvalidPreOrder(c, err) {
			return
		}
		errMsg := err.Error()
		if errMsg == "intent not found" {
			c.JSON(http.StatusNotFound, gin.H{"error": errMsg})
			return
		}
		if errMsg == "unauthorized" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": errMsg})
			return
		}
		if strings.Contains(errMsg, "has expired") || strings.Contains(errMsg, "status") {
			c.JSON(http.StatusBadRequest, gin.H{"error": errMsg})
			return
		}
		// Problems with the lounge sent (priced on the server, as in CreateIntent)
		if errMsg == "lounge not found" || strings.Contains(errMsg, "temporarily closed") ||
			strings.Contains(errMsg, "invalid lounge_id") || strings.Contains(errMsg, "invalid pricing type") ||
			strings.Contains(errMsg, "is required") {
			c.JSON(http.StatusBadRequest, gin.H{"error": errMsg})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": errMsg})
		return
	}

	c.JSON(http.StatusOK, response)
}

// ============================================================================
// PAYMENT WEBHOOK - POST /api/v1/payments/webhook
// Industry-standard implementation with:
// - Audit logging of ALL events
// - Idempotency (duplicate detection)
// - Amount verification
// - Proper error handling without silent failures
// ============================================================================

// PaymentWebhook handles payment gateway webhook callbacks
// @Summary Payment webhook callback
// @Description Called by payment gateway (PAYable) to notify of payment status.
//
//	This endpoint verifies payment with the gateway, validates amounts,
//	and confirms bookings with full audit trail.
//
// @Tags Booking Orchestration
// @Accept json
// @Produce json
// @Param uid query string true "Payment UID from PAYable"
// @Param statusIndicator query string true "Status indicator from PAYable"
// @Success 200 {object} map[string]interface{} "Webhook processed"
// @Failure 400 {object} map[string]interface{} "Invalid webhook"
// @Router /payments/webhook [post]
func (h *BookingOrchestratorHandler) PaymentWebhook(c *gin.Context) {
	ctx := context.Background()
	startTime := time.Now()

	// Extract request metadata
	uid := c.Query("uid")
	statusIndicator := c.Query("statusIndicator")
	clientIP := c.ClientIP()
	userAgent := c.GetHeader("User-Agent")
	correlationID := c.GetHeader("X-Correlation-ID")
	if correlationID == "" {
		correlationID = uuid.New().String()
	}

	// Create audit entry for webhook receipt
	webhookAudit := models.NewPaymentAudit(models.PaymentEventWebhookReceived, models.PaymentSourcePayableWebhook)
	webhookAudit.SetPaymentUID(uid)
	webhookAudit.SetMetadata(clientIP, userAgent, correlationID)
	webhookAudit.SetIdempotencyKey(fmt.Sprintf("%s-webhook", uid))

	h.logger.WithFields(logrus.Fields{
		"uid":              uid,
		"status_indicator": statusIndicator,
		"correlation_id":   correlationID,
	}).Info("PAYable webhook received")

	// Validate query params
	if uid == "" || statusIndicator == "" {
		h.logger.Warn("Webhook missing uid or statusIndicator query params")
		webhookAudit.SetError("missing uid or statusIndicator", nil)
		h.logAudit(ctx, webhookAudit, startTime)
		c.JSON(http.StatusBadRequest, gin.H{
			"error":          "missing uid or statusIndicator",
			"correlation_id": correlationID,
		})
		return
	}

	// Check for duplicate webhook (idempotency)
	if h.paymentAuditRepo != nil {
		isDuplicate, err := h.paymentAuditRepo.CheckDuplicate(ctx, uid, models.PaymentEventSuccess, fmt.Sprintf("%s-success", uid))
		if err != nil {
			h.logger.WithError(err).Warn("Failed to check for duplicate webhook")
		} else if isDuplicate {
			h.logger.WithFields(logrus.Fields{
				"uid":            uid,
				"correlation_id": correlationID,
			}).Info("Duplicate webhook detected - already processed successfully")
			webhookAudit.MarkAsDuplicate()
			h.logAudit(ctx, webhookAudit, startTime)
			c.JSON(http.StatusOK, gin.H{
				"message":        "webhook already processed",
				"duplicate":      true,
				"correlation_id": correlationID,
			})
			return
		}
	}

	// Log the webhook receipt
	h.logAudit(ctx, webhookAudit, startTime)

	// Verify PAYable service is configured
	if h.payableService == nil {
		h.logger.Error("PAYable service not configured")
		errorAudit := models.NewPaymentAudit(models.PaymentEventError, models.PaymentSourceBackend)
		errorAudit.SetPaymentUID(uid)
		errorAudit.SetError("payment service not configured", nil)
		h.logAudit(ctx, errorAudit, startTime)
		c.JSON(http.StatusOK, gin.H{
			"error":          "payment service not configured",
			"acknowledged":   true,
			"correlation_id": correlationID,
		})
		return
	}

	// Call PAYable CheckStatus API to get actual payment result
	statusCheckAudit := models.NewPaymentAudit(models.PaymentEventStatusCheckRequest, models.PaymentSourceBackend)
	statusCheckAudit.SetPaymentUID(uid)
	statusCheckAudit.SetRequestPayload(map[string]interface{}{
		"uid":             uid,
		"statusIndicator": statusIndicator,
	})
	h.logAudit(ctx, statusCheckAudit, startTime)

	// Try status check with retry for sandbox (sometimes returns empty status)
	var statusResp *services.PAYableStatusResponse
	var rawBody string
	var err error
	maxRetries := 3

	for attempt := 1; attempt <= maxRetries; attempt++ {
		statusResp, rawBody, err = h.payableService.CheckStatusWithRawResponse(uid, statusIndicator)
		if err != nil {
			break // Fatal error, don't retry
		}

		// If we got a valid status, we're done
		if statusResp != nil && statusResp.GetPaymentStatus() != "" {
			break
		}

		// Empty status - sandbox quirk, retry after short delay
		if attempt < maxRetries {
			h.logger.WithFields(logrus.Fields{
				"uid":            uid,
				"attempt":        attempt,
				"max_retries":    maxRetries,
				"correlation_id": correlationID,
			}).Warn("PAYable returned empty payment_status - retrying after delay")
			time.Sleep(2 * time.Second)
		}
	}

	// Log the status check response (even if it fails)
	statusRespAudit := models.NewPaymentAudit(models.PaymentEventStatusCheckResponse, models.PaymentSourcePayableAPI)
	statusRespAudit.SetPaymentUID(uid)
	if rawBody != "" {
		statusRespAudit.SetRawBody(rawBody)
	}

	if err != nil {
		h.logger.WithError(err).Error("Failed to check payment status from PAYable")
		statusRespAudit.SetError(err.Error(), nil)
		h.logAudit(ctx, statusRespAudit, startTime)
		c.JSON(http.StatusOK, gin.H{
			"error":          "failed to verify payment status",
			"acknowledged":   true,
			"correlation_id": correlationID,
		})
		return
	}

	// Parse response into audit
	if statusResp != nil {
		statusRespAudit.SetPaymentStatus(statusResp.GetPaymentStatus())
		statusRespAudit.SetHTTPDetails("POST", "", statusResp.Status)
		txnID := statusResp.GetTransactionID()
		if txnID != "" {
			statusRespAudit.GatewayTransactionID = &txnID
		}
	}
	h.logAudit(ctx, statusRespAudit, startTime)

	h.logger.WithFields(logrus.Fields{
		"uid":            uid,
		"status":         statusResp.Status,
		"payment_status": statusResp.GetPaymentStatus(),
		"invoice_id":     statusResp.GetInvoiceID(),
		"amount":         statusResp.GetAmount(),
		"transaction_id": statusResp.GetTransactionID(),
		"correlation_id": correlationID,
	}).Info("PAYable status check response")

	// If invoiceID starts with TRP-, confirm transport booking directly
	if statusResp != nil && strings.HasPrefix(statusResp.GetInvoiceID(), "TRP-") {
		paymentStatus := strings.ToUpper(statusResp.GetPaymentStatus())
		if paymentStatus == "SUCCESS" {
			err := h.orchestratorService.ConfirmTransportPaymentByRef(statusResp.GetInvoiceID(), statusResp.GetTransactionID())
			if err != nil {
				h.logger.WithError(err).Error("Failed to confirm transport booking from PAYable Webhook")
			}
		}
		c.JSON(http.StatusOK, gin.H{"message": "webhook acknowledged", "invoice_id": statusResp.GetInvoiceID()})
		return
	}

	// FIRST: Look up intent by payment UID to check if already confirmed
	intent, err := h.orchestratorService.GetIntentByPaymentUID(uid)

	// Check if booking was already confirmed (by Flutter via return URL)
	// This handles the race condition where Flutter confirms before webhook completes
	if intent != nil && intent.Status == models.IntentStatusConfirmed {
		h.logger.WithFields(logrus.Fields{
			"uid":            uid,
			"intent_id":      intent.ID,
			"intent_status":  intent.Status,
			"correlation_id": correlationID,
		}).Info("Booking already confirmed by client - acknowledging webhook")

		alreadyConfirmedAudit := models.NewPaymentAudit(models.PaymentEventSuccess, models.PaymentSourcePayableWebhook)
		alreadyConfirmedAudit.SetPaymentUID(uid)
		alreadyConfirmedAudit.SetIntent(intent.ID)
		alreadyConfirmedAudit.SetPaymentStatus("ALREADY_CONFIRMED")
		alreadyConfirmedAudit.SetIdempotencyKey(fmt.Sprintf("%s-already-confirmed", uid))
		h.logAudit(ctx, alreadyConfirmedAudit, startTime)

		c.JSON(http.StatusOK, gin.H{
			"message":        "webhook acknowledged",
			"note":           "booking already confirmed by client",
			"intent_id":      intent.ID,
			"correlation_id": correlationID,
		})
		return
	}

	// Check if payment was successful from PAYable API
	paymentStatus := strings.ToUpper(statusResp.GetPaymentStatus())
	if paymentStatus != "SUCCESS" {
		h.logger.WithFields(logrus.Fields{
			"uid":            uid,
			"payment_status": statusResp.GetPaymentStatus(),
			"correlation_id": correlationID,
		}).Info("Payment not successful - acknowledging webhook")

		// Log the failed/pending payment
		var eventType models.PaymentEventType
		switch paymentStatus {
		case "FAILED":
			eventType = models.PaymentEventFailed
		case "CANCELLED":
			eventType = models.PaymentEventCancelled
		default:
			// Still pending or unknown
			eventType = models.PaymentEventError
		}
		failAudit := models.NewPaymentAudit(eventType, models.PaymentSourcePayableAPI)
		failAudit.SetPaymentUID(uid)
		failAudit.SetPaymentStatus(statusResp.GetPaymentStatus())
		h.logAudit(ctx, failAudit, startTime)

		c.JSON(http.StatusOK, gin.H{
			"message":        "webhook acknowledged",
			"status":         statusResp.GetPaymentStatus(),
			"correlation_id": correlationID,
		})
		return
	}

	// Payment successful from PAYable - verify intent exists
	if err != nil || intent == nil {
		h.logger.WithFields(logrus.Fields{
			"uid":            uid,
			"invoice_id":     statusResp.GetInvoiceID(),
			"correlation_id": correlationID,
		}).Warn("Intent not found for webhook - may be duplicate or already processed")

		// Log this as a potential issue
		notFoundAudit := models.NewPaymentAudit(models.PaymentEventError, models.PaymentSourceBackend)
		notFoundAudit.SetPaymentUID(uid)
		notFoundAudit.SetError("intent not found - may be duplicate or already processed", nil)
		h.logAudit(ctx, notFoundAudit, startTime)

		c.JSON(http.StatusOK, gin.H{
			"message":        "webhook acknowledged",
			"note":           "intent not found or already processed",
			"correlation_id": correlationID,
		})
		return
	}

	// CRITICAL: Verify amount matches what we expect
	expectedAmount := intent.TotalAmount
	var receivedAmount float64
	receivedAmountStr := statusResp.GetAmount()
	if receivedAmountStr != "" {
		receivedAmount, _ = strconv.ParseFloat(receivedAmountStr, 64)
	}

	// Create success audit BEFORE confirming
	successAudit := models.NewPaymentAudit(models.PaymentEventSuccess, models.PaymentSourcePayableAPI)
	successAudit.SetPaymentUID(uid)
	successAudit.SetIntent(intent.ID)
	successAudit.SetPaymentReference(statusResp.GetInvoiceID())
	successAudit.SetPaymentStatus(statusResp.GetPaymentStatus())
	successAudit.SetIdempotencyKey(fmt.Sprintf("%s-success", uid))
	txnIDForSuccess := statusResp.GetTransactionID()
	if txnIDForSuccess != "" {
		successAudit.GatewayTransactionID = &txnIDForSuccess
	}

	// Verify amounts match
	amountsMatch := successAudit.SetAmounts(expectedAmount, receivedAmount, intent.Currency)
	if !amountsMatch {
		// CRITICAL: Amount mismatch - DO NOT confirm booking
		h.logger.WithFields(logrus.Fields{
			"uid":             uid,
			"expected_amount": expectedAmount,
			"received_amount": receivedAmount,
			"intent_id":       intent.ID,
			"correlation_id":  correlationID,
		}).Error("CRITICAL: Amount mismatch in payment - BLOCKING confirmation")

		successAudit.EventType = models.PaymentEventError
		successAudit.SetError(
			fmt.Sprintf("amount mismatch: expected %.2f, received %.2f", expectedAmount, receivedAmount),
			nil,
		)
		h.logAudit(ctx, successAudit, startTime)

		c.JSON(http.StatusOK, gin.H{
			"error":           "amount verification failed",
			"acknowledged":    true,
			"requires_review": true,
			"correlation_id":  correlationID,
		})
		return
	}

	h.logAudit(ctx, successAudit, startTime)

	// Confirm the booking
	h.logger.WithFields(logrus.Fields{
		"intent_id":      intent.ID,
		"uid":            uid,
		"amount":         receivedAmount,
		"transaction_id": statusResp.TransactionID,
		"correlation_id": correlationID,
	}).Info("Confirming booking from webhook - amount verified")

	gateway := "payable"
	bookingResult, err := h.orchestratorService.ConfirmBooking(
		intent.ID,
		intent.UserID,
		&statusResp.TransactionID,
		&gateway,
	)

	if err != nil {
		h.logger.WithError(err).WithFields(logrus.Fields{
			"intent_id":      intent.ID,
			"uid":            uid,
			"correlation_id": correlationID,
		}).Error("CRITICAL: Failed to confirm booking from webhook - payment received but booking failed")

		// Log the confirmation failure - THIS NEEDS MANUAL INTERVENTION
		failAudit := models.NewPaymentAudit(models.PaymentEventBookingConfirmFailed, models.PaymentSourceBackend)
		failAudit.SetPaymentUID(uid)
		failAudit.SetIntent(intent.ID)
		failAudit.SetError(err.Error(), nil)
		failAudit.SetAmounts(expectedAmount, receivedAmount, intent.Currency)
		h.logAudit(ctx, failAudit, startTime)

		c.JSON(http.StatusOK, gin.H{
			"message":         "webhook acknowledged",
			"error":           "booking confirmation failed",
			"requires_refund": true,
			"correlation_id":  correlationID,
		})
		return
	}

	// Log successful confirmation
	confirmAudit := models.NewPaymentAudit(models.PaymentEventBookingConfirmed, models.PaymentSourceBackend)
	confirmAudit.SetPaymentUID(uid)
	confirmAudit.SetIntent(intent.ID)
	confirmAudit.SetPaymentStatus("confirmed")
	confirmAudit.SetAmounts(expectedAmount, receivedAmount, intent.Currency)
	h.logAudit(ctx, confirmAudit, startTime)

	h.logger.WithFields(logrus.Fields{
		"intent_id":      intent.ID,
		"uid":            uid,
		"transaction_id": statusResp.TransactionID,
		"correlation_id": correlationID,
	}).Info("Booking confirmed via webhook successfully")

	c.JSON(http.StatusOK, gin.H{
		"message":           "webhook processed successfully",
		"status":            "confirmed",
		"booking_reference": bookingResult.MasterReference,
		"correlation_id":    correlationID,
	})
}

// logAudit is a helper to log audit entries without blocking
func (h *BookingOrchestratorHandler) logAudit(ctx context.Context, audit *models.PaymentAudit, startTime time.Time) {
	if h.paymentAuditRepo == nil {
		h.logger.Warn("Payment audit repository not configured - audit NOT logged")
		return
	}

	audit.SetProcessingTime(startTime)
	if err := h.paymentAuditRepo.Log(ctx, audit); err != nil {
		h.logger.WithError(err).WithFields(logrus.Fields{
			"event_type":  audit.EventType,
			"payment_uid": audit.PaymentUID,
		}).Error("CRITICAL: Failed to log payment audit")
	}
}

// ============================================================================
// PAYMENT RETURN - GET /api/v1/payments/return
// ============================================================================

// PaymentReturn handles the return URL redirect from PAYable after payment
// @Summary Payment return handler
// @Description Called by PAYable to redirect user back after payment completion.
//
//	Returns a simple HTML page that tells the WebView payment is complete.
//
// @Tags Booking Orchestration
// @Param uid query string true "Payment UID from PAYable"
// @Param statusIndicator query string true "Status indicator from PAYable"
// @Success 200 {string} string "HTML page indicating payment complete"
// @Router /payments/return [get]
func (h *BookingOrchestratorHandler) PaymentReturn(c *gin.Context) {
	uid := c.Query("uid")
	statusIndicator := c.Query("statusIndicator")

	h.logger.WithFields(logrus.Fields{
		"uid":              uid,
		"status_indicator": statusIndicator,
	}).Info("Payment return page accessed")

	// Return a simple HTML page that the WebView can detect
	// The Flutter app should intercept this URL before it loads
	html := `<!DOCTYPE html>
<html>
<head>
    <title>Payment Complete</title>
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <style>
        body { font-family: Arial, sans-serif; text-align: center; padding: 50px; background: #f5f5f5; }
        .container { background: white; padding: 40px; border-radius: 10px; max-width: 400px; margin: 0 auto; }
        .success { color: #4CAF50; font-size: 48px; }
        h1 { color: #333; }
        p { color: #666; }
    </style>
</head>
<body>
    <div class="container">
        <div class="success"></div>
        <h1>Payment Complete</h1>
        <p>Your payment has been processed successfully.</p>
        <p>You can close this window and return to the app.</p>
    </div>
</body>
</html>`

	c.Header("Content-Type", "text/html; charset=utf-8")
	c.String(http.StatusOK, html)
}

// ============================================================================
// GET MY INTENTS - GET /api/v1/booking/intents
// ============================================================================

// GetMyIntents retrieves all booking intents for the current user
// @Summary Get my booking intents
// @Description Returns all intents for the authenticated user
// @Tags Booking Orchestration
// @Produce json
// @Param Authorization header string true "Bearer token"
// @Param limit query int false "Limit results (default 20)"
// @Param offset query int false "Offset for pagination"
// @Success 200 {array} models.BookingIntent
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Router /booking/intents [get]
func (h *BookingOrchestratorHandler) GetMyIntents(c *gin.Context) {
	// Get user context from middleware
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	userID := userCtx.UserID

	// Parse pagination
	limit := 20
	offset := 0
	if l := c.Query("limit"); l != "" {
		if _, err := fmt.Sscanf(l, "%d", &limit); err != nil || limit < 1 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
	}
	if o := c.Query("offset"); o != "" {
		fmt.Sscanf(o, "%d", &offset)
	}

	// Get user's intents from service
	intents, err := h.orchestratorService.GetIntentsByUser(userID, limit, offset)
	if err != nil {
		h.logger.WithError(err).Error("Failed to get user intents")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to get intents"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"intents": intents,
		"limit":   limit,
		"offset":  offset,
	})
}

// ============================================================================
// PAYHERE WEBHOOK - POST /api/v1/payments/payhere/webhook
// ============================================================================

func (h *BookingOrchestratorHandler) PayHereWebhook(c *gin.Context) {
	var payload services.PayHereWebhookPayload
	if err := c.ShouldBind(&payload); err != nil {
		h.logger.WithError(err).Error("Failed to bind PayHere webhook payload")
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid payload"})
		return
	}

	// 1. Verify MD5 Signature
	if h.payhereService == nil {
		h.logger.Error("PayHere service not configured")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Service misconfigured"})
		return
	}

	if !h.payhereService.VerifyWebhook(payload) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Signature mismatch"})
		return
	}

	// 2. Check if Payment is Successful
	if payload.StatusCode != 2 { // 2 = Success in PayHere
		h.logger.WithFields(logrus.Fields{
			"order_id":    payload.OrderID,
			"status_code": payload.StatusCode,
		}).Warn("PayHere payment not successful")
		c.JSON(http.StatusOK, gin.H{"message": "Acknowledged unsuccessful payment"})
		return
	}

	// If OrderID starts with TRP-, confirm transport booking directly
	if strings.HasPrefix(payload.OrderID, "TRP-") {
		err := h.orchestratorService.ConfirmTransportPaymentByRef(payload.OrderID, payload.PaymentID)
		if err != nil {
			h.logger.WithError(err).Error("Failed to confirm transport booking from PayHere Webhook")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to confirm transport booking"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "Transport Booking Confirmed"})
		return
	}

	// 3. Route to Wallet TopUp or Booking Confirmation
	// Wallet top-up orders use "WAL-" prefix.
	// custom_1 carries a descriptive tag ("wallet_topup") and custom_2 carries the User UUID.
	isWalletTopUp := strings.HasPrefix(payload.OrderID, "WAL-") || payload.Custom1 == "wallet_topup"
	if isWalletTopUp {
		// Try custom_2 first (preferred — stores the actual User UUID), then fall back to custom_1
		userIDStr := payload.Custom2
		if userIDStr == "" {
			userIDStr = payload.Custom1
		}

		userID, err := uuid.Parse(userIDStr)
		if err != nil {
			h.logger.WithFields(logrus.Fields{
				"order_id": payload.OrderID,
				"custom_1": payload.Custom1,
				"custom_2": payload.Custom2,
			}).Error("PayHere Webhook: Missing or invalid UserID for Wallet TopUp (expected UUID in custom_2)")
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid or missing UserID in webhook payload"})
			return
		}

		err = h.walletService.ConfirmTopUp(userID, payload.PayHereAmount, payload.PaymentID)
		if err != nil {
			h.logger.WithError(err).WithFields(logrus.Fields{
				"order_id": payload.OrderID,
				"user_id":  userID,
				"amount":   payload.PayHereAmount,
			}).Error("Failed to confirm wallet top-up from PayHere Webhook")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to process wallet top-up"})
			return
		}

		h.logger.WithFields(logrus.Fields{
			"order_id":   payload.OrderID,
			"user_id":    userID,
			"amount":     payload.PayHereAmount,
			"payment_id": payload.PaymentID,
		}).Info("Wallet top-up confirmed via PayHere IPN")
		c.JSON(http.StatusOK, gin.H{"message": "Wallet top-up successful"})
		return
	}

	// Assume it is a Booking intent (e.g. INT-....)
	// The OrderID from PayHere is the order_id we sent, which is the intentId (full UUID).
	// Try to look up intent by payment_reference first, then by ID directly.
	var intent *models.BookingIntent

	// Try by payment_reference (e.g. "INT-d0411bcf")
	intent, err := h.orchestratorService.GetIntentByPaymentUID(payload.OrderID)
	if err != nil || intent == nil {
		// Try parsing as a UUID and looking up by ID directly
		if intentUUID, parseErr := uuid.Parse(payload.OrderID); parseErr == nil {
			intent, _ = h.orchestratorService.GetIntentByID(intentUUID)
		}
	}

	if intent == nil {
		h.logger.WithField("order_id", payload.OrderID).Warn("Intent not found for PayHere webhook")
		c.JSON(http.StatusOK, gin.H{"message": "Intent not found, maybe already processed"})
		return
	}

	// Ensure amounts match exactly
	if intent.TotalAmount != payload.PayHereAmount {
		h.logger.Error("PayHere amount mismatch with Booking Intent!")
		c.JSON(http.StatusBadRequest, gin.H{"error": "Amount mismatch"})
		return
	}

	// Confirm the booking!
	gateway := "payhere"
	_, err = h.orchestratorService.ConfirmBooking(intent.ID, intent.UserID, &payload.PaymentID, &gateway)
	if err != nil {
		h.logger.WithError(err).Error("Failed to confirm booking from PayHere Webhook")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Booking confirmation failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Booking Confirmed"})
}

// AddTransportToLoungeBooking handles adding transport to a lounge booking
// @Summary Add transport to lounge booking
// @Router /api/v1/lounge-bookings/{id}/transport [post]
func (h *BookingOrchestratorHandler) AddTransportToLoungeBooking(c *gin.Context) {
	h.addTransportToBooking(c, false)
}

// AddTransportToMasterBooking handles adding transport to a master booking
// @Summary Add transport to master booking
// @Router /api/v1/bookings/{id}/transport [post]
func (h *BookingOrchestratorHandler) AddTransportToMasterBooking(c *gin.Context) {
	h.addTransportToBooking(c, true)
}

func (h *BookingOrchestratorHandler) addTransportToBooking(c *gin.Context, isMaster bool) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	bookingID := c.Param("id")
	if bookingID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "booking id is required"})
		return
	}

	var req models.AddTransportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body: " + err.Error()})
		return
	}

	var masterID *string
	var loungeID *string

	if isMaster {
		masterID = &bookingID
	} else {
		loungeID = &bookingID
	}

	resp, err := h.orchestratorService.AddTransportToBooking(userCtx.UserID.String(), masterID, loungeID, &req)
	if err != nil {
		h.logger.WithError(err).Error("Failed to add transport to booking")
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, resp)
}

// ConfirmTransportPayment handles POST /api/v1/transport/:id/confirm-payment
func (h *BookingOrchestratorHandler) ConfirmTransportPayment(c *gin.Context) {
	transportID := c.Param("id")
	if transportID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "transport id is required"})
		return
	}

	var req struct {
		PaymentReference string `json:"payment_reference"`
		Gateway          string `json:"gateway"`
	}
	_ = c.ShouldBindJSON(&req)

	err := h.orchestratorService.ConfirmTransportPayment(transportID, req.PaymentReference)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "Transport payment confirmed successfully",
		"status":  "confirmed",
	})
}
