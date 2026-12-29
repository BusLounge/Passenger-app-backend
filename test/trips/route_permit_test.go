package trips_test

import (
	"testing"
	"time"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
)

func TestRoutePermit_IsValid(t *testing.T) {
	now := time.Now()
	p := models.RoutePermit{Status: models.VerificationVerified, IssueDate: now.Add(-time.Hour), ExpiryDate: now.Add(time.Hour)}
	assert.True(t, p.IsValid())

	expired := p
	expired.ExpiryDate = now.Add(-time.Minute)
	assert.False(t, expired.IsValid())

	notStarted := p
	notStarted.IssueDate = now.Add(time.Minute)
	assert.False(t, notStarted.IsValid())

	unverified := p
	unverified.Status = "pending"
	assert.False(t, unverified.IsValid())
}

func TestRoutePermit_IsExpiringSoon(t *testing.T) {
	const d = 24 * time.Hour
	for offset, want := range map[time.Duration]bool{-2 * d: false, 2 * d: true, 29 * d: true, 40 * d: false} {
		p := models.RoutePermit{ExpiryDate: time.Now().Add(offset)}
		assert.Equal(t, want, p.IsExpiringSoon(), offset.String())
	}
}

func TestRoutePermit_IsExpiringSoon_LastDay(t *testing.T) {
	p := models.RoutePermit{ExpiryDate: time.Now().Add(12 * time.Hour)}
	assert.True(t, p.IsExpiringSoon())
}

func TestCreateRoutePermitRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(r *models.CreateRoutePermitRequest)
		wantErr string
	}{
		{"valid", func(r *models.CreateRoutePermitRequest) {}, ""},
		{"no permit number", func(r *models.CreateRoutePermitRequest) { r.PermitNumber = "" }, "permit_number"},
		{"no bus registration", func(r *models.CreateRoutePermitRequest) { r.BusRegistrationNumber = "" }, "bus_registration_number"},
		{"no route", func(r *models.CreateRoutePermitRequest) { r.MasterRouteID = "" }, "master_route_id"},
		{"zero fare", func(r *models.CreateRoutePermitRequest) { r.ApprovedFare = 0 }, "approved_fare"},
		{"bad from", func(r *models.CreateRoutePermitRequest) { r.ValidityFrom = "x" }, "validity_from"},
		{"bad to", func(r *models.CreateRoutePermitRequest) { r.ValidityTo = "x" }, "validity_to"},
		{"reversed", func(r *models.CreateRoutePermitRequest) { r.ValidityTo = "2025-01-01" }, "after validity_from"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := models.CreateRoutePermitRequest{PermitNumber: "P1", BusRegistrationNumber: "NB-1234", MasterRouteID: "m1",
				ApprovedFare: 100, ValidityFrom: "2026-01-01", ValidityTo: "2026-12-31"}
			tt.mutate(&r)
			err := r.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tt.wantErr)
			}
		})
	}
}

func TestSplitAndTrim(t *testing.T) {
	assert.Equal(t, []string{"a", "b c", "d"}, models.SplitAndTrimForTest(" a, b c ,,d", ","))
	assert.Empty(t, models.SplitAndTrimForTest("", ","))
}
