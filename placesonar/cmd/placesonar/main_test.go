package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"placesonar/internal/config"
)

func TestHTTPServerLimits(t *testing.T) {
	srv := newHTTPServer(config.Config{PhotonTimeout: 1500 * time.Millisecond},
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 || srv.IdleTimeout <= 0 || srv.WriteTimeout <= 1500*time.Millisecond {
		t.Fatalf("missing timeout: %+v", srv)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	for size, want := range map[int]int{1 << 10: http.StatusOK, 64 << 10: http.StatusRequestHeaderFieldsTooLarge} {
		res, err := http.Get("http://" + ln.Addr().String() + "/?" + strings.Repeat("a", size))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("%d-byte URL: status %d, want %d", size, res.StatusCode, want)
		}
	}
}

// A redeployment must not cut the requests in progress.
func TestServe_FinishesRequestsInProgress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "complete")
	})
	ctx, stop := context.WithCancel(context.Background())
	served, body := make(chan error, 1), make(chan string, 1)
	go func() { served <- serve(ctx, newHTTPServer(config.Config{}, h), ln) }()
	go func() {
		res, err := http.Get("http://" + ln.Addr().String())
		if err != nil {
			body <- err.Error()
			return
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		body <- string(b)
	}()
	<-started
	stop()
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			break // new connections are refused
		}
		c.Close()
		if time.Now().After(end) {
			t.Fatal("still accepting connections")
		}
	}
	select {
	case err := <-served:
		t.Fatalf("stopped before the end of the request: %v", err)
	default:
	}
	close(release)
	if got := <-body; got != "complete" {
		t.Errorf("request in progress got %q", got)
	}
	if err := <-served; err != nil {
		t.Errorf("serve: %v", err)
	}
}
