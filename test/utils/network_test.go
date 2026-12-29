package utils_test

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/smarttransit/sms-auth-backend/internal/utils"
	"github.com/stretchr/testify/assert"
)

func TestGetRealIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name, realIP, forwarded, want string
	}{
		{"public X-Real-IP wins", "203.0.113.5", "198.51.100.1", "203.0.113.5"},
		{"private X-Real-IP ignored", "10.0.0.1", "198.51.100.1", "198.51.100.1"},
		{"invalid X-Real-IP ignored", "nope", "198.51.100.1", "198.51.100.1"},
		{"first public forwarded IP", "", "10.0.0.1, 198.51.100.1, 203.0.113.5", "198.51.100.1"},
		{"all private falls back to the first", "", "10.0.0.1, 192.168.1.1", "10.0.0.1"},
		{"no headers uses the connection", "", "", "192.0.2.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("GET", "/", nil) // RemoteAddr 192.0.2.1
			if tt.realIP != "" {
				c.Request.Header.Set("X-Real-IP", tt.realIP)
			}
			if tt.forwarded != "" {
				c.Request.Header.Set("X-Forwarded-For", tt.forwarded)
			}
			assert.Equal(t, tt.want, utils.GetRealIP(c))
		})
	}
}

func TestGetIPInfo(t *testing.T) {
	assert.False(t, utils.GetIPInfo("nope").IsValid)
	assert.True(t, utils.GetIPInfo("127.0.0.1").IsLocalhost)
	for ip, private := range map[string]bool{
		"10.1.2.3": true, "172.16.0.1": true, "172.31.255.255": true, "192.168.0.1": true,
		"172.32.0.1": false, "8.8.8.8": false,
	} {
		assert.Equal(t, private, utils.GetIPInfo(ip).IsPrivate, ip)
	}
}
