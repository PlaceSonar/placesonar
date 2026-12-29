package scoring

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// envExample reads the PLACESONAR_* variables of the documented configuration.
func envExample(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("../../../.env.example")
	if err != nil {
		t.Skip("no .env.example (building outside the repository)")
	}
	vars := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.HasPrefix(k, "PLACESONAR_") {
			vars[k] = v
		}
	}
	return vars
}

// TestEnvExampleMatchesDefaults: copying .env.example must not change the scale,
// and every weight must be documented there under a name the code reads.
func TestEnvExampleMatchesDefaults(t *testing.T) {
	vars := envExample(t)
	for k, v := range vars {
		t.Setenv(k, v)
	}
	if got, err := WeightsFromEnv(); err != nil || !reflect.DeepEqual(got, DefaultWeights()) {
		t.Errorf("weights differ: %v\n got %+v\nwant %+v", err, got, DefaultWeights())
	}
	if got := StopWordsFromEnv(); !reflect.DeepEqual(got, stopWords) {
		t.Errorf("stop words differ: %v", got)
	}

	versions := map[string]string{computeVersion(DefaultWeights(), ""): "the defaults"}
	weightVars := 0
	for k, v := range vars {
		if !strings.HasPrefix(k, "PLACESONAR_W_") {
			continue
		}
		weightVars++
		t.Setenv(k, "7777")
		weights, err := WeightsFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		version := computeVersion(weights, "")
		if other, dup := versions[version]; dup {
			t.Errorf("%s has the same effect as %s", k, other)
		}
		versions[version] = k
		t.Setenv(k, v)
	}
	w := DefaultWeights()
	if want := reflect.TypeOf(w).NumField() - 2 + len(w.TypeScores) + len(w.NoiseKeys); weightVars != want {
		t.Errorf(".env.example documents %d weights, the code has %d", weightVars, want)
	}
}

// TestInvalidWeights: every wrong value is reported at once, by name.
func TestInvalidWeights(t *testing.T) {
	t.Setenv("PLACESONAR_W_TYPE_HOUSE", "25O")
	t.Setenv("PLACESONAR_W_NOISE_SHOP", "1.5")
	t.Setenv("PLACESONAR_W_COMPLETENESS_STREET", " 210 ")
	w, err := WeightsFromEnv()
	if err == nil || !strings.Contains(err.Error(), `PLACESONAR_W_TYPE_HOUSE: "25O"`) || !strings.Contains(err.Error(), "PLACESONAR_W_NOISE_SHOP") {
		t.Errorf("err = %v", err)
	}
	if w.Street != 210 {
		t.Errorf("Street = %d, want 210", w.Street)
	}
}

func TestConfigureRefreshesVersion(t *testing.T) {
	w, v := weights, Version
	defer func() { weights, Version = w, v }()
	Configure(DefaultWeights(), "street|!shop")
	first := Version
	Configure(DefaultWeights(), "street|!amenity")
	if first == v || first == Version {
		t.Error("changing the Photon filters must change Version")
	}
}
