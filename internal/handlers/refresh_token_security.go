package handlers

import (
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/smarttransit/sms-auth-backend/internal/models"
	"github.com/smarttransit/sms-auth-backend/internal/utils"
)

// refreshReuseGrace is how long after a token is replaced it may be sent again
// without being treated as stolen. A retry on a weak connection looks the same
// as a reuse. The request is still refused.
const refreshReuseGrace = 60 * time.Second

// refreshDevice returns the device a refresh request comes from. The app sends
// it in the X-Device-* headers; the body fields are used first when present.
// "unknown" is what the app sends before it has read its ID, so it counts as
// not sent.
func refreshDevice(c *gin.Context, req RefreshTokenRequest) (id, deviceType string) {
	id, deviceType = req.DeviceID, req.DeviceType
	if id == "" {
		id = c.GetHeader("X-Device-ID")
	}
	if deviceType == "" {
		deviceType = c.GetHeader("X-Device-Type")
	}
	if id == "unknown" {
		id = ""
	}
	// device_type is an enum in the database: any other value would fail the insert
	switch deviceType {
	case "android", "ios", "web", "unknown":
	default:
		deviceType = ""
	}
	return id, deviceType
}

// isRefreshTokenReuse reports whether a revoked token was replaced by a newer
// one (only a refresh sets last_used_at) and is now being used again, after the
// grace period. Tokens revoked by a logout don't count: they have no newer
// token someone could still be using.
func isRefreshTokenReuse(t *models.RefreshToken, now time.Time) bool {
	return t.Revoked && t.LastUsedAt.Valid && t.RevokedAt.Valid &&
		now.Sub(t.RevokedAt.Time) > refreshReuseGrace
}

// isOtherDevice reports whether the token was issued to a different device.
// Without an ID on both sides it can't tell, and returns false.
func isOtherDevice(t *models.RefreshToken, deviceID string) bool {
	stored := t.DeviceID.String
	return t.DeviceID.Valid && stored != "" && stored != "unknown" && deviceID != "" && stored != deviceID
}

// endAllSessions revokes every refresh token of the token's owner, because the
// token looks stolen, and answers 401 with the given code.
func (h *AuthHandler) endAllSessions(c *gin.Context, t *models.RefreshToken, code string) {
	log.Printf("SECURITY: REFRESH TOKEN: %s for user %s, revoking all sessions", code, t.UserID)
	if err := h.refreshTokenRepository.RevokeAllUserTokens(t.UserID); err != nil {
		log.Printf("ERROR: REFRESH TOKEN ERROR: Failed to revoke all sessions of user %s - %v", t.UserID, err)
	}
	if err := h.auditService.LogSuspiciousActivity(&t.UserID, "refresh_"+code, utils.GetRealIP(c), utils.GetUserAgent(c), nil); err != nil {
		log.Printf("WARNING: REFRESH TOKEN WARNING: Failed to write audit log - %v", err)
	}
	c.JSON(http.StatusUnauthorized, ErrorResponse{
		Error:   code,
		Message: "For your security you have been logged out. Please log in again.",
	})
}
