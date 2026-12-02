package models

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestActiveTrip_Lifecycle(t *testing.T) {
	a := ActiveTrip{Status: ActiveTripStatusNotStarted}
	assert.Zero(t, a.GetTripDuration())

	a.StartTrip()
	assert.Equal(t, ActiveTripStatusInTransit, a.Status)
	assert.NotNil(t, a.ActualDepartureTime)

	a.ArriveAtStop("s1")
	a.ArriveAtStop("s2")
	a.ArriveAtStop("s1")
	assert.Equal(t, ActiveTripStatusAtStop, a.Status)
	assert.Equal(t, UUIDArray{"s1", "s2"}, a.StopsCompleted, "a stop is recorded once")

	a.DepartFromStop(ptr("s3"))
	assert.Equal(t, ActiveTripStatusInTransit, a.Status)
	assert.Equal(t, "s3", *a.NextStopID)
	assert.True(t, a.IsActive())

	a.CompleteTrip()
	assert.False(t, a.IsActive())
	assert.NotNil(t, a.ActualArrivalTime)
}

func TestActiveTrip_DurationUsesArrivalTime(t *testing.T) {
	start := day(2026, 1, 5)
	a := ActiveTrip{ActualDepartureTime: &start, ActualArrivalTime: ptr(start.Add(3 * time.Hour))}
	assert.Equal(t, 3*time.Hour, a.GetTripDuration())
}

func TestActiveTrip_Location(t *testing.T) {
	var a ActiveTrip
	assert.False(t, a.HasLocation())

	a.UpdateLocation(6.9, 79.8, ptr(40.0), nil)
	assert.True(t, a.HasLocation())
	assert.False(t, a.IsLocationStale(time.Minute))

	a.LastLocationUpdate = ptr(time.Now().Add(-2 * time.Minute))
	assert.True(t, a.IsLocationStale(time.Minute))
}
