package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

// Fixed test secret (shared by all vectors).
const (
	testSecret = "test-secret-primary-0123456789abcdef"
	prevSecret = "test-secret-previous-fedcba9876543210"
)

// mintToken reproduces scripts/gen-token.sh EXACTLY:
//
//	P   = base64url(payloadJSON)        (RawURLEncoding, no padding)
//	SIG = base64url(HMAC_SHA256(secret, P))
//	TOKEN = P "." SIG
//
// payloadJSON is passed as-is (the tests build it by hand to control the order
// of the keys and the presence/absence of fields such as ip).
func mintToken(secret, payloadJSON string) string {
	p := base64.RawURLEncoding.EncodeToString([]byte(payloadJSON))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(p))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return p + "." + sig
}

// newVerifierAt builds a Verifier whose clock is frozen at `now`.
func newVerifierAt(primary, prev string, now int64) *Verifier {
	v := NewVerifier(primary, prev)
	v.now = func() int64 { return now }
	return v
}

const nowTest int64 = 1_700_000_000

func TestVerify_BrowserOK(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	origin := "https://shop.example"
	tok := mintToken(testSecret, `{"o":"`+origin+`","sid":"shop123","exp":1700000600}`)

	p, ok := v.Verify(tok, origin, "")
	if !ok {
		t.Fatalf("browser OK expected valid, got invalid")
	}
	if p.O != origin {
		t.Fatalf("origin payload = %q, want %q", p.O, origin)
	}
}

func TestVerify_BrowserWrongOrigin(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{"o":"https://shop.example","sid":"shop123","exp":1700000600}`)

	if _, ok := v.Verify(tok, "https://evil.example", ""); ok {
		t.Fatalf("wrong origin must fail")
	}
}

func TestVerify_BrowserMissingOrigin(t *testing.T) {
	// Valid signed browser token, but the request has no Origin:
	// a same-origin GET fetch does not send Origin -> must fail.
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{"o":"https://shop.example","sid":"shop123","exp":1700000600}`)

	if _, ok := v.Verify(tok, "", ""); ok {
		t.Fatalf("missing Origin must fail for a browser token")
	}
}

func TestVerify_BrowserEmptyPayloadOrigin(t *testing.T) {
	// payload.o empty AND Origin empty: the njs rejects (!payload.o), so do we.
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{"o":"","sid":"shop123","exp":1700000600}`)

	if _, ok := v.Verify(tok, "", ""); ok {
		t.Fatalf("empty payload.o must fail even with empty Origin")
	}
}

func TestVerify_ServerNoIP(t *testing.T) {
	// Server token without ip: valid from any IP, no Origin check
	// (even if an Origin is provided/different).
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{"aud":"server","sid":"demo","exp":1700000600}`)

	p, ok := v.Verify(tok, "https://anything.example", "203.0.113.99")
	if !ok {
		t.Fatalf("server without ip expected valid")
	}
	if p.Aud != "server" {
		t.Fatalf("aud = %q, want server", p.Aud)
	}
}

func TestVerify_ServerIPMatch(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{"aud":"server","sid":"cron","exp":1700000600,"ip":"203.0.113.10"}`)

	if _, ok := v.Verify(tok, "", "203.0.113.10"); !ok {
		t.Fatalf("server ip match expected valid")
	}
}

func TestVerify_ServerIPMismatch(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{"aud":"server","sid":"cron","exp":1700000600,"ip":"203.0.113.10"}`)

	if _, ok := v.Verify(tok, "", "198.51.100.7"); ok {
		t.Fatalf("server ip mismatch must fail")
	}
}

func TestVerify_Expired(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	// exp in the past.
	tok := mintToken(testSecret, `{"aud":"server","sid":"demo","exp":1699999999}`)

	if _, ok := v.Verify(tok, "", ""); ok {
		t.Fatalf("expired token must fail")
	}
}

