package payment_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/smarttransit/sms-auth-backend/internal/config"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Computed outside this code base (Python hashlib) from the documented formula.
const payableCheckValue = "17C5D452902842163F90AF075A25A435355714DD1D5A4A54051327F1A95590BD13DB473CC8E5C7933AD76BABCEC68D1BF6F928905C68B104539AE57336F77692"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// newTestPayable answers every gateway call with status and body, and records the request.
func newTestPayable(merchantKey string, status int, body string) (*services.PAYableService, *http.Request, *services.PAYablePaymentRequest) {
	s := services.NewPAYableService(&config.PaymentConfig{
		Environment: "sandbox", MerchantKey: merchantKey, MerchantToken: "merchant-token",
	}, quietLogger())
	gotReq, gotBody := &http.Request{}, &services.PAYablePaymentRequest{}
	s.ClientForTest().Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		*gotReq = *r
		_ = json.NewDecoder(r.Body).Decode(gotBody)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})
	return s, gotReq, gotBody
}

func testPaymentParams() *services.InitiatePaymentParams {
	return &services.InitiatePaymentParams{InvoiceID: "INV-1", Amount: "1500.00", CurrencyCode: "LKR", CustomerName: "Nimal"}
}

const payableOK = `{"status":"PENDING","uid":"u1","statusIndicator":"si","paymentPage":"https://pay.example/u1"}`

func TestPAYableGenerateCheckValue(t *testing.T) {
	s, _, _ := newTestPayable("merchant-key-123", 200, "")
	assert.Equal(t, payableCheckValue, s.GenerateCheckValue("INV-1", "1500.00", "LKR"))
	assert.NotEqual(t, payableCheckValue, s.GenerateCheckValue("INV-1", "1500.01", "LKR"))
}

func TestPAYableInitiatePayment_Success(t *testing.T) {
	s, req, body := newTestPayable("merchant-key-123", 200, payableOK)
	resp, err := s.InitiatePayment(testPaymentParams())
	require.NoError(t, err)
	assert.Equal(t, "u1", resp.UID)
	assert.Equal(t, "https://pay.example/u1", resp.PaymentPage)

	assert.Equal(t, services.PAYableEnvironmentURLs["sandbox"], req.URL.String())
	assert.Equal(t, payableCheckValue, body.CheckValue)
	assert.Equal(t, "1500.00", body.Amount)
	assert.Equal(t, "Nimal", body.CustomerFirstName)
	assert.Equal(t, ".", body.CustomerLastName, "the gateway requires a last name")
	assert.Equal(t, "LK", body.BillingAddressCountry)
	assert.NotEmpty(t, body.CustomerEmail)
	assert.NotEmpty(t, body.CustomerMobilePhone)
}

func TestPAYableInitiatePayment_Failures(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"gateway error status", 500, "boom", "status 500"},
		{"not JSON", 200, "<html>", "failed to parse response"},
		{"rejected", 200, `{"status":"error","message":"bad checkValue"}`, "bad checkValue"},
		{"no payment page", 200, `{"status":"success","uid":"u1"}`, "no payment page"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _, _ := newTestPayable("merchant-key-123", tt.status, tt.body)
			_, err := s.InitiatePayment(testPaymentParams())
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestPAYableInitiatePayment_NetworkError(t *testing.T) {
	s, _, _ := newTestPayable("merchant-key-123", 200, "")
	boom := errors.New("connection refused")
	s.ClientForTest().Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, boom })
	_, err := s.InitiatePayment(testPaymentParams())
	assert.ErrorIs(t, err, boom)
}

func TestPAYableInitiatePayment_NotConfigured(t *testing.T) {
	s, req, _ := newTestPayable("", 200, payableOK)
	assert.False(t, s.IsConfigured())
	_, err := s.InitiatePayment(testPaymentParams())
	assert.ErrorContains(t, err, "not configured")
	assert.Nil(t, req.URL, "the gateway must not be called")
}

