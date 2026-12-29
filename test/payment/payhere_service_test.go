package payment_test

import (
	"testing"

	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
)

// Expected hashes were computed outside this code base (Python hashlib) from PayHere's
// documented formulas, so a change to either formula fails these tests.
const (
	payHereClientHash  = "9E878751E4CD8D65609E807C4E8272F0"
	payHereWebhookHash = "5F19266DDD40A0DF0BAA75C554F3A329"
)

func newTestPayHere() *services.PayHereService {
	return services.NewPayHereService("M123", "test-secret", quietLogger())
}

func TestPayHereGenerateClientHash(t *testing.T) {
	s := newTestPayHere()
	assert.Equal(t, payHereClientHash, s.GenerateClientHash("ORDER-1", 1500, "LKR"))
	// Amounts are formatted to two decimals.
	assert.Equal(t, "A450B8025C257C02EEF56ECA7BD3A25F", s.GenerateClientHash("ORDER-1", 1500.5, "LKR"))
}

func TestPayHereGenerateHash_IncludesStatusCode(t *testing.T) {
	s := newTestPayHere()
	assert.Equal(t, payHereWebhookHash, s.GenerateHash("ORDER-1", 1500, "LKR", 2))
	assert.NotEqual(t, payHereWebhookHash, s.GenerateHash("ORDER-1", 1500, "LKR", 0))
}

func TestPayHereVerifyWebhook(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(p *services.PayHereWebhookPayload)
		want   bool
	}{
		{"valid", func(p *services.PayHereWebhookPayload) {}, true},
		{"tampered amount", func(p *services.PayHereWebhookPayload) { p.PayHereAmount = 1 }, false},
		{"tampered order", func(p *services.PayHereWebhookPayload) { p.OrderID = "ORDER-2" }, false},
		{"tampered currency", func(p *services.PayHereWebhookPayload) { p.PayHereCurrency = "USD" }, false},
		{"failed payment replayed as success", func(p *services.PayHereWebhookPayload) {
			p.Md5Sig = newTestPayHere().GenerateHash("ORDER-1", 1500, "LKR", -2)
		}, false},
		{"empty signature", func(p *services.PayHereWebhookPayload) { p.Md5Sig = "" }, false},
		{"checkout hash used as signature", func(p *services.PayHereWebhookPayload) { p.Md5Sig = payHereClientHash }, false},
		{"signed with another secret", func(p *services.PayHereWebhookPayload) {
			p.Md5Sig = services.NewPayHereService("M123", "other", quietLogger()).GenerateHash("ORDER-1", 1500, "LKR", 2)
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := services.PayHereWebhookPayload{OrderID: "ORDER-1", PayHereAmount: 1500, PayHereCurrency: "LKR",
				StatusCode: 2, Md5Sig: payHereWebhookHash}
			tt.mutate(&p)
			assert.Equal(t, tt.want, newTestPayHere().VerifyWebhook(p))
		})
	}
}
