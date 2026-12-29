package booking_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func busReq(seats int) *models.BusIntentRequest {
	return &models.BusIntentRequest{Seats: make([]models.BusIntentSeatRequest, seats)}
}

func loungeReq(guests int) *models.LoungeIntentRequest {
	return &models.LoungeIntentRequest{Guests: make([]models.LoungeIntentGuestRequest, guests)}
}

func TestCreateBookingIntentRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		req     models.CreateBookingIntentRequest
		wantErr string
	}{
		{"bus only", models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(1)}, ""},
		{"bus only without bus", models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly}, "bus data is required"},
		{"bus only with lounge", models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(1), TransitLounge: loungeReq(1)}, "lounge data should not"},
		{"lounge only", models.CreateBookingIntentRequest{IntentType: models.IntentTypeLoungeOnly, PreTripLounge: loungeReq(1)}, ""},
		{"lounge only with bus", models.CreateBookingIntentRequest{IntentType: models.IntentTypeLoungeOnly, Bus: busReq(1)}, "bus data should not"},
		{"lounge only without lounge", models.CreateBookingIntentRequest{IntentType: models.IntentTypeLoungeOnly}, "at least one lounge"},
		{"combined", models.CreateBookingIntentRequest{IntentType: models.IntentTypeCombined, Bus: busReq(1), PostTripLounge: loungeReq(1)}, ""},
		{"combined without bus", models.CreateBookingIntentRequest{IntentType: models.IntentTypeCombined, PostTripLounge: loungeReq(1)}, "bus data is required"},
		{"combined without lounge", models.CreateBookingIntentRequest{IntentType: models.IntentTypeCombined, Bus: busReq(1)}, "at least one lounge"},
		{"transport only", models.CreateBookingIntentRequest{IntentType: "transport_only"}, ""},
		{"unknown type", models.CreateBookingIntentRequest{IntentType: "plane"}, "invalid intent_type"},
		{"no seats", models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(0)}, "at least one seat"},
		{"ten seats", models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(10)}, ""},
		{"eleven seats", models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(11)}, "maximum 10"},
		{"no return seats", models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(1), ReturnBus: busReq(0)}, "return trip"},
		{"eleven return seats", models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(1), ReturnBus: busReq(11)}, "return trip"},
		{"pre lounge without guests", models.CreateBookingIntentRequest{IntentType: models.IntentTypeLoungeOnly, PreTripLounge: loungeReq(0)}, "pre-trip"},
		{"post lounge without guests", models.CreateBookingIntentRequest{IntentType: models.IntentTypeLoungeOnly, PostTripLounge: loungeReq(0)}, "post-trip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.req.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tt.wantErr)
			}
		})
	}
}

func TestCreateBookingIntentRequest_Validate_PrimarySeat(t *testing.T) {
	r := models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(2), ReturnBus: busReq(2)}
	require.NoError(t, r.Validate())
	assert.True(t, r.Bus.Seats[0].IsPrimary)
	assert.True(t, r.ReturnBus.Seats[0].IsPrimary)

	r = models.CreateBookingIntentRequest{IntentType: models.IntentTypeBusOnly, Bus: busReq(2)}
	r.Bus.Seats[1].IsPrimary = true
	require.NoError(t, r.Validate())
	assert.False(t, r.Bus.Seats[0].IsPrimary, "an explicit primary is kept")
}

func TestBookingIntent_StateGuards(t *testing.T) {
	all := []models.BookingIntentStatus{models.IntentStatusHeld, models.IntentStatusPaymentPending, models.IntentStatusConfirming,
		models.IntentStatusConfirmed, models.IntentStatusExpired, models.IntentStatusCancelled, models.IntentStatusConfirmationFailed,
		models.IntentStatusRefundInitiated, models.IntentStatusRefunded}
	for _, status := range all {
		open := status == models.IntentStatusHeld || status == models.IntentStatusPaymentPending
		live := models.BookingIntent{Status: status, ExpiresAt: time.Now().Add(time.Hour)}
		assert.Equal(t, open, live.CanConfirm(), status)
		assert.Equal(t, open, live.CanInitiatePayment(), status)

		dead := models.BookingIntent{Status: status, ExpiresAt: time.Now().Add(-time.Second)}
		assert.True(t, dead.IsExpired())
		assert.False(t, dead.CanConfirm(), status)
		assert.False(t, dead.CanInitiatePayment(), status)
	}
}

