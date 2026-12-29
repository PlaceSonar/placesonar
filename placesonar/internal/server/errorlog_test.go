package server

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &buf
}

func TestErrorLog(t *testing.T) {
	buf := captureLog(t)
	var l errorLog
	start := time.Unix(1000, 0)
	for _, after := range []time.Duration{0, time.Second, 9 * time.Second, 11 * time.Second, 30 * time.Second} {
		l.report(errors.New("boom"), start.Add(after))
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 || !strings.HasSuffix(lines[0], "boom") || !strings.Contains(lines[1], "2 more errors") || !strings.HasSuffix(lines[2], "boom") {
		t.Errorf("logs: %q", lines)
	}
}

// TestPhotonErrorsAreLogged: with their cause, but without what the customer is
// typing.
func TestPhotonErrorsAreLogged(t *testing.T) {
	for name, c := range map[string]struct {
		photon http.HandlerFunc
		want   string
	}{
		"status": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, "status 500"},
		"connection cut": {func(w http.ResponseWriter, _ *http.Request) {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
		}, "EOF"},
		"second search only": {func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Query().Get("q"), "12") {
				w.WriteHeader(503)
				return
			}
			_, _ = w.Write([]byte(`{"features":[]}`))
		}, "status 503"},
	} {
		t.Run(name, func(t *testing.T) {
			buf := captureLog(t)
			s, _ := newStack(t, deadRedisAddr, c.photon)
			call(t, s, "q=12+rue+secrete")
			s.photonErrors.mu.Lock()
			defer s.photonErrors.mu.Unlock()
			if got := buf.String(); !strings.Contains(got, "search failed: photon") || !strings.Contains(got, c.want) || strings.Contains(got, "secrete") {
				t.Errorf("log: %q", got)
			}
		})
	}
}