func TestPAYableInitiatePayment_ShortMerchantKeyDoesNotPanic(t *testing.T) {
	s, _, _ := newTestPayable("short", 200, payableOK)
	assert.NotPanics(t, func() { _, _ = s.InitiatePayment(testPaymentParams()) })
}

func TestPAYableCheckStatus(t *testing.T) {
	raw := `{"status":200,"data":{"statusMessage":"SUCCESS","payableAmount":"1500.00","invoiceNo":"INV-1"}}`
	s, req, _ := newTestPayable("merchant-key-123", 200, raw)
	resp, gotRaw, err := s.CheckStatusWithRawResponse("u1", "si")
	require.NoError(t, err)
	assert.Equal(t, raw, gotRaw)
	assert.Equal(t, "SUCCESS", resp.GetPaymentStatus())
	assert.Equal(t, services.PAYableEnvironmentURLs["sandbox"]+"/check-status", req.URL.String())

	s, _, _ = newTestPayable("merchant-key-123", 200, "<html>")
	_, gotRaw, err = s.CheckStatusWithRawResponse("u1", "si")
	assert.Error(t, err)
	assert.Equal(t, "<html>", gotRaw, "the raw body is kept for the audit log")
}

func TestPAYableStatusResponse_NestedDataWinsOverLegacyFields(t *testing.T) {
	r := services.PAYableStatusResponse{PaymentStatus: "PENDING", Amount: "1", InvoiceID: "old", TransactionID: "t0", CurrencyCode: "USD", CardType: "X"}
	assert.Equal(t, "PENDING", r.GetPaymentStatus())
	assert.Equal(t, "1", r.GetAmount())

	r.Data = &services.PAYableStatusData{}
	assert.Equal(t, "PENDING", r.GetPaymentStatus(), "empty nested values fall back")

	r.Data = &services.PAYableStatusData{StatusMessage: "SUCCESS", PayableAmount: "1500.00", InvoiceNo: "INV-1",
		PayableTransactionID: "t1", PayableCurrency: "LKR", PaymentScheme: "VISA"}
	assert.Equal(t, "SUCCESS", r.GetPaymentStatus())
	assert.Equal(t, "1500.00", r.GetAmount())
	assert.Equal(t, "INV-1", r.GetInvoiceID())
	assert.Equal(t, "t1", r.GetTransactionID())
	assert.Equal(t, "LKR", r.GetCurrency())
	assert.Equal(t, "VISA", r.GetCardType())
}

func TestPAYableVerifyWebhook(t *testing.T) {
	s, _, _ := newTestPayable("merchant-key-123", 200, "")
	p, err := s.VerifyWebhook([]byte(`{"uid":"u1","invoiceId":"INV-1","paymentStatus":"success"}`))
	require.NoError(t, err)
	assert.True(t, s.IsPaymentSuccessful(p), "status is case-insensitive")

	for _, body := range []string{`{`, `{}`, `{"uid":"u1"}`, `{"invoiceId":"INV-1"}`} {
		_, err := s.VerifyWebhook([]byte(body))
		assert.Error(t, err, body)
	}
	for _, status := range []string{"", "FAILED", "PENDING", "CANCELLED"} {
		assert.False(t, s.IsPaymentSuccessful(&services.PAYableWebhookPayload{PaymentStatus: status}), status)
	}
}

func TestPAYableSplitName(t *testing.T) {
	s, _, _ := newTestPayable("merchant-key-123", 200, "")
	for in, want := range map[string][2]string{
		"": {"Customer", ""}, "  ": {"Customer", ""}, "Nimal": {"Nimal", ""},
		"Nimal Perera": {"Nimal", "Perera"}, " Nimal  de  Silva ": {"Nimal", "de Silva"},
	} {
		first, last := s.SplitNameForTest(in)
		assert.Equal(t, want, [2]string{first, last}, "%q", in)
	}
}
