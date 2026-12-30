package lounge_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/jmoiron/sqlx"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/handlers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The query is matched by table name only, so these tests check the endpoints
// and their JSON, not which lounges the SQL picks.

var cityPaths = []string{"/lounges/by-origin-city", "/lounges/by-destination-city"}

func setupCityLounges(t *testing.T) (*gin.Engine, sqlmock.Sqlmock) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	h := handlers.NewLoungeHandler(database.NewLoungeRepository(sqlx.NewDb(db, "sqlmock")), nil, nil)
	r := gin.New()
	r.GET(cityPaths[0], h.GetLoungesByOriginCity)
	r.GET(cityPaths[1], h.GetLoungesByDestinationCity)
	return r, mock
}

func getPath(r *gin.Engine, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func cityLoungeRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "lounge_owner_id", "lounge_name", "address",
		"latitude", "price_1_hour", "amenities", "images", "status", "is_operational",
		"created_at", "updated_at"})
}

func TestLoungesByCity_ReturnsLounges(t *testing.T) {
	for _, path := range cityPaths {
		t.Run(path, func(t *testing.T) {
			r, mock := setupCityLounges(t)
			id := "5eed0000-0000-0013-0007-000000000001"
			mock.ExpectQuery("FROM lounges").WithArgs("Colombo Fort", 3000.0, "{}", nil, false).
				WillReturnRows(cityLoungeRows().AddRow(id, id, "Fort Lounge", "Colombo", "6.93", "500.00",
					[]byte(`["wifi","special_assistance"]`), nil, "approved", true, time.Now(), time.Now()))

			w := getPath(r, path+"?city=%20Colombo%20Fort%20")

			require.Equal(t, http.StatusOK, w.Code)
			var body struct {
				Lounges []map[string]interface{} `json:"lounges"`
				Total   int                      `json:"total"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Len(t, body.Lounges, 1)
			assert.Equal(t, 1, body.Total)
			assert.Equal(t, id, body.Lounges[0]["id"])
			assert.Equal(t, "500.00", body.Lounges[0]["price_1_hour"])
			assert.Equal(t, []interface{}{"wifi", "special_assistance"}, body.Lounges[0]["amenities"])
			assert.Equal(t, []interface{}{}, body.Lounges[0]["images"])
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestLoungesByCity_NoMatchReturnsEmptyList(t *testing.T) {
	r, mock := setupCityLounges(t)
	mock.ExpectQuery("FROM lounges").WillReturnRows(cityLoungeRows())

	w := getPath(r, cityPaths[0]+"?city=Nowhere")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"lounges":[],"city":"Nowhere","total":0}`, w.Body.String())
}

func TestLoungesByCity_PassesTripRoutes(t *testing.T) {
	const r1, r2 = "5eed0000-0000-0013-0001-000000000001", "5eed0000-0000-0013-0001-000000000002"
	for _, path := range cityPaths {
		r, mock := setupCityLounges(t)

		mock.ExpectQuery("FROM lounges").
			WithArgs("Kandy", 3000.0, `{"`+r1+`","`+r2+`"}`, nil, true).WillReturnRows(cityLoungeRows())
		assert.Equal(t, http.StatusOK, getPath(r, path+"?city=Kandy&routeIds="+r1+","+r2).Code)

		mock.ExpectQuery("FROM lounges").
			WithArgs("Kandy", 3000.0, "{}", r1, true).WillReturnRows(cityLoungeRows())
		assert.Equal(t, http.StatusOK, getPath(r, path+"?city=Kandy&tripId="+r1).Code)

		assert.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestLoungesByCity_RejectsBadIDs(t *testing.T) {
	r, _ := setupCityLounges(t)
	assert.Equal(t, http.StatusBadRequest, getPath(r, cityPaths[0]+"?city=Kandy&routeIds=abc").Code)
	assert.Equal(t, http.StatusBadRequest, getPath(r, cityPaths[0]+"?city=Kandy&tripId=abc").Code)
}

func TestLoungesByCity_Errors(t *testing.T) {
	for _, path := range cityPaths {
		r, mock := setupCityLounges(t)
		assert.Equal(t, http.StatusBadRequest, getPath(r, path).Code)
		assert.Equal(t, http.StatusBadRequest, getPath(r, path+"?city=%20").Code)

		mock.ExpectQuery("FROM lounges").WillReturnError(errors.New("db down"))
		assert.Equal(t, http.StatusInternalServerError, getPath(r, path+"?city=Kandy").Code)
	}
}
