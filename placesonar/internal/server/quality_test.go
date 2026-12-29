package server

import (
	"cmp"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"placesonar/internal/auth"
	"placesonar/internal/cache"
	"placesonar/internal/config"
	"placesonar/internal/photon"
	"placesonar/internal/scoring"
	"placesonar/internal/textnorm"
)

// The quality test types real French addresses and counts the right suggestions.
// Photon and Addok are replayed from testdata/quality_answers.json.gz, recorded on
// the whole of France. A change in what is SENT to them needs a new recording:
//
//	QUALITY_PHOTON=http://… QUALITY_BAN=http://… go test ./internal/server -run TestQuality
const (
	qualityCases   = "testdata/quality_cases.json"
	qualityAnswers = "testdata/quality_answers.json.gz"
)

// qualityWant holds the right suggestions, per set of cases: in first position,
// and among the 8. Raise the figures when the ranking gets better; lower one only
// on purpose.
var qualityWant = map[string]map[string][2]int{
	"photon": {
		"address": {64, 66}, "typing": {30, 32}, "official hamlet": {14, 14},
		"OSM hamlet": {35, 35}, "city": {58, 58}, "city typing": {28, 38}, "complement": {64, 66},
	},
	"ban": {
		"address": {69, 70}, "typing": {35, 37}, "official hamlet": {35, 35},
		"OSM hamlet": {34, 34}, "city": {58, 58}, "city typing": {28, 38}, "complement": {69, 70},
	},
}

// complements are added in turn to the "address" cases, which must give the same
// suggestions: the figures of the two sets are equal.
var complements = []string{
	"%s bâtiment B", "appartement 3, %s", "%s, 2eme etage", "%s appt 12", "esc 2 %s", "%s chez Dupont",
	"résidence les Lilas %s", "%s bat", "%s, bât. C, escalier 1, 3e étage", "résidence Voltaire appt 5, %s",
}

type qualityCase struct {
	Set, Q, Number, Street, Postcode, City string
	Lat                                    float64 // cities only
}

func (c qualityCase) matches(s scoring.Suggestion) bool {
	if c.Lat != 0 {
		return s.Type == "city" && math.Abs(s.Lat-c.Lat) < 0.12
	}
	same := func(a, b string) bool {
		return strings.ReplaceAll(textnorm.Normalize(a), " ", "") == strings.ReplaceAll(textnorm.Normalize(b), " ", "")
	}
	return same(s.Street, c.Street) && same(s.HouseNumber, c.Number) && (s.Postcode == c.Postcode || same(s.City, c.City))
}

// replay answers from the recording, or fills it from a real server.
type replay struct {
	t       *testing.T
	mu      sync.Mutex
	answers map[string]json.RawMessage
	servers map[string]string // "photon" and "ban" → real server, when recording
}

func (r *replay) handler(source string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		key := source + " " + req.URL.Path + "?" + req.URL.Query().Encode()
		r.mu.Lock()
		body, ok := r.answers[key]
		r.mu.Unlock()
		if base := r.servers[source]; !ok && base != "" {
			resp, err := http.Get(base + req.URL.RequestURI())
			if err != nil {
				r.t.Errorf("recording: %v", err)
				return
			}
			defer resp.Body.Close()
			if body, err = io.ReadAll(resp.Body); err != nil || resp.StatusCode != http.StatusOK {
				r.t.Errorf("recording %s: status %d, %v", key, resp.StatusCode, err)
				return
			}
			r.mu.Lock()
			r.answers[key] = body
			r.mu.Unlock()
		} else if !ok {
			r.t.Errorf("not recorded, see the comment above: %s", key)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(body)
	}
}

func TestQuality(t *testing.T) {
	var cases []qualityCase
	if b, err := os.ReadFile(qualityCases); err != nil {
		t.Fatal(err)
	} else if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		if c.Set == "address" {
			c.Set, c.Q = "complement", fmt.Sprintf(complements[i%len(complements)], c.Q)
			cases = append(cases, c)
		}
	}
	r := &replay{t: t, answers: map[string]json.RawMessage{}, servers: map[string]string{
		"photon": os.Getenv("QUALITY_PHOTON"), "ban": os.Getenv("QUALITY_BAN"),
	}}
	recording := r.servers["photon"] != "" && r.servers["ban"] != ""
	if !recording {
		loadAnswers(t, &r.answers)
	}

	photonSrv, banSrv := httptest.NewServer(r.handler("photon")), httptest.NewServer(r.handler("ban"))
	defer photonSrv.Close()
	defer banSrv.Close()

	for mode, want := range qualityWant {
		t.Setenv("PLACESONAR_HMAC_SECRET", testSecret)
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		cfg.PhotonTimeout, cfg.BANTimeout = 10*time.Second, 10*time.Second
		if mode == "ban" {
			cfg.BANURL = banSrv.URL
		}
		pc := photon.NewClient(photonSrv.URL, 10*time.Second, cfg.PhotonLimit, cfg.PhotonLayers, cfg.PhotonExcludeOSMTags)
		s := New(cfg, auth.NewVerifier(testSecret, ""), pc, cache.New(deadRedisAddr, 0, time.Hour, time.Minute))

		got, total := map[string][2]int{}, map[string]int{}
		var missed []string
		for _, c := range cases {
			_, resp := call(t, s, url.Values{"q": {c.Q}, "countrycode": {"fr"}, "lang": {"fr"}, "limit": {"8"}}.Encode())
			n := got[c.Set]
			total[c.Set]++
			found := false
			for i, sug := range resp.Suggestions {
				if found = c.matches(sug); found {
					n[1]++
					if i == 0 {
						n[0]++
					}
					break
				}
			}
			got[c.Set] = n
			if !found {
				missed = append(missed, c.Set+": "+c.Q)
			}
		}
		for set, n := range got {
			w := want[set]
			t.Logf("%-7s %-16s first %3d (want %3d), among 8 %3d (want %3d), of %d", mode, set, n[0], w[0], n[1], w[1], total[set])
			if n[0] < w[0] || n[1] < w[1] {
				t.Errorf("%s, %s: the suggestions got worse", mode, set)
			}
		}
		if len(want) != len(got) {
			t.Errorf("%s: %d sets of cases, %d expected", mode, len(got), len(want))
		}
		if t.Failed() {
			t.Logf("%s, not found: %s", mode, strings.Join(missed, "\n\t"))
		}
	}
	if recording {
		saveAnswers(t, r.answers)
	}
}

func loadAnswers(t *testing.T, out *map[string]json.RawMessage) {
	t.Helper()
	f, err := os.Open(qualityAnswers)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(z).Decode(out); err != nil {
		t.Fatal(err)
	}
}

func saveAnswers(t *testing.T, answers map[string]json.RawMessage) {
	t.Helper()
	f, err := os.Create(qualityAnswers)
	if err != nil {
		t.Fatal(err)
	}
	z, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
	if err := cmp.Or(json.NewEncoder(z).Encode(answers), z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
}
