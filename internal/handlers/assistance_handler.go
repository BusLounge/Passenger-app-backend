package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/middleware"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
)

// maxAssistanceDrafts caps the request size: at most 10 seats per bus leg, a
// few legs and lounge visits.
const maxAssistanceDrafts = 100

// assistanceDraftSaver is the service call the handler needs.
type assistanceDraftSaver interface {
	SaveDrafts(intentID, userID uuid.UUID, inputs []models.AssistanceDraftInput) (*models.SaveAssistanceDraftsResponse, error)
}

// AssistanceHandler handles the passenger's special assistance endpoints.
type AssistanceHandler struct {
	service assistanceDraftSaver
	logger  *logrus.Logger
}

// NewAssistanceHandler creates a new AssistanceHandler
func NewAssistanceHandler(service *services.AssistanceDraftService, logger *logrus.Logger) *AssistanceHandler {
	return &AssistanceHandler{service: service, logger: logger}
}

// SaveAssistanceDrafts replaces the assistance drafts of a booking intent
// @Summary Save assistance drafts on a booking intent
// @Description Replaces the intent's special assistance drafts with the list sent (an empty list removes them all).
// @Description Bus drafts are priced from the bus owner's active tier and added to the intent total as bus_assistance_fare.
// @Description For each lounge visit, the number of lounge drafts must equal the quantity of its Special Assistance pre-order.
// @Description Call after the lounge calls and before initiate-payment.
// @Tags Booking Orchestration
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param intent_id path string true "Intent ID"
// @Param request body []models.AssistanceDraftInput true "Drafts (replace the existing ones)"
// @Success 200 {object} models.SaveAssistanceDraftsResponse
// @Failure 400 {object} map[string]interface{} "Malformed body"
// @Failure 403 {object} map[string]interface{} "Intent belongs to another user"
// @Failure 404 {object} map[string]interface{} "Intent not found"
// @Failure 409 {object} map[string]interface{} "Intent not held or payment_pending, or payment amount would change"
// @Failure 422 {object} map[string]interface{} "A draft failed validation"
// @Router /booking/intent/{intent_id}/assistance [put]
func (h *AssistanceHandler) SaveAssistanceDrafts(c *gin.Context) {
	userCtx, exists := middleware.GetUserContext(c)
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not authenticated"})
		return
	}

	intentID, err := uuid.Parse(c.Param("intent_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid intent_id"})
		return
	}

	// The body is a JSON array of drafts. Decoding into a slice rejects null and
	// objects; an empty array removes all drafts.
	var inputs []models.AssistanceDraftInput
	raw, err := c.GetRawData()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "could not read request body"})
		return
	}
	if err := json.Unmarshal(raw, &inputs); err != nil || inputs == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "request body must be a JSON array of drafts"})
		return
	}
	if len(inputs) > maxAssistanceDrafts {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "too many drafts", "code": "TOO_MANY_DRAFTS"})
		return
	}

	response, err := h.service.SaveDrafts(intentID, userCtx.UserID, inputs)
	if err != nil {
		var aerr *services.AssistanceError
		if errors.As(err, &aerr) {
			c.JSON(aerr.Status, gin.H{"error": aerr.Message, "code": aerr.Code})
			return
		}
		h.logger.WithError(err).WithField("intent_id", intentID).Error("Failed to save assistance drafts")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save assistance drafts"})
		return
	}

	c.JSON(http.StatusOK, response)
}