func TestVerify_MissingExp(t *testing.T) {
	// exp missing => 0 => invalid.
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{"aud":"server","sid":"demo"}`)

	if _, ok := v.Verify(tok, "", ""); ok {
		t.Fatalf("missing exp must fail")
	}
}

func TestVerify_BadSignature(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	// Signed with an unknown secret.
	tok := mintToken("wrong-secret", `{"aud":"server","sid":"demo","exp":1700000600}`)

	if _, ok := v.Verify(tok, "", ""); ok {
		t.Fatalf("invalid signature must fail")
	}

	// Truncated signature (length pre-check).
	good := mintToken(testSecret, `{"aud":"server","sid":"demo","exp":1700000600}`)
	tampered := good[:len(good)-2]
	if _, ok := v.Verify(tampered, "", ""); ok {
		t.Fatalf("truncated signature must fail")
	}
}

func TestVerify_NoDot(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	// No dot at all.
	if _, ok := v.Verify("abcdef", "", ""); ok {
		t.Fatalf("token without '.' must fail")
	}
	// Leading dot (dot == 0).
	tok := mintToken(testSecret, `{"aud":"server","sid":"demo","exp":1700000600}`)
	if _, ok := v.Verify("."+tok, "", ""); ok {
		t.Fatalf("token with '.' at index 0 must fail")
	}
	// Empty token.
	if _, ok := v.Verify("", "", ""); ok {
		t.Fatalf("empty token must fail")
	}
}

func TestVerify_BadBase64Payload(t *testing.T) {
	// Valid signature for a p that is NOT decodable base64url.
	// We sign p (raw string) with the right secret, but p contains a
	// character outside the base64url alphabet ('!') -> decode fails -> fail-closed.
	v := newVerifierAt(testSecret, "", nowTest)
	p := "not!base64url"
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(p))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	tok := p + "." + sig

	if _, ok := v.Verify(tok, "", ""); ok {
		t.Fatalf("invalid base64url payload must fail (fail-closed)")
	}
}

func TestVerify_BadJSONPayload(t *testing.T) {
	// p decodable as base64url but the content is not valid JSON.
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{not json`)

	if _, ok := v.Verify(tok, "", ""); ok {
		t.Fatalf("invalid JSON must fail (fail-closed)")
	}
}

func TestVerify_PaddingTolerated(t *testing.T) {
	// Incoming padding on the p segment must be tolerated at decode time.
	// We pick a payload whose RawURL encoding produces a p of length not a
	// multiple of 4 (so StdEncoding would have padding) and add it.
	v := newVerifierAt(testSecret, "", nowTest)
	payload := `{"aud":"server","sid":"demo","exp":1700000600}`
	rawP := base64.RawURLEncoding.EncodeToString([]byte(payload))
	// Recompute the standard padding.
	if pad := len(rawP) % 4; pad != 0 {
		paddedP := rawP + strings.Repeat("=", 4-pad)
		// The signature covers p as sent (with padding), as a client that
		// signed the padded string would do.
		mac := hmac.New(sha256.New, []byte(testSecret))
		mac.Write([]byte(paddedP))
		sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		tok := paddedP + "." + sig
		if _, ok := v.Verify(tok, "", ""); !ok {
			t.Fatalf("incoming padding on p must be tolerated")
		}
	} else {
		t.Skip("payload encoded without padding, case not covered here")
	}
}

func TestVerify_RotationPrev(t *testing.T) {
	// Token signed with the PREVIOUS secret: must be accepted when prev is
	// configured, rejected otherwise.
	tok := mintToken(prevSecret, `{"aud":"server","sid":"demo","exp":1700000600}`)

	withPrev := newVerifierAt(testSecret, prevSecret, nowTest)
	if _, ok := withPrev.Verify(tok, "", ""); !ok {
		t.Fatalf("rotation: token signed by prev must be accepted")
	}

	withoutPrev := newVerifierAt(testSecret, "", nowTest)
	if _, ok := withoutPrev.Verify(tok, "", ""); ok {
		t.Fatalf("without prev configured, a prev token must be rejected")
	}
}

