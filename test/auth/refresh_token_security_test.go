package auth_test

import (
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/smarttransit/sms-auth-backend/internal/config"
	"github.com/smarttransit/sms-auth-backend/internal/database"
	"github.com/smarttransit/sms-auth-backend/internal/handlers"
	"github.com/smarttransit/sms-auth-backend/internal/services"
	appjwt "github.com/smarttransit/sms-auth-backend/pkg/jwt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storedToken is the refresh_tokens row the request's token matches.
type storedToken struct {
	deviceID            any // string or nil
	lastUsed, revokedAt any // time.Time or nil
	expected            func(m sqlmock.Sqlmock, userID uuid.UUID)
}

const refreshExpiry = 48 * time.Hour // not the 7-day default, to prove config is used

// refresh sends one refresh request through the real handler. A nil stored
// means the token isn't in the database. Any query not expected fails.
func refresh(t *testing.T, stored *storedToken, headerDevice, bodyDevice string) (int, map[string]any) {
	t.Helper()
	return refreshFrom(t, stored, headerDevice, bodyDevice, "android")
}

func refreshFrom(t *testing.T, stored *storedToken, headerDevice, bodyDevice, deviceType string) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	raw, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer raw.Close()
	db := &database.PostgresDB{DB: sqlx.NewDb(raw, "sqlmock")}

	jwtService := appjwt.NewService("access", "refresh", time.Hour, refreshExpiry)
	userID := uuid.New()
	token, err := jwtService.GenerateRefreshToken(userID, "0771234567")
	require.NoError(t, err)

	rows := sqlmock.NewRows([]string{"id", "user_id", "device_id", "last_used_at", "revoked", "revoked_at"})
	if stored != nil {
		rows.AddRow(uuid.NewString(), userID.String(), stored.deviceID, stored.lastUsed, stored.revokedAt != nil, stored.revokedAt)
	}
	mock.ExpectQuery("FROM refresh_tokens").WillReturnRows(rows)
	if stored != nil && stored.expected != nil {
		stored.expected(mock, userID)
	}

	h := handlers.NewAuthHandler(jwtService, nil, nil, nil, services.NewAuditService(db),
		database.NewUserRepository(db), nil, database.NewRefreshTokenRepository(db), nil, nil,
		&config.Config{JWT: config.JWTConfig{AccessTokenExpiry: time.Hour, RefreshTokenExpiry: refreshExpiry}})
	r := gin.New()
	r.POST("/refresh", h.RefreshToken)

	body, err := json.Marshal(map[string]string{"refresh_token": token, "device_id": bodyDevice})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(string(body)))
	req.Header.Set("X-Device-ID", headerDevice)
	req.Header.Set("X-Device-Type", deviceType)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.NoError(t, mock.ExpectationsWereMet())
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return w.Code, resp
}

func allSessionsRevoked(m sqlmock.Sqlmock, userID uuid.UUID) {
	m.ExpectExec("UPDATE refresh_tokens.*WHERE user_id").WithArgs(sqlmock.AnyArg(), userID).
		WillReturnResult(sqlmock.NewResult(0, 2))
	m.ExpectExec("INSERT INTO audit_logs").WillReturnResult(sqlmock.NewResult(0, 1))
}

// expiresIn matches a time about d from now.
type expiresIn time.Duration

func (d expiresIn) Match(v driver.Value) bool {
	at, ok := v.(time.Time)
	return ok && (time.Until(at)-time.Duration(d)).Abs() < time.Minute
}

// refreshed expects a normal refresh that stores the new token for savedDevice.
func refreshed(savedDevice, savedType any) func(sqlmock.Sqlmock, uuid.UUID) {
	return func(m sqlmock.Sqlmock, userID uuid.UUID) {
		m.ExpectQuery("FROM users").WillReturnRows(sqlmock.NewRows([]string{"id", "phone", "status"}).
			AddRow(userID.String(), "0771234567", "active"))
		m.ExpectExec("UPDATE refresh_tokens.*last_used_at").WillReturnResult(sqlmock.NewResult(0, 1))
		m.ExpectExec("INSERT INTO refresh_tokens").
			WithArgs(userID, sqlmock.AnyArg(), savedDevice, savedType, sqlmock.AnyArg(), sqlmock.AnyArg(), expiresIn(refreshExpiry)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		m.ExpectExec("UPDATE refresh_tokens.*WHERE token_hash").WillReturnResult(sqlmock.NewResult(0, 1))
		m.ExpectExec("INSERT INTO audit_logs").WillReturnResult(sqlmock.NewResult(0, 1))
	}
}

func TestRefreshToken_RevokedTokens(t *testing.T) {
	ago := func(d time.Duration) time.Time { return time.Now().Add(-d) }
	tests := []struct {
		name   string
		stored *storedToken
		code   string
	}{
		{"replaced token used again: every session ends",
			&storedToken{lastUsed: ago(time.Hour), revokedAt: ago(time.Hour), expected: allSessionsRevoked}, "token_reused"},
		{"replaced seconds ago, like a retry: refused, other sessions stay",
			&storedToken{lastUsed: ago(5 * time.Second), revokedAt: ago(5 * time.Second)}, "token_revoked"},
		{"revoked by a logout: refused, other sessions stay",
			&storedToken{revokedAt: ago(time.Hour)}, "token_revoked"},
		{"not in the database: refused", nil, "token_revoked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, resp := refresh(t, tt.stored, "phone-1", "")
			assert.Equal(t, http.StatusUnauthorized, status)
			assert.Equal(t, tt.code, resp["error"])
			assert.NotContains(t, resp, "access_token")
		})
	}
}

func TestRefreshToken_OtherDevice(t *testing.T) {
	for name, sent := range map[string][2]string{ // header, body
		"ID in the header": {"phone-2", ""},
		"ID in the body":   {"", "phone-2"},
	} {
		t.Run(name, func(t *testing.T) {
			status, resp := refresh(t, &storedToken{deviceID: "phone-1", expected: allSessionsRevoked}, sent[0], sent[1])
			assert.Equal(t, http.StatusUnauthorized, status)
			assert.Equal(t, "device_mismatch", resp["error"])
		})
	}
}

func TestRefreshToken_Allowed(t *testing.T) {
	tests := []struct {
		name         string
		storedDevice any
		header       string
		savedDevice  any
	}{
		{"same device", "phone-1", "phone-1", "phone-1"},
		{"older token saved without a device: the device is saved now", nil, "phone-1", "phone-1"},
		{"app doesn't send a device: the new token stays tied to it", "phone-1", "", "phone-1"},
		{"app doesn't know its ID yet: same", "phone-1", "unknown", "phone-1"},
		{"token saved while the ID was unknown", "unknown", "phone-1", "phone-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, resp := refresh(t, &storedToken{deviceID: tt.storedDevice, expected: refreshed(tt.savedDevice, "android")}, tt.header, "")
			assert.Equal(t, http.StatusOK, status)
			assert.NotEmpty(t, resp["access_token"])
			assert.NotEmpty(t, resp["refresh_token"])
		})
	}
}

// device_type is an enum in the database, so an unexpected value must not reach it.
func TestRefreshToken_InvalidDeviceTypeIsNotSaved(t *testing.T) {
	status, _ := refreshFrom(t, &storedToken{deviceID: "phone-1", expected: refreshed("phone-1", nil)}, "phone-1", "", "fridge")
	assert.Equal(t, http.StatusOK, status)
}
