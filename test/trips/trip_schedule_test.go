package trips_test

import (
	"testing"
	"time"

	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

func day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func TestIsValidForDate_Daily(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceDaily}
	assert.True(t, s.IsValidForDate(day(2026, 1, 5)))

	s.IsActive = false
	assert.False(t, s.IsValidForDate(day(2026, 1, 5)))
}

func TestIsValidForDate_ValidityRange(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceDaily,
		ValidFrom: day(2026, 1, 10), ValidUntil: ptr(day(2026, 1, 20))}
	assert.False(t, s.IsValidForDate(day(2026, 1, 9)))
	assert.True(t, s.IsValidForDate(day(2026, 1, 10)))
	assert.True(t, s.IsValidForDate(day(2026, 1, 20)))
	assert.False(t, s.IsValidForDate(day(2026, 1, 21)))
}

func TestIsValidForDate_LastDayWithTimeOfDay(t *testing.T) {
	// Trip generation passes time.Now()-based dates, which carry a time of day.
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceDaily, ValidUntil: ptr(day(2026, 1, 20))}
	assert.True(t, s.IsValidForDate(day(2026, 1, 20).Add(18*time.Hour)))
}

func TestIsValidForDate_Weekly(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceWeekly, RecurrenceDays: "0, 1,5"}
	assert.True(t, s.IsValidForDate(day(2026, 1, 4)))  // Sunday
	assert.True(t, s.IsValidForDate(day(2026, 1, 5)))  // Monday
	assert.False(t, s.IsValidForDate(day(2026, 1, 6))) // Tuesday
	assert.True(t, s.IsValidForDate(day(2026, 1, 9)))  // Friday

	s.RecurrenceDays = "1,x"
	assert.False(t, s.IsValidForDate(day(2026, 1, 5)), "unparseable days never match")
	s.RecurrenceDays = ""
	assert.False(t, s.IsValidForDate(day(2026, 1, 5)))
}

func TestIsValidForDate_Interval(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceInterval,
		RecurrenceInterval: ptr(3), CreatedAt: day(2026, 1, 10)}
	assert.True(t, s.IsValidForDate(day(2026, 1, 10)))
	assert.False(t, s.IsValidForDate(day(2026, 1, 11)))
	assert.True(t, s.IsValidForDate(day(2026, 1, 13)))
	assert.False(t, s.IsValidForDate(day(2026, 1, 7)), "before creation")

	s.RecurrenceInterval = nil
	assert.False(t, s.IsValidForDate(day(2026, 1, 10)))
	s.RecurrenceInterval = ptr(0)
	assert.False(t, s.IsValidForDate(day(2026, 1, 10)))
}

func TestIsValidForDate_IntervalCountsCalendarDays(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceInterval,
		RecurrenceInterval: ptr(2), CreatedAt: day(2026, 1, 10).Add(15 * time.Hour)}
	assert.True(t, s.IsValidForDate(day(2026, 1, 12)), "two calendar days after creation")
}

func TestIsValidForDate_IntervalDayBeforeCreation(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceInterval,
		RecurrenceInterval: ptr(2), CreatedAt: day(2026, 1, 10).Add(15 * time.Hour)}
	assert.False(t, s.IsValidForDate(day(2026, 1, 9).Add(18*time.Hour)))
}

func TestIsValidForDate_SpecificDates(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceSpecificDates, SpecificDates: ptr("2026-01-05, 2026-01-09")}
	assert.True(t, s.IsValidForDate(day(2026, 1, 9).Add(13*time.Hour)))
	assert.False(t, s.IsValidForDate(day(2026, 1, 6)))
	s.SpecificDates = nil
	assert.False(t, s.IsValidForDate(day(2026, 1, 5)))
}

func TestIsValidForDate_UnknownRecurrence(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: "monthly"}
	assert.False(t, s.IsValidForDate(day(2026, 1, 5)))
}

// A far-future ValidFrom makes GetNextOccurrences independent of the current time.
var futureStart = day(2100, 1, 1) // a Friday

func TestGetNextOccurrences_Daily(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceDaily, ValidFrom: futureStart}
	assert.Equal(t, []time.Time{day(2100, 1, 1), day(2100, 1, 2), day(2100, 1, 3)}, s.GetNextOccurrences(3))
}

func TestGetNextOccurrences_Weekly(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceWeekly, RecurrenceDays: "1", ValidFrom: futureStart}
	assert.Equal(t, []time.Time{day(2100, 1, 4), day(2100, 1, 11)}, s.GetNextOccurrences(2))
}

func TestGetNextOccurrences_StopsAtValidUntil(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceDaily, ValidFrom: futureStart, ValidUntil: ptr(day(2100, 1, 2))}
	assert.Len(t, s.GetNextOccurrences(7), 2)
}

func TestGetNextOccurrences_InactiveHasNone(t *testing.T) {
	s := models.TripSchedule{RecurrenceType: models.RecurrenceDaily, ValidFrom: futureStart}
	assert.Empty(t, s.GetNextOccurrences(7))
}

