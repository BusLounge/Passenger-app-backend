package models

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func busReq(seats int) *BusIntentRequest {
	return &BusIntentRequest{Seats: make([]BusIntentSeatRequest, seats)}
}

func loungeReq(guests int) *LoungeIntentRequest {
	return &LoungeIntentRequest{Guests: make([]LoungeIntentGuestRequest, guests)}
}

func TestCreateBookingIntentRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		req     CreateBookingIntentRequest
		wantErr string
	}{
		{"bus only", CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(1)}, ""},
		{"bus only without bus", CreateBookingIntentRequest{IntentType: IntentTypeBusOnly}, "bus data is required"},
		{"bus only with lounge", CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(1), TransitLounge: loungeReq(1)}, "lounge data should not"},
		{"lounge only", CreateBookingIntentRequest{IntentType: IntentTypeLoungeOnly, PreTripLounge: loungeReq(1)}, ""},
		{"lounge only with bus", CreateBookingIntentRequest{IntentType: IntentTypeLoungeOnly, Bus: busReq(1)}, "bus data should not"},
		{"lounge only without lounge", CreateBookingIntentRequest{IntentType: IntentTypeLoungeOnly}, "at least one lounge"},
		{"combined", CreateBookingIntentRequest{IntentType: IntentTypeCombined, Bus: busReq(1), PostTripLounge: loungeReq(1)}, ""},
		{"combined without bus", CreateBookingIntentRequest{IntentType: IntentTypeCombined, PostTripLounge: loungeReq(1)}, "bus data is required"},
		{"combined without lounge", CreateBookingIntentRequest{IntentType: IntentTypeCombined, Bus: busReq(1)}, "at least one lounge"},
		{"transport only", CreateBookingIntentRequest{IntentType: "transport_only"}, ""},
		{"unknown type", CreateBookingIntentRequest{IntentType: "plane"}, "invalid intent_type"},
		{"no seats", CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(0)}, "at least one seat"},
		{"ten seats", CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(10)}, ""},
		{"eleven seats", CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(11)}, "maximum 10"},
		{"no return seats", CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(1), ReturnBus: busReq(0)}, "return trip"},
		{"eleven return seats", CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(1), ReturnBus: busReq(11)}, "return trip"},
		{"pre lounge without guests", CreateBookingIntentRequest{IntentType: IntentTypeLoungeOnly, PreTripLounge: loungeReq(0)}, "pre-trip"},
		{"post lounge without guests", CreateBookingIntentRequest{IntentType: IntentTypeLoungeOnly, PostTripLounge: loungeReq(0)}, "post-trip"},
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
	r := CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(2), ReturnBus: busReq(2)}
	require.NoError(t, r.Validate())
	assert.True(t, r.Bus.Seats[0].IsPrimary)
	assert.True(t, r.ReturnBus.Seats[0].IsPrimary)

	r = CreateBookingIntentRequest{IntentType: IntentTypeBusOnly, Bus: busReq(2)}
	r.Bus.Seats[1].IsPrimary = true
	require.NoError(t, r.Validate())
	assert.False(t, r.Bus.Seats[0].IsPrimary, "an explicit primary is kept")
}

func TestBookingIntent_StateGuards(t *testing.T) {
	all := []BookingIntentStatus{IntentStatusHeld, IntentStatusPaymentPending, IntentStatusConfirming,
		IntentStatusConfirmed, IntentStatusExpired, IntentStatusCancelled, IntentStatusConfirmationFailed,
		IntentStatusRefundInitiated, IntentStatusRefunded}
	for _, status := range all {
		open := status == IntentStatusHeld || status == IntentStatusPaymentPending
		live := BookingIntent{Status: status, ExpiresAt: time.Now().Add(time.Hour)}
		assert.Equal(t, open, live.CanConfirm(), status)
		assert.Equal(t, open, live.CanInitiatePayment(), status)

		dead := BookingIntent{Status: status, ExpiresAt: time.Now().Add(-time.Second)}
		assert.True(t, dead.IsExpired())
		assert.False(t, dead.CanConfirm(), status)
		assert.False(t, dead.CanInitiatePayment(), status)
	}
}

func leg(lt BookingIntentLegType, js string) BookingIntentLeg {
	return BookingIntentLeg{LegType: lt, LegIntent: json.RawMessage(js)}
}

func TestBookingIntent_LegAccessors(t *testing.T) {
	lounge := func(id string) string { return fmt.Sprintf(`{"lounge_id":%q}`, id) }
	i := BookingIntent{Legs: []BookingIntentLeg{
		leg(LegTypeBusOutbound, `{"scheduled_trip_id":"out"}`),
		leg(LegTypeBusReturn, `{"scheduled_trip_id":"ret"}`),
		leg(LegTypeLoungePreOutbound, lounge("pre")),
		leg(LegTypeLoungePreReturn, lounge("pre-ret")),
		leg(LegTypeTransitLounge, lounge("transit")),
		leg(LegTypeLoungePostOutbound, lounge("post")),
		leg(LegTypeLoungePostReturn, lounge("post-ret")),
		leg(LegTypeTransport, `[{"vehicle_type":"tuk"},{"vehicle_type":"van"}]`),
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
	for name, i := range map[string]BookingIntent{
		"no legs":   {},
		"malformed": {Legs: []BookingIntentLeg{leg(LegTypeBusOutbound, `{`), leg(LegTypeLoungePreOutbound, `{`), leg(LegTypeTransport, `{`)}},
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
	in := PricingSnapshot{BusFare: 100, PreLoungeFare: 50}
	v, err := in.Value()
	require.NoError(t, err)
	var out PricingSnapshot
	require.NoError(t, out.Scan(v))
	assert.Equal(t, in, out)

	require.NoError(t, out.Scan(nil))
	assert.Equal(t, PricingSnapshot{}, out)
	assert.Error(t, out.Scan(42))
}

func TestTransportIntentPayloads_ScanAndValue(t *testing.T) {
	v, err := TransportIntentPayloads{}.Value()
	require.NoError(t, err)
	assert.Nil(t, v, "an empty list is stored as NULL")

	var p TransportIntentPayloads
	require.NoError(t, p.Scan(`[{"vehicle_type":"van"}]`))
	require.Len(t, p, 1)
	require.NoError(t, p.Scan([]byte(`[{"vehicle_type":"van"},{"vehicle_type":"tuk"}]`)))
	assert.Len(t, p, 2)
	require.NoError(t, p.Scan(nil))
	assert.Empty(t, p)
	assert.Error(t, p.Scan(42))
}
