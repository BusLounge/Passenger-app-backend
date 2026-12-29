package handlers

import (
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/models"
)

// Test hooks: the tests live in test/, outside this package, so the few private
// pieces they check are exposed here. Do not use these outside tests.

const MaxAssistanceDraftsForTest = maxAssistanceDrafts

type BookingDetailsResponseForTest = bookingDetailsResponse

func NewAssistanceHandlerForTest(service assistanceDraftSaver, logger *logrus.Logger) *AssistanceHandler {
	return &AssistanceHandler{service: service, logger: logger}
}

func NewAppBookingHandlerForTest(assistance bookingAssistanceStore) *AppBookingHandler {
	return &AppBookingHandler{assistance: assistance}
}

func (h *AppBookingHandler) AssistanceStoreForTest() bookingAssistanceStore { return h.assistance }

func (h *AppBookingHandler) WithAssistanceRequestsForTest(b *models.MasterBooking) bookingDetailsResponse {
	return h.withAssistanceRequests(b)
}

func WriteInvalidPreOrderForTest(c *gin.Context, err error) bool { return writeInvalidPreOrder(c, err) }

func AssistanceRefundRateForTest(requestRefund bool, appRefundAmount float64) float64 {
	return assistanceRefundRate(requestRefund, appRefundAmount)
}