func leg(lt models.BookingIntentLegType, js string) models.BookingIntentLeg {
	return models.BookingIntentLeg{LegType: lt, LegIntent: json.RawMessage(js)}
}

func TestBookingIntent_LegAccessors(t *testing.T) {
	lounge := func(id string) string { return fmt.Sprintf(`{"lounge_id":%q}`, id) }
	i := models.BookingIntent{Legs: []models.BookingIntentLeg{
		leg(models.LegTypeBusOutbound, `{"scheduled_trip_id":"out"}`),
		leg(models.LegTypeBusReturn, `{"scheduled_trip_id":"ret"}`),
		leg(models.LegTypeLoungePreOutbound, lounge("pre")),
		leg(models.LegTypeLoungePreReturn, lounge("pre-ret")),
		leg(models.LegTypeTransitLounge, lounge("transit")),
		leg(models.LegTypeLoungePostOutbound, lounge("post")),
		leg(models.LegTypeLoungePostReturn, lounge("post-ret")),
		leg(models.LegTypeTransport, `[{"vehicle_type":"tuk"},{"vehicle_type":"van"}]`),
	}}

	bus := i.GetBusIntent()
	require.NotNil(t, bus)
	assert.Equal(t, "out", bus.ScheduledTripID)
	require.NotNil(t, bus.ReturnTrip)
	assert.Equal(t, "ret", bus.ReturnTrip.ScheduledTripID)

	pre := i.GetPreTripLoungeIntent()
	assert.Equal(t, "pre", pre.LoungeID)
	assert.Equal(t, "pre-ret", pre.ReturnLounge.LoungeID)
	assert.Equal(t, "transit", i.GetTransitLoungeIntent().LoungeID)
	post := i.GetPostTripLoungeIntent()
	assert.Equal(t, "post", post.LoungeID)
	assert.Equal(t, "post-ret", post.ReturnLounge.LoungeID)

	transports := i.GetTransportIntents()
	require.Len(t, transports, 2)
	assert.Equal(t, "van", transports[1].VehicleType)
}

func TestBookingIntent_LegAccessors_MissingOrMalformed(t *testing.T) {
	for name, i := range map[string]models.BookingIntent{
		"no legs":   {},
		"malformed": {Legs: []models.BookingIntentLeg{leg(models.LegTypeBusOutbound, `{`), leg(models.LegTypeLoungePreOutbound, `{`), leg(models.LegTypeTransport, `{`)}},
	} {
		assert.Nil(t, i.GetBusIntent(), name)
		assert.Nil(t, i.GetReturnBusIntent(), name)
		assert.Nil(t, i.GetPreTripLoungeIntent(), name)
		assert.Nil(t, i.GetTransitLoungeIntent(), name)
		assert.Nil(t, i.GetPostTripLoungeIntent(), name)
		assert.Empty(t, i.GetTransportIntents(), name)
	}
}

func TestJSONBPayloads_RoundTrip(t *testing.T) {
	in := models.PricingSnapshot{BusFare: 100, PreLoungeFare: 50}
	v, err := in.Value()
	require.NoError(t, err)
	var out models.PricingSnapshot
	require.NoError(t, out.Scan(v))
	assert.Equal(t, in, out)

	require.NoError(t, out.Scan(nil))
	assert.Equal(t, models.PricingSnapshot{}, out)
	assert.Error(t, out.Scan(42))
}

func TestTransportIntentPayloads_ScanAndValue(t *testing.T) {
	v, err := models.TransportIntentPayloads{}.Value()
	require.NoError(t, err)
	assert.Nil(t, v, "an empty list is stored as NULL")

	var p models.TransportIntentPayloads
	require.NoError(t, p.Scan(`[{"vehicle_type":"van"}]`))
	require.Len(t, p, 1)
	require.NoError(t, p.Scan([]byte(`[{"vehicle_type":"van"},{"vehicle_type":"tuk"}]`)))
	assert.Len(t, p, 2)
	require.NoError(t, p.Scan(nil))
	assert.Empty(t, p)
	assert.Error(t, p.Scan(42))
}
