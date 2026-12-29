package payment_test

import (
	"testing"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
)

func TestPaymentAudit_SetAmounts(t *testing.T) {
	tests := []struct {
		expected, received float64
		want               bool
	}{
		{1500, 1500, true}, {1500, 1500.005, true}, {1500, 1499.995, true},
		{1500, 1500.5, false}, {1500, 1, false}, {1500, -1500, false},
	}
	for _, tt := range tests {
		pa := models.NewPaymentAudit(models.PaymentEventWebhookReceived, models.PaymentSourcePayableWebhook)
		assert.Equal(t, tt.want, pa.SetAmounts(tt.expected, tt.received, "LKR"), "%v vs %v", tt.expected, tt.received)
		assert.Equal(t, tt.want, *pa.AmountsMatch)
		assert.Equal(t, "LKR", *pa.Currency)
	}
}
