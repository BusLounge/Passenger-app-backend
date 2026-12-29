package assistance_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/smarttransit/sms-auth-backend/internal/handlers"
	"github.com/smarttransit/sms-auth-backend/internal/middleware"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeDraftSaver struct {
	got    []models.AssistanceDraftInput
	called bool
	resp   *models.SaveAssistanceDraftsResponse
	err    error
}

func (f *fakeDraftSaver) SaveDrafts(_, _ uuid.UUID, inputs []models.AssistanceDraftInput) (*models.SaveAssistanceDraftsResponse, error) {
	f.called = true
	f.got = inputs
	return f.resp, f.err
}

func doAssistanceRequest(t *testing.T, saver *fakeDraftSaver, intentID, body string, authed bool) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	logger := logrus.New()
	logger.SetOutput(io.Discard)
	h := handlers.NewAssistanceHandlerForTest(saver, logger)

	r := gin.New()
	r.PUT("/intent/:intent_id/assistance", func(c *gin.Context) {
		if authed {
			c.Set(middleware.UserContextKey, middleware.UserContext{UserID: uuid.New()})
		}
		h.SaveAssistanceDrafts(c)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/intent/"+intentID+"/assistance", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func TestSaveAssistanceDrafts_Handler(t *testing.T) {
	id := uuid.NewString()

	t.Run("not logged in", func(t *testing.T) {
		w := doAssistanceRequest(t, &fakeDraftSaver{}, id, `[]`, false)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})
	t.Run("bad intent id", func(t *testing.T) {
		w := doAssistanceRequest(t, &fakeDraftSaver{}, "nope", `[]`, true)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
	for _, body := range []string{`{"drafts":[]}`, `null`, `not json`, ``} {
		t.Run("body is not an array: "+body, func(t *testing.T) {
			saver := &fakeDraftSaver{}
			w := doAssistanceRequest(t, saver, id, body, true)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.False(t, saver.called)
		})
	}
	t.Run("empty array reaches the service", func(t *testing.T) {
		saver := &fakeDraftSaver{resp: &models.SaveAssistanceDraftsResponse{Drafts: []models.AssistanceRequest{}}}
		w := doAssistanceRequest(t, saver, id, `[]`, true)
		assert.Equal(t, http.StatusOK, w.Code)
		require.True(t, saver.called)
		assert.NotNil(t, saver.got)
		assert.Empty(t, saver.got)
	})
	t.Run("drafts are decoded", func(t *testing.T) {
		saver := &fakeDraftSaver{resp: &models.SaveAssistanceDraftsResponse{TotalAmount: 2725, BusAssistanceFare: 125}}
		body := `[{"traveler_ref":"t1","segment_key":"bus_outbound","service_type":"bus","assistance_type":"wheelchair",
		           "consent":true,"scheduled_trip_id":"trip","trip_seat_id":"seat"},
		          {"traveler_ref":"t2","segment_key":"lounge_pre_outbound","service_type":"lounge","assistance_type":"walking",
		           "consent":true,"notes":"ramp"}]`
		w := doAssistanceRequest(t, saver, id, body, true)
		require.Equal(t, http.StatusOK, w.Code)
		require.Len(t, saver.got, 2)
		assert.Equal(t, "seat", *saver.got[0].TripSeatID)
		assert.Equal(t, "lounge", saver.got[1].ServiceType)
		assert.Equal(t, "ramp", *saver.got[1].Notes)

		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, 2725.0, resp["total_amount"])
		assert.Equal(t, 125.0, resp["bus_assistance_fare"])
	})
	t.Run("too many drafts", func(t *testing.T) {
		saver := &fakeDraftSaver{}
		body := "[" + strings.TrimSuffix(strings.Repeat(`{},`, handlers.MaxAssistanceDraftsForTest+1), ",") + "]"
		w := doAssistanceRequest(t, saver, id, body, true)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
		assert.False(t, saver.called)
	})
	t.Run("assistance error keeps its status and code", func(t *testing.T) {
		saver := &fakeDraftSaver{err: &services.AssistanceError{Status: http.StatusUnprocessableEntity, Code: services.AssistErrNoActiveTier, Message: "drafts[0]: no tier"}}
		w := doAssistanceRequest(t, saver, id, `[]`, true)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
		var resp map[string]string
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, services.AssistErrNoActiveTier, resp["code"])
		assert.Equal(t, "drafts[0]: no tier", resp["error"])
	})
	t.Run("other errors are 500 without details", func(t *testing.T) {
		saver := &fakeDraftSaver{err: errors.New("pq: connection refused")}
		w := doAssistanceRequest(t, saver, id, `[]`, true)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.NotContains(t, w.Body.String(), "connection refused")
	})
}
