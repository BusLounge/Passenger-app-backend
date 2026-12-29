package trips_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetEstimatedDuration(t *testing.T) {
	n := func(i int) *int { return &i }
	assert.Equal(t, 60, *services.GetEstimatedDurationForTest(nil))
	assert.Equal(t, 60, *services.GetEstimatedDurationForTest(n(0)))
	assert.Equal(t, 60, *services.GetEstimatedDurationForTest(n(-10)))
	assert.Equal(t, 195, *services.GetEstimatedDurationForTest(n(195)))
}

func TestGenerateTripsForSchedule_IncludesLastDay(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	pg := &database.PostgresDB{DB: sqlx.NewDb(db, "sqlmock")}
	s := services.NewTripGeneratorService(nil, database.NewScheduledTripRepository(pg), nil, nil,
		database.NewSystemSettingRepository(pg))

	mock.ExpectQuery("FROM scheduled_trips").WillReturnError(sql.ErrNoRows) // no trip yet
	mock.ExpectQuery("FROM system_settings").WillReturnError(sql.ErrNoRows) // use the default
	mock.ExpectQuery("INSERT INTO scheduled_trips").WillReturnRows(
		sqlmock.NewRows([]string{"created_at", "updated_at"}).AddRow(time.Now(), time.Now()))

	lastDay := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	schedule := &models.TripSchedule{ID: "sched", IsActive: true, RecurrenceType: models.RecurrenceDaily,
		DepartureTime: "20:00", ValidUntil: &lastDay}

	// Generation starts from the current time of day; the end date is midnight.
	generated, err := s.GenerateTripsForSchedule(schedule, lastDay.Add(18*time.Hour), lastDay)
	require.NoError(t, err)
	assert.Equal(t, 1, generated)
	assert.NoError(t, mock.ExpectationsWereMet())
}
