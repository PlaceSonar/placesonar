package photon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client queries a private Photon instance.
type Client struct {
	baseURL string
	http    *http.Client
	limit   int
	// layers (deliverable layers) injected into every request. Empty → no
	// layer parameter is sent.
	layers []string
	// osmTags are pre-computed (each excluded key prefixed with "!") and
	// injected into every request. Empty → no osm_tag parameter is sent.
	osmTags []string
}

// NewClient builds a Photon client with a fixed timeout and limit, plus the
// filters injected into every request: layers (deliverable layers) and
// excludeOSMTags (excluded osm keys, prefixed with "!" by the client). An empty
// list disables the corresponding parameter. The Transport reuses connections
// (keep-alive) to Photon.
func NewClient(baseURL string, timeout time.Duration, limit int, layers []string, excludeOSMTags []string) *Client {
	osmTags := make([]string, 0, len(excludeOSMTags))
	for _, tag := range excludeOSMTags {
		osmTags = append(osmTags, "!"+tag)
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 20,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		limit:   limit,
		layers:  layers,
		osmTags: osmTags,
	}
}

// buildParams builds the EXACT parameters sent to Photon (fixed limit +
// injected deliverable layers). Single source shared by Search and RequestInfo.
func (c *Client) buildParams(q, lang, countrycode string) url.Values {
	params := url.Values{}
	params.Set("q", q)
	params.Set("limit", strconv.Itoa(c.limit))
	if lang != "" {
		params.Set("lang", lang)
	}
	if countrycode != "" {
		params.Set("countrycode", countrycode)
	}
	// Configurable deliverable layers (default: street, house, locality, city).
	if len(c.layers) > 0 {
		params["layer"] = c.layers
	}
	// Exclude non-address POIs (Photon exclusion syntax: osm_tag=!key).
	// Configurable list; each key is already prefixed with "!".
	if len(c.osmTags) > 0 {
		params["osm_tag"] = c.osmTags
	}
	return params
}

// RequestInfo returns the URL and parameters that WOULD be sent to Photon for
// (q, lang, countrycode), identical to those of Search — exposed in debug mode.
func (c *Client) RequestInfo(q, lang, countrycode string) (string, url.Values) {
	p := c.buildParams(q, lang, countrycode)
	return c.baseURL + "/api?" + p.Encode(), p
}

// Search queries Photon for the query q. The limit sent to Photon is always
// c.limit (fixed, see SPEC §8). lang and countrycode are added only when they
// are non-empty. The default deliverable layers are injected (street, house,
// locality, city). The ctx (timeout) is propagated; a status != 200 produces
// an error.
func (c *Client) Search(ctx context.Context, q, lang, countrycode string) (*Response, error) {
	reqURL := c.baseURL + "/api?" + c.buildParams(q, lang, countrycode).Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("photon: build request: %w", err)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// Without the URL: it holds the address being typed, and errors are logged.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("photon: request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("photon: unexpected status %d", resp.StatusCode)
	}

	var out Response
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("photon: decode response: %w", err)
	}
	return &out, nil
}