func TestVerify_PrimaryStillWorksWithPrev(t *testing.T) {
	// With prev configured, the primary remains accepted.
	v := newVerifierAt(testSecret, prevSecret, nowTest)
	tok := mintToken(testSecret, `{"aud":"server","sid":"demo","exp":1700000600}`)
	if _, ok := v.Verify(tok, "", ""); !ok {
		t.Fatalf("primary must stay valid with prev configured")
	}
}

func TestVerify_EmptySecrets(t *testing.T) {
	// No secret -> no signature can match -> everything is rejected.
	v := newVerifierAt("", "", nowTest)
	tok := mintToken(testSecret, `{"aud":"server","sid":"demo","exp":1700000600}`)
	if _, ok := v.Verify(tok, "", ""); ok {
		t.Fatalf("with no secret at all, any token must be rejected")
	}
}

func TestVerify_SidNumericNeverCompared(t *testing.T) {
	// numeric sid (json.Number): must never block validation.
	v := newVerifierAt(testSecret, "", nowTest)
	tok := mintToken(testSecret, `{"aud":"server","sid":4242,"exp":1700000600}`)
	p, ok := v.Verify(tok, "", "")
	if !ok {
		t.Fatalf("numeric sid must stay valid")
	}
	if p.Sid.String() != "4242" {
		t.Fatalf("sid = %q, want 4242", p.Sid.String())
	}
}

func TestTokenFromRequest_Header(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/suggestion?q=paris", nil)
	r.Header.Set("X-PlaceSonar-Token", "header-token")
	if got := TokenFromRequest(r); got != "header-token" {
		t.Fatalf("TokenFromRequest header = %q, want header-token", got)
	}
}

func TestTokenFromRequest_Query(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/suggestion?q=paris&t=query-token", nil)
	if got := TokenFromRequest(r); got != "query-token" {
		t.Fatalf("TokenFromRequest query = %q, want query-token", got)
	}
}

func TestTokenFromRequest_HeaderWins(t *testing.T) {
	// Header takes precedence over ?t=.
	r := httptest.NewRequest(http.MethodGet, "/suggestion?t=query-token", nil)
	r.Header.Set("X-PlaceSonar-Token", "header-token")
	if got := TokenFromRequest(r); got != "header-token" {
		t.Fatalf("TokenFromRequest must prefer the header, got %q", got)
	}
}

func TestClientIP_XRealIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:5555"
	r.Header.Set("X-Real-IP", "203.0.113.10")
	// X-Forwarded-For must NOT be used.
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := ClientIP(r); got != "203.0.113.10" {
		t.Fatalf("ClientIP = %q, want 203.0.113.10 (X-Real-IP)", got)
	}
}

func TestClientIP_RemoteAddrFallback(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "198.51.100.7:42000"
	if got := ClientIP(r); got != "198.51.100.7" {
		t.Fatalf("ClientIP = %q, want 198.51.100.7 (host from RemoteAddr)", got)
	}
}

