// Package auth verifies HMAC tokens (faithful to the historical njs, see
// SPEC ADAPTATION 1).
//
// Token format: base64url(payloadJSON) "." base64url(HMAC_SHA256(secret, p))
// where p is the FIRST base64url-encoded segment. The HMAC covers the encoded
// string p, never the decoded JSON.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Payload is the decoded content of a token.
type Payload struct {
	O   string      `json:"o"`            // origin (browser token)
	Aud string      `json:"aud"`          // "server" | "" (browser)
	Sid json.Number `json:"sid"`          // may be numeric; NEVER compared
	Exp int64       `json:"exp"`          // unix seconds
	IP  string      `json:"ip,omitempty"` // optional IP pin (server token)
}

// Verifier verifies tokens with secret rotation.
type Verifier struct {
	secrets [][]byte
	now     func() int64
}

// NewVerifier builds a Verifier with the primary secret and (optionally) the
// previous secret for rotation. The primary secret is tried first, then the
// previous one. An empty secret is ignored (notably prev when no rotation is
// in progress).
func NewVerifier(primary, prev string) *Verifier {
	var secrets [][]byte
	if primary != "" {
		secrets = append(secrets, []byte(primary))
	}
	if prev != "" {
		secrets = append(secrets, []byte(prev))
	}
	return &Verifier{
		secrets: secrets,
		now:     func() int64 { return time.Now().Unix() },
	}
}

// sign computes base64url(HMAC_SHA256(secret, p)) without padding, like the njs.
func sign(secret []byte, p string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(p))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// decodePayload decodes the payload JSON, tolerant of the sid field.
//
// The contract fixes Sid as json.Number, but sid is NEVER compared and may
// arrive either as a JSON string (the scripts/gen-token.sh case: "sid":"demo")
// or as a JSON number ("sid":4242). A direct json.Unmarshal into json.Number
// would fail on the string form and wrongly fail the whole verification (the
// njs, for its part, accepts any sid). So we decode sid into a RawMessage and
// strip the surrounding quotes, if any, before storing it in json.Number. The
// other fields are decoded normally.
func decodePayload(raw []byte) (Payload, error) {
	var aux struct {
		O   string          `json:"o"`
		Aud string          `json:"aud"`
		Sid json.RawMessage `json:"sid"`
		Exp int64           `json:"exp"`
		IP  string          `json:"ip,omitempty"`
	}
	if err := json.Unmarshal(raw, &aux); err != nil {
		return Payload{}, err
	}
	sid := strings.TrimSpace(string(aux.Sid))
	// JSON string -> strip the quotes to get the raw value.
	if len(sid) >= 2 && sid[0] == '"' && sid[len(sid)-1] == '"' {
		var s string
		if err := json.Unmarshal(aux.Sid, &s); err == nil {
			sid = s
		}
	}
	if sid == "null" {
		sid = ""
	}
	return Payload{
		O:   aux.O,
		Aud: aux.Aud,
		Sid: json.Number(sid),
		Exp: aux.Exp,
		IP:  aux.IP,
	}, nil
}

// Verify validates the signature, the expiration, and depending on aud the
// Origin or the IP. Fail-closed: any error (segmentation, base64url decoding,
// JSON) returns (nil, false). Faithfully reproduces the semantics of the njs
// verify().
func (v *Verifier) Verify(token, origin, clientIP string) (*Payload, bool) {
	if token == "" {
		return nil, false
	}

	// Split on the FIRST dot. dot < 1 also rejects a missing dot
	// (strings.Index returns -1) and a leading dot (dot == 0).
	dot := strings.Index(token, ".")
	if dot < 1 {
		return nil, false
	}
	p := token[:dot]
	sig := token[dot+1:]

	// Constant-time comparison: length pre-check THEN hmac.Equal.
	sigBytes := []byte(sig)
	ok := false
	for _, secret := range v.secrets {
		expected := sign(secret, p)
		if len(expected) == len(sig) && hmac.Equal([]byte(expected), sigBytes) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, false
	}

	// base64url decoding WITHOUT padding; we tolerate any incoming padding.
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(p, "="))
	if err != nil {
		return nil, false
	}

	payload, err := decodePayload(raw)
	if err != nil {
		return nil, false
	}

	// exp missing => 0 => invalid; reject if exp < now().
	if payload.Exp == 0 || payload.Exp < v.now() {
		return nil, false
	}

	// Server token (no browser Origin). Marked explicitly so a browser token
	// can never bypass the Origin check. Optional IP pin: if ip is set, the
	// calling IP must match.
	if payload.Aud == "server" {
		if payload.IP != "" && payload.IP != clientIP {
			return nil, false
		}
		return &payload, true
	}

	// Browser token: must match the signed Origin.
	if payload.O == "" || payload.O != origin {
		return nil, false
	}
	return &payload, true
}

// Middleware returns 401 (JSON) if the token is missing or invalid, otherwise
// delegates, with the payload in the context (see FromContext). The client IP
// comes from X-Real-IP (see ClientIP).
func (v *Verifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := TokenFromRequest(r)
		payload, ok := v.Verify(token, requestOrigin(r), ClientIP(r))
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), payloadKey{}, payload)))
	})
}

type payloadKey struct{}

// FromContext returns the payload of the verified token, or nil.
func FromContext(ctx context.Context) *Payload {
	p, _ := ctx.Value(payloadKey{}).(*Payload)
	return p
}

// requestOrigin returns the origin of the calling page. Browsers do not send
// Origin on a same-origin GET: the Referer tells it then. A page can no more
// forge the Referer of another site than its Origin.
func requestOrigin(r *http.Request) string {
	if o := r.Header.Get("Origin"); o != "" {
		return o
	}
	u, err := url.Parse(r.Referer())
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// TokenFromRequest reads the token from the X-PlaceSonar-Token header, otherwise ?t=.
func TokenFromRequest(r *http.Request) string {
	if t := r.Header.Get("X-PlaceSonar-Token"); t != "" {
		return t
	}
	return r.URL.Query().Get("t")
}

// ClientIP returns the client IP: X-Real-IP (set by your front / reverse proxy)
// otherwise the host from RemoteAddr. NOT X-Forwarded-For.
//
// SECURITY: X-Real-IP is only trustworthy when a trusted reverse proxy sets it
// and strips any client-supplied value. If the service is exposed directly,
// X-Real-IP is client-controlled and server-token IP pinning offers no real
// protection — terminate at a proxy you control, or rely on RemoteAddr.
func ClientIP(r *http.Request) string {
	if ip := r.Header.Get("X-Real-IP"); ip != "" {
		return ip
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
