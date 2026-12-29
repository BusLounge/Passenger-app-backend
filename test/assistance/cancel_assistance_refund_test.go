package assistance_test

import (
	"testing"

	"github.com/smarttransit/sms-auth-backend/internal/handlers"
)

func TestAssistanceRefundRate(t *testing.T) {
	cases := []struct {
		name            string
		requestRefund   bool
		appRefundAmount float64
		want            float64
	}{
		{"app sends the fare refund: assistance added at 90%", true, 900, 0.90},
		{"no refund requested: nothing added", false, 900, 0},
		{"no refund_amount sent: the 90% of the total already covers it", true, 0, 0},
		{"negative refund_amount is treated as not sent", true, -50, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := handlers.AssistanceRefundRateForTest(tc.requestRefund, tc.appRefundAmount); got != tc.want {
				t.Errorf("assistanceRefundRate(%v, %v) = %v, want %v", tc.requestRefund, tc.appRefundAmount, got, tc.want)
			}
		})
	}
}
