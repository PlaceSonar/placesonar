// Command placesonar is the service entry point: bootstrap, configuration,
// -healthcheck flag and HTTP server startup. See SPEC §11 and
// ADAPTATION 5.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"placesonar/internal/auth"
	"placesonar/internal/cache"
	"placesonar/internal/config"
	"placesonar/internal/photon"
	"placesonar/internal/scoring"
	"placesonar/internal/server"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "call /health on localhost and exit 0 if 200, 1 otherwise")
	flag.Parse()

	if *healthcheck {
		os.Exit(runHealthcheck())
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("placesonar: configuration: %v", err)
	}

	// Apply the scoring weights (env PLACESONAR_W_*) and fold the Photon filters
	// into the cacheSalt: a change of weights OR filters invalidates the cache
	// via scoring.Version. Must be done BEFORE serving requests.
	filterSalt := strings.Join(cfg.PhotonLayers, ",") + "|" + strings.Join(cfg.PhotonExcludeOSMTags, ",")
	if cfg.BANURL != "" {
		filterSalt += "|ban"
	}
	weights, err := scoring.WeightsFromEnv()
	if err != nil {
		log.Fatalf("placesonar: configuration: %v", err)
	}
	scoring.Configure(weights, filterSalt)

	verifier := auth.NewVerifier(cfg.HMACSecret, cfg.HMACSecretPrev)
	photonClient := photon.NewClient(cfg.PhotonURL, cfg.PhotonTimeout, cfg.PhotonLimit, cfg.PhotonLayers, cfg.PhotonExcludeOSMTags)
	redisCache := cache.New(cfg.RedisAddr, cfg.RedisDB, cfg.CacheTTLPositive, cfg.CacheTTLNegative)
	srv := server.New(cfg, verifier, photonClient, redisCache)

	log.Printf("placesonar: listening on %s (photon=%s ban=%s redis=%s scoring=%s)",
		cfg.ListenAddr, cfg.PhotonURL, cmp.Or(cfg.BANURL, "off"), cfg.RedisAddr, scoring.Version)

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		log.Fatalf("placesonar: server: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := serve(ctx, newHTTPServer(cfg, srv.Handler()), ln); err != nil {
		log.Fatalf("placesonar: server: %v", err)
	}
	log.Printf("placesonar: stopped")
}

// shutdownTimeout stays below the 10 s Docker waits before SIGKILL.
const shutdownTimeout = 8 * time.Second

// serve runs srv until ctx is done, then lets the requests in progress finish.
func serve(ctx context.Context, srv *http.Server, ln net.Listener) error {
	stopped := make(chan error, 1)
	go func() {
		<-ctx.Done()
		log.Printf("placesonar: stopping, waiting for the requests in progress")
		sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		stopped <- srv.Shutdown(sctx)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-stopped
}

// newHTTPServer bounds what a single connection can cost: header size, and time
// spent sending the request or reading the response.
func newHTTPServer(cfg config.Config, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           h,
		MaxHeaderBytes:    16 << 10,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      cfg.PhotonTimeout + 10*time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// runHealthcheck calls GET http://localhost<ListenAddr>/health and returns the
// exit code: 0 if 200, 1 otherwise. Used by the Docker healthcheck (distroless
// image without curl/wget, SPEC ADAPTATION 5). The listen address is read
// directly from the environment so as not to depend on the HMAC secret.
func runHealthcheck() int {
	addr := os.Getenv("PLACESONAR_LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	url := "http://localhost" + localhostPort(addr) + "/health"
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		log.Printf("placesonar: healthcheck: %v", err)
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return 0
	}
	log.Printf("placesonar: healthcheck: status %d", resp.StatusCode)
	return 1
}

// localhostPort derives ":<port>" from a listen address (":8080" or
// "0.0.0.0:8080") in order to target localhost. As a fallback, returns addr as-is.
func localhostPort(addr string) string {
	if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
		return ":" + port
	}
	return addr
}
