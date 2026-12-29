package database

// Test hooks: the tests live in test/, outside this package, so the few private
// pieces they check are exposed here. Do not use these outside tests.

type AssistanceCancelScopeForTest = assistanceCancelScope

const (
	AssistanceScopeBookingForTest       = assistanceScopeBooking
	AssistanceScopeBusLegForTest        = assistanceScopeBusLeg
	AssistanceScopeLoungeBookingForTest = assistanceScopeLoungeBooking
)

func (s assistanceCancelScope) ConditionForTest() (string, error) { return s.condition() }

func (a *AssistanceCancellation) AddForTest(b AssistanceCancellation) { a.add(b) }
