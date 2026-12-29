package trips_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Queries are matched by table name only, so these tests check the validation
// rules and not the SQL.

func setupRouteValidator(t *testing.T) (*services.TripRouteValidator, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	pg := &database.PostgresDB{DB: sqlx.NewDb(db, "sqlmock")}
	return services.NewTripRouteValidator(
		database.NewTripScheduleRepository(pg),
		database.NewBusOwnerRouteRepository(pg),
		database.NewRoutePermitRepository(pg),
	), mock
}

// routeID nil means the schedule has no route assigned.
func expectSchedule(mock sqlmock.Sqlmock, routeID interface{}) {
	now := time.Now()
	mock.ExpectQuery("FROM trip_schedules").WillReturnRows(sqlmock.NewRows([]string{
		"id", "bus_owner_id", "bus_owner_route_id", "schedule_name",
		"recurrence_type", "recurrence_days", "recurrence_interval",
		"departure_time", "estimated_duration_minutes", "base_fare", "is_active", "notes",
		"valid_from", "valid_until", "specific_dates", "created_at", "updated_at",
	}).AddRow("sched", "owner", routeID, nil, "daily", "", nil,
		"08:00:00", nil, 100.0, true, nil, nil, nil, nil, now, now))
}

func routeRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "bus_owner_id", "master_route_id", "custom_route_name",
		"direction", "selected_stop_ids", "created_at", "updated_at"})
}

func addRoute(rows *sqlmock.Rows, id, master, direction string) *sqlmock.Rows {
	return rows.AddRow(id, "owner", master, "name", direction, "{}", time.Now(), time.Now())
}

func expectRoute(mock sqlmock.Sqlmock, id, master, direction string) {
	mock.ExpectQuery("FROM bus_owner_routes").WithArgs(id).
		WillReturnRows(addRoute(routeRows(), id, master, direction))
}

func expectPermit(mock sqlmock.Sqlmock, master string) {
	now := time.Now()
	mock.ExpectQuery("FROM route_permits").WillReturnRows(sqlmock.NewRows([]string{
		"id", "bus_owner_id", "permit_number", "bus_registration_number", "master_route_id", "via",
		"issue_date", "expiry_date", "permit_type", "approved_fare", "approved_seating_capacity", "max_trips_per_day",
		"allowed_bus_types", "restrictions", "status", "verified_at", "permit_document_url",
		"created_at", "updated_at", "route_number", "route_name", "origin_city", "destination_city",
		"total_distance_km", "estimated_duration_minutes", "encoded_polyline",
	}).AddRow("permit", "owner", "P1", "NB-1234", master, nil, now, now, "regular", 100.0, nil, nil,
		nil, nil, "verified", nil, nil, now, now, "1", "r", "Colombo", "Kandy", nil, nil, nil))
}

func TestValidateRouteUpdate_Rules(t *testing.T) {
	permitID := "permit"
	tests := []struct {
		name         string
		newMaster    string
		newDirection string
		permitID     *string
		permitMaster string
		wantErr      string
	}{
		{name: "same master route and direction", newMaster: "m1", newDirection: "UP"},
		{name: "different master route", newMaster: "m2", newDirection: "UP", wantErr: "different master_route_id"},
		{name: "reversed direction", newMaster: "m1", newDirection: "DOWN", wantErr: "different direction"},
		{name: "matching permit", newMaster: "m1", newDirection: "UP", permitID: &permitID, permitMaster: "m1"},
		{name: "permit for another route", newMaster: "m1", newDirection: "UP", permitID: &permitID, permitMaster: "m2",
			wantErr: "permit is for different master route"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, mock := setupRouteValidator(t)
			expectSchedule(mock, "r1")
			expectRoute(mock, "r1", "m1", "UP")
			expectRoute(mock, "r2", tt.newMaster, tt.newDirection)
			if tt.permitID != nil {
				expectPermit(mock, tt.permitMaster)
			}

			err := v.ValidateRouteUpdate("sched", "r2", tt.permitID)
			if tt.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tt.wantErr)
			}
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestValidateRouteUpdate_ScheduleWithoutRoute(t *testing.T) {
	v, mock := setupRouteValidator(t)
	expectSchedule(mock, nil)
	assert.ErrorContains(t, v.ValidateRouteUpdate("sched", "r2", nil), "no bus_owner_route_id")
}

func TestValidateRouteUpdate_ScheduleNotFound(t *testing.T) {
	v, mock := setupRouteValidator(t)
	mock.ExpectQuery("FROM trip_schedules").WillReturnError(sql.ErrNoRows)
	assert.ErrorIs(t, v.ValidateRouteUpdate("missing", "r2", nil), sql.ErrNoRows)
}

func TestGetValidRoutesForTrip_FiltersByMasterRouteAndDirection(t *testing.T) {
	v, mock := setupRouteValidator(t)
	expectSchedule(mock, "r1")
	expectRoute(mock, "r1", "m1", "UP")
	rows := routeRows()
	addRoute(rows, "r1", "m1", "UP")
	addRoute(rows, "r2", "m1", "UP")
	addRoute(rows, "r3", "m1", "DOWN")
	addRoute(rows, "r4", "m2", "UP")
	mock.ExpectQuery("FROM bus_owner_routes").WithArgs("owner").WillReturnRows(rows)

	routes, err := v.GetValidRoutesForTrip("owner", "sched")
	require.NoError(t, err)
	require.Len(t, routes, 2)
	assert.Equal(t, "r1", routes[0].ID)
	assert.Equal(t, "r2", routes[1].ID)
}
