package services

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestMagiyaService returns a service pointed at a fake Magiya server with
// a short client timeout.
func newTestMagiyaService(t *testing.T, handler http.HandlerFunc, timeout time.Duration) (*MagiyaService, *int32) {
	t.Helper()
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)

	logger := logrus.New()
	logger.SetOutput(io.Discard)

	s := NewMagiyaService(logger)
	s.publicBaseURL = server.URL
	s.httpClient = &http.Client{Timeout: timeout}
	return s, &hits
}

func TestGetSchedules_SuccessIsCached(t *testing.T) {
	s, hits := newTestMagiyaService(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":true,"data":{"schedules":[]}}`))
	}, time.Second)

	first, err := s.GetSchedules("date=2026-12-01")
	require.NoError(t, err)
	second, err := s.GetSchedules("date=2026-12-01")
	require.NoError(t, err)

	assert.Equal(t, first, second)
	assert.Equal(t, int32(1), atomic.LoadInt32(hits), "second call should come from cache")
}

func TestGetSchedules_TimeoutStartsCooldown(t *testing.T) {
	s, hits := newTestMagiyaService(t, func(w http.ResponseWriter, r *http.Request) {
		select { // hang like a dead Magiya until the client gives up
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	}, 200*time.Millisecond)

	start := time.Now()
	_, err := s.GetSchedules("date=2026-12-01")
	require.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second, "must not wait for the hanging server")

	// During the cooldown Magiya is not called again and the answer is instant.
	start = time.Now()
	_, err = s.GetSchedules("date=2026-12-01")
	assert.True(t, errors.Is(err, ErrMagiyaUnavailable))
	assert.Less(t, time.Since(start), 50*time.Millisecond)
	assert.Equal(t, int32(1), atomic.LoadInt32(hits))
}

func TestGetSchedules_ServerErrorServesStaleCache(t *testing.T) {
	var fail atomic.Bool
	s, _ := newTestMagiyaService(t, func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(522) // what Magiya's Cloudflare returns when it is down
			return
		}
		_, _ = w.Write([]byte(`{"status":true,"data":{"schedules":[1]}}`))
	}, time.Second)

	good, err := s.GetSchedules("date=2026-12-01")
	require.NoError(t, err)

	// Expire the cache entry, then make Magiya fail.
	s.schedMu.Lock()
	entry := s.schedulesCache["date=2026-12-01"]
	entry.expiry = time.Now().Add(-time.Second)
	s.schedulesCache["date=2026-12-01"] = entry
	s.schedMu.Unlock()
	fail.Store(true)

	stale, err := s.GetSchedules("date=2026-12-01")
	require.NoError(t, err)
	assert.Equal(t, good, stale)

	s.schedMu.Lock()
	inCooldown := time.Now().Before(s.schedulesDownUntil)
	s.schedMu.Unlock()
	assert.True(t, inCooldown, "a 5xx should start the outage cooldown")
}

func TestGetSchedules_ClientErrorDoesNotStartCooldown(t *testing.T) {
	s, hits := newTestMagiyaService(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}, time.Second)

	_, err := s.GetSchedules("date=bad")
	require.Error(t, err)
	_, err = s.GetSchedules("date=bad")
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrMagiyaUnavailable))
	assert.Equal(t, int32(2), atomic.LoadInt32(hits), "a bad request must not block later calls")
}

func TestGetStations_NotBlockedBySlowScheduleCall(t *testing.T) {
	s, _ := newTestMagiyaService(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	}, 2*time.Second)

	// Stations already cached in memory.
	s.mu.Lock()
	s.cachedStations = []byte(`{"data":[]}`)
	s.cacheExpiry = time.Now().Add(time.Hour)
	s.mu.Unlock()

	go func() { _, _ = s.GetSchedules("date=2026-12-01") }() // hangs for ~2s
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	_, err := s.GetStations()
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 100*time.Millisecond,
		"station lookups must not wait for an in-flight schedules call")
}