func TestGetNextOccurrences_Interval(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceInterval, RecurrenceInterval: ptr(3),
		CreatedAt: day(2099, 12, 30), ValidFrom: futureStart}
	assert.Equal(t, []time.Time{day(2100, 1, 2), day(2100, 1, 5)}, s.GetNextOccurrences(2))

	s.CreatedAt = day(2099, 12, 29) // exactly one interval before the start
	assert.Equal(t, []time.Time{day(2100, 1, 1)}, s.GetNextOccurrences(1))
}

func TestGetNextOccurrences_IntervalStopsAtValidUntil(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceInterval, RecurrenceInterval: ptr(3),
		CreatedAt: futureStart, ValidFrom: futureStart, ValidUntil: ptr(day(2100, 1, 2))}
	assert.Len(t, s.GetNextOccurrences(7), 1)
}

func TestGetNextOccurrences_ZeroIntervalDoesNotPanic(t *testing.T) {
	s := models.TripSchedule{IsActive: true, RecurrenceType: models.RecurrenceInterval, RecurrenceInterval: ptr(0),
		CreatedAt: futureStart, ValidFrom: futureStart}
	assert.NotPanics(t, func() { assert.Empty(t, s.GetNextOccurrences(1)) })
}

func TestIntAndDateSliceConversion(t *testing.T) {
	assert.Equal(t, "", models.IntSliceToString(nil))
	assert.Equal(t, "1,2,3", models.IntSliceToString([]int{1, 2, 3}))
	ints, err := models.StringToIntSlice(" 1, 2,,3 ")
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 3}, ints)
	_, err = models.StringToIntSlice("1,a")
	assert.Error(t, err)

	dates := []time.Time{day(2026, 1, 5), day(2026, 2, 1)}
	assert.Equal(t, "2026-01-05,2026-02-01", models.DateSliceToString(dates))
	got, err := models.StringToDateSlice("2026-01-05, 2026-02-01")
	require.NoError(t, err)
	assert.Equal(t, dates, got)
	_, err = models.StringToDateSlice("05/01/2026")
	assert.Error(t, err)
}

func TestCalculateDurationMinutes(t *testing.T) {
	tests := []struct {
		name, dep, arr string
		overnight      bool
		want           int
		wantErr        bool
	}{
		{"same day", "08:00", "11:30", false, 210, false},
		{"with seconds", "08:00:00", "09:00:00", false, 60, false},
		{"mixed formats", "08:00", "09:15:00", false, 75, false},
		{"overnight", "22:00", "05:00", true, 420, false},
		{"arrival before departure", "10:00", "09:00", false, 0, true},
		{"zero duration", "10:00", "10:00", false, 0, true},
		{"overnight full day", "10:00", "10:00", true, 1440, false},
		{"bad departure", "25:00", "10:00", false, 0, true},
		{"bad arrival", "10:00", "nope", false, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := models.CalculateDurationMinutes(tt.dep, tt.arr, tt.overnight)
			assert.Equal(t, tt.wantErr, err != nil, "err = %v", err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCreateTimetableRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(r *models.CreateTimetableRequest)
		wantErr string
	}{
		{"valid daily", func(r *models.CreateTimetableRequest) {}, ""},
		{"valid with seconds", func(r *models.CreateTimetableRequest) { r.DepartureTime = "08:00:30" }, ""},
		{"bad time", func(r *models.CreateTimetableRequest) { r.DepartureTime = "8am" }, "departure_time"},
		{"weekly without days", func(r *models.CreateTimetableRequest) { r.RecurrenceType = "weekly" }, "recurrence_days is required"},
		{"weekly day out of range", func(r *models.CreateTimetableRequest) {
			r.RecurrenceType, r.RecurrenceDays = "weekly", []int{0, 7}
		}, "between 0"},
		{"weekly valid", func(r *models.CreateTimetableRequest) {
			r.RecurrenceType, r.RecurrenceDays = "weekly", []int{0, 6}
		}, ""},
		{"interval missing", func(r *models.CreateTimetableRequest) { r.RecurrenceType = "interval" }, "recurrence_interval"},
		{"interval below two", func(r *models.CreateTimetableRequest) {
			r.RecurrenceType, r.RecurrenceInterval = "interval", ptr(1)
		}, "recurrence_interval"},
		{"interval valid", func(r *models.CreateTimetableRequest) {
			r.RecurrenceType, r.RecurrenceInterval = "interval", ptr(2)
		}, ""},
		{"bad valid_from", func(r *models.CreateTimetableRequest) { r.ValidFrom = "01/01/2026" }, "valid_from"},
		{"bad valid_until", func(r *models.CreateTimetableRequest) { r.ValidUntil = ptr("soon") }, "valid_until"},
		{"ends before start", func(r *models.CreateTimetableRequest) { r.ValidUntil = ptr("2025-12-31") }, "after valid_from"},
		{"advance hours below minimum", func(r *models.CreateTimetableRequest) { r.BookingAdvanceHours = ptr(71) }, "booking_advance_hours"},
		{"advance hours at minimum", func(r *models.CreateTimetableRequest) { r.BookingAdvanceHours = ptr(72) }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := models.CreateTimetableRequest{DepartureTime: "08:00", RecurrenceType: "daily", ValidFrom: "2026-01-01"}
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