// TestMiddleware_ReadsViaHeaderAndQuery covers reading the token via the header
// AND via ?t= through the full middleware (401 if invalid, passes otherwise).
func TestMiddleware_ReadsViaHeaderAndQuery(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	srvTok := mintToken(testSecret, `{"aud":"server","sid":"demo","exp":1700000600}`)

	var passed bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		passed = true
		w.WriteHeader(http.StatusOK)
	})
	h := v.Middleware(next)

	// 1) Via header.
	passed = false
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q=paris", nil)
	req.Header.Set("X-PlaceSonar-Token", srvTok)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !passed {
		t.Fatalf("via header: code=%d passed=%v, want 200/true", rec.Code, passed)
	}

	// 2) Via ?t=.
	passed = false
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/suggestion?q=paris&t="+srvTok, nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !passed {
		t.Fatalf("via ?t=: code=%d passed=%v, want 200/true", rec.Code, passed)
	}

	// 3) Without token -> 401, next not called.
	passed = false
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/suggestion?q=paris", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || passed {
		t.Fatalf("without token: code=%d passed=%v, want 401/false", rec.Code, passed)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("401 Content-Type = %q, want application/json", ct)
	}

	// 4) Invalid token (wrong secret) -> 401.
	passed = false
	rec = httptest.NewRecorder()
	bad := mintToken("wrong", `{"aud":"server","sid":"demo","exp":1700000600}`)
	req = httptest.NewRequest(http.MethodGet, "/suggestion?q=paris", nil)
	req.Header.Set("X-PlaceSonar-Token", bad)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || passed {
		t.Fatalf("invalid token: code=%d passed=%v, want 401/false", rec.Code, passed)
	}
}

// TestMiddleware_BrowserOriginFromHeader checks that the middleware correctly
// reads the Origin from the request header for a browser token.
func TestMiddleware_BrowserOriginFromHeader(t *testing.T) {
	v := newVerifierAt(testSecret, "", nowTest)
	origin := "https://shop.example"
	tok := mintToken(testSecret, `{"o":"`+origin+`","sid":"shop123","exp":1700000600}`)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := v.Middleware(next)

	// Correct Origin -> 200.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q=paris", nil)
	req.Header.Set("X-PlaceSonar-Token", tok)
	req.Header.Set("Origin", origin)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("correct Origin: code=%d, want 200", rec.Code)
	}

	// Missing Origin -> 401.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/suggestion?q=paris", nil)
	req.Header.Set("X-PlaceSonar-Token", tok)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing Origin: code=%d, want 401", rec.Code)
	}
}

// b64urlOpenssl reproduces `openssl base64 -A | tr '+/' '-_' | tr -d '='`:
// standard base64 encoding, +/ -> -_, padding removal. This is exactly the
// b64url() pipeline of gen-token.sh.
func b64urlOpenssl(t *testing.T, input []byte) string {
	t.Helper()
	cmd := exec.Command("openssl", "base64", "-A")
	cmd.Stdin = strings.NewReader(string(input))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("openssl base64 failed: %v", err)
	}
	s := strings.TrimSpace(string(out))
	s = strings.ReplaceAll(s, "+", "-")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "=", "")
	return s
}

// TestCrossCheck_OpenSSL computes the reference signature via openssl (like
// gen-token.sh: printf payload | openssl dgst -sha256 -hmac SECRET -binary |
// b64url) and checks that Verify accepts the resulting token. Skips if openssl
// is absent.
func TestCrossCheck_OpenSSL(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl unavailable, cross-check skipped")
	}

	payload := `{"aud":"server","sid":"demo","exp":1700000600}`

	// P = b64url(payload), reproduced with openssl (the gen-token.sh path).
	p := b64urlOpenssl(t, []byte(payload))

	// SIG = b64url(HMAC_SHA256(secret, P)) via openssl dgst.
	cmd := exec.Command("openssl", "dgst", "-sha256", "-hmac", testSecret, "-binary")
	cmd.Stdin = strings.NewReader(p)
	rawSig, err := cmd.Output()
	if err != nil {
		t.Fatalf("openssl dgst failed: %v", err)
	}
	sig := b64urlOpenssl(t, rawSig)
	token := p + "." + sig

	// Sanity: our Go encoding must produce the same P as openssl.
	if goP := base64.RawURLEncoding.EncodeToString([]byte(payload)); goP != p {
		t.Fatalf("P encoding mismatch: go=%q openssl=%q", goP, p)
	}

	v := newVerifierAt(testSecret, "", nowTest)
	if _, ok := v.Verify(token, "", ""); !ok {
		t.Fatalf("openssl reference token rejected by Verify: %q", token)
	}
}
