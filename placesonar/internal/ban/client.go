// Package ban queries Addok on the Base Adresse Nationale (BAN), the official
// French address database: an optional second source next to Photon.
package ban

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"placesonar/internal/photon"
)

// CountryCode is the only country the BAN covers.
const CountryCode = "fr"

// limit is the number of addresses asked for.
const limit = 10

// Circuit breaker: after breakerThreshold failures in a row, Addok is left alone
// for breakerCooldown, so that an outage does not slow every request down.
const (
	breakerThreshold = 3
	breakerCooldown  = 5 * time.Second
)

// ErrSkipped is returned without calling Addok while the breaker is open.
var ErrSkipped = errors.New("ban: skipped after repeated failures")

// Client queries a private Addok instance.
type Client struct {
	baseURL string
	timeout time.Duration
	http    *http.Client

	failures  atomic.Int32
	openUntil atomic.Int64 // unix nanoseconds
}

// NewClient builds a client, or returns nil when baseURL is empty (BAN disabled).
func NewClient(baseURL string, timeout time.Duration) *Client {
	if baseURL == "" {
		return nil
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		timeout: timeout,
		http: &http.Client{Transport: &http.Transport{
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 20,
			IdleConnTimeout:     90 * time.Second,
		}},
	}
}

// response is the GeoJSON of Addok.
type response struct {
	Features []struct {
		Geometry   photon.Geometry `json:"geometry"`
		Properties struct {
			Type        string `json:"type"`
			Name        string `json:"name"`
			HouseNumber string `json:"housenumber"`
			Street      string `json:"street"`
			Postcode    string `json:"postcode"`
			City        string `json:"city"`
			// Context is "61, Orne, Normandie", or "974, La Réunion".
			Context string `json:"context"`
		} `json:"properties"`
	} `json:"features"`
}

// types maps the types of the BAN to those of Photon. The cities are left out:
// Photon has them all, ordered by importance.
var types = map[string]string{"housenumber": "house", "street": "street", "locality": "locality"}

// Search returns the addresses found for q, in the format of Photon. The time
// allowed is short: the BAN completes the answer, it must not delay it.
func (c *Client) Search(ctx context.Context, q, lang string) ([]photon.Feature, error) {
	if time.Now().UnixNano() < c.openUntil.Load() {
		return nil, ErrSkipped
	}
	features, err := c.search(ctx, q, lang)
	if err == nil {
		c.failures.Store(0)
	} else if c.failures.Add(1) >= breakerThreshold {
		c.openUntil.Store(time.Now().Add(breakerCooldown).UnixNano())
	}
	return features, err
}

func (c *Client) search(ctx context.Context, q, lang string) ([]photon.Feature, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	params := url.Values{"q": {q}, "limit": {strconv.Itoa(limit)}, "autocomplete": {"1"}}
	resp, err := c.get(ctx, "/search/?"+params.Encode())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// Addok refuses what it cannot search (too short, too long): no result.
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ban: unexpected status %d", resp.StatusCode)
	}
	var out response
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("ban: decode response: %w", err)
	}

	country := "France"
	if lang == "de" {
		country = "Frankreich"
	}
	features := make([]photon.Feature, 0, len(out.Features))
	for _, f := range out.Features {
		b := f.Properties
		kind, ok := types[b.Type]
		if !ok {
			continue
		}
		p := photon.Properties{
			Type: kind, Name: b.Name, HouseNumber: b.HouseNumber, Street: b.Street,
			Postcode: b.Postcode, City: b.City,
			Country: country, CountryCode: strings.ToUpper(CountryCode), Source: photon.SourceBAN,
		}
		if kind == "house" {
			p.Name = "" // "12 Le Bourg"
		}
		if parts := strings.Split(b.Context, ", "); len(parts) >= 2 {
			p.State = parts[len(parts)-1]
			if len(parts) > 2 {
				p.County = parts[1]
			}
		}
		features = append(features, photon.Feature{Geometry: f.Geometry, Properties: p})
	}
	return features, nil
}

// Ping reports whether Addok answers (for /health).
func (c *Client) Ping(ctx context.Context) error {
	resp, err := c.get(ctx, "/search/?q=paris&limit=1")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ban: unexpected status %d", resp.StatusCode)
	}
	return nil
}

func (c *Client) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, errors.New("ban: invalid URL")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Without the URL: it holds the address being typed, and errors are logged.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("ban: request: %w", err)
	}
	return resp, nil
}
