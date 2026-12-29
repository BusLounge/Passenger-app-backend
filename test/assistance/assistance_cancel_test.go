package assistance_test

import (
	"strings"
	"testing"

	"github.com/smarttransit/sms-auth-backend/internal/database"
)

func TestAssistanceCancelScopeCondition(t *testing.T) {
	cases := []struct {
		scope   database.AssistanceCancelScopeForTest
		mustUse []string
	}{
		{database.AssistanceScopeBookingForTest, []string{"ar.booking_id = $1::uuid", "lb.master_booking_id = $1::uuid", "bb.booking_id = $1::uuid"}},
		{database.AssistanceScopeBusLegForTest, []string{"bbs.bus_booking_id::text = $1", "bb.booking_id::text = $1"}},
		{database.AssistanceScopeLoungeBookingForTest, []string{"ar.lounge_booking_id::text = $1"}},
	}
	for _, tc := range cases {
		cond, err := tc.scope.ConditionForTest()
		if err != nil {
			t.Fatalf("scope %d: unexpected error %v", tc.scope, err)
		}
		for _, part := range tc.mustUse {
			if !strings.Contains(cond, part) {
				t.Errorf("scope %d: condition does not contain %q", tc.scope, part)
			}
		}
	}

	if _, err := database.AssistanceCancelScopeForTest(99).ConditionForTest(); err == nil {
		t.Error("unknown scope: want an error, got none")
	}
}

func TestAssistanceCancellationAdd(t *testing.T) {
	a := database.AssistanceCancellation{Cancelled: 1, BusPricePaid: 125}
	a.AddForTest(database.AssistanceCancellation{Cancelled: 2, BusPricePaid: 75.5})
	if a.Cancelled != 3 || a.BusPricePaid != 200.5 {
		t.Errorf("got %+v, want 3 cancelled and 200.5", a)
	}
}
