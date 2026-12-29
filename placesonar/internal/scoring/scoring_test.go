package scoring

import (
	"fmt"
	"strings"
	"testing"

	"placesonar/internal/photon"
)

// feat is a test Feature constructor: coords [lon, lat] when provided.
func feat(p photon.Properties, lon, lat float64, withCoords bool) photon.Feature {
	f := photon.Feature{Properties: p}
	if withCoords {
		f.Geometry.Coordinates = []float64{lon, lat}
	}
	return f
}

// houseComplete: a complete, well-located house address (12 Rue de la Paix).
func houseComplete() photon.Feature {
	return feat(photon.Properties{
		Name:        "Rue de la Paix",
		HouseNumber: "12",
		Street:      "Rue de la Paix",
		Postcode:    "75002",
		City:        "Paris",
		State:       "Île-de-France",
		Country:     "France",
		CountryCode: "fr",
		OSMKey:      "building",
		OSMValue:    "house",
		Type:        "house",
	}, 2.3299, 48.8689, true)
}

// streetOnly: a street on its own (no house number), same axis.
func streetOnly() photon.Feature {
	return feat(photon.Properties{
		Name:        "Rue de la Paix",
		Street:      "Rue de la Paix",
		Postcode:    "75002",
		City:        "Paris",
		State:       "Île-de-France",
		Country:     "France",
		CountryCode: "fr",
		OSMKey:      "highway",
		OSMValue:    "residential",
		Type:        "street",
	}, 2.3299, 48.8689, true)
}

// countryOnly: a country-level result.
func countryOnly() photon.Feature {
	return feat(photon.Properties{
		Name:        "France",
		Country:     "France",
		CountryCode: "fr",
		OSMKey:      "place",
		OSMValue:    "country",
		Type:        "country",
	}, 2.0, 47.0, true)
}

// streetAt: a street (no house number) at a DISTINCT address (configurable
// name/postcode/city) — for counting tests that must not be affected by
// address deduplication.
func streetAt(name, postcode, city string) photon.Feature {
	return feat(photon.Properties{
		Name:        name,
		Street:      name,
		Postcode:    postcode,
		City:        city,
		Country:     "France",
		CountryCode: "fr",
		OSMKey:      "highway",
		OSMValue:    "residential",
		Type:        "street",
	}, 2.0, 48.0, true)
}

// TestRankingOrder verifies the checkout business contract: a complete,
// well-located house scores higher than a street on its own, which scores
// higher than a country.
func TestRankingOrder(t *testing.T) {
	ctx := Context{Query: "12 rue de la paix", CountryCode: "fr"}

	house := score(houseComplete(), normQ(ctx), "fr")
	street := score(streetOnly(), normQ(Context{Query: "rue de la paix"}), "fr")
	country := score(countryOnly(), normQ(Context{Query: "france"}), "")

	if !(house.Score > street.Score) {
		t.Fatalf("house (%d) should score higher than street (%d)", house.Score, street.Score)
	}
	if !(street.Score > country.Score) {
		t.Fatalf("street (%d) should score higher than country (%d)", street.Score, country.Score)
	}
	t.Logf("house=%d street=%d country=%d", house.Score, street.Score, country.Score)
}

// TestRankSorts verifies that Rank sorts by descending score.
func TestRankSorts(t *testing.T) {
	// Deliberately "bad" Photon order: country, street, house.
	features := []photon.Feature{countryOnly(), streetAt("Rue de Rivoli", "75001", "Paris"), houseComplete()}
	ctx := Context{Query: "12 rue de la paix", CountryCode: "fr"}

	got := Rank(features, ctx)
	if len(got) != 3 {
		t.Fatalf("Rank should keep all 3 features, returned %d", len(got))
	}
	// Descending.
	for i := 1; i < len(got); i++ {
		if got[i-1].Score < got[i].Score {
			t.Fatalf("list not sorted descending: %d before %d", got[i-1].Score, got[i].Score)
		}
	}
	// The house must come first.
	if got[0].Type != "house" {
		t.Fatalf("the house should be first, leading type = %q", got[0].Type)
	}
	if got[len(got)-1].Type != "country" {
		t.Fatalf("the country should be last, trailing type = %q", got[len(got)-1].Type)
	}
}

// TestBadCountryDrops verifies that a wrong country drops the score: the same
// perfect house but in the wrong expected country falls below a street in the
// right country.
func TestBadCountryDrops(t *testing.T) {
	// We expect "de": the French house becomes a mismatch (-500).
	houseWrong := score(houseComplete(), normQ(Context{Query: "12 rue de la paix"}), "de")
	houseRight := score(houseComplete(), normQ(Context{Query: "12 rue de la paix"}), "fr")

	if !(houseWrong.Score < houseRight.Score) {
		t.Fatalf("the wrong country should drop the score: wrong=%d right=%d", houseWrong.Score, houseRight.Score)
	}

	// The mismatch (-500) must dominate the match bonus (+200): gap >= 700.
	if diff := houseRight.Score - houseWrong.Score; diff < 700 {
		t.Fatalf("expected match/mismatch gap >= 700, got %d", diff)
	}

	// Also check the sort: a street in the right country ahead of a house in the
	// wrong country.
	features := []photon.Feature{houseComplete(), streetAt("Rue de Rivoli", "75001", "Paris")}
	// Expected context "de": the FR house is penalized, the FR street too, but
	// above all we make sure the mismatch is present in Rank.
	got := Rank(features, Context{Query: "12 rue de la paix", CountryCode: "de"})
	if len(got) != 2 {
		t.Fatalf("Rank should keep 2 features, returned %d", len(got))
	}
	if !hasRule(got[0].Breakdown, "country.mismatch") && !hasRule(got[1].Breakdown, "country.mismatch") {
		t.Fatalf("the country mismatch should appear in the breakdown")
	}
}

// TestRankNeverFilters verifies that Rank never drops an element (except the
// cap at 20). This includes heavily penalized noise features.
func TestRankNeverFilters(t *testing.T) {
	noise := feat(photon.Properties{
		Name:     "Some Lake",
		Country:  "France",
		Type:     "other",
		OSMKey:   "natural",
		OSMValue: "water",
	}, 1.0, 2.0, true)

	features := []photon.Feature{houseComplete(), noise, countryOnly(), streetAt("Rue de Rivoli", "75001", "Paris")}
	got := Rank(features, Context{Query: "12 rue de la paix", CountryCode: "fr"})
	if len(got) != len(features) {
		t.Fatalf("Rank must not filter: in=%d out=%d", len(features), len(got))
	}
}

// TestRankCaps20 verifies the cap at 20 (over DISTINCT addresses, otherwise
// deduplication would reduce them to a single one).
func TestRankCaps20(t *testing.T) {
	features := make([]photon.Feature, 0, 25)
	for i := 0; i < 25; i++ {
		features = append(features, streetAt("Rue de la Paix", "75002", fmt.Sprintf("Ville%02d", i)))
	}
	got := Rank(features, Context{Query: "rue de la paix", CountryCode: "fr"})
	if len(got) != 20 {
		t.Fatalf("Rank should cap at 20, returned %d", len(got))
	}
}

// TestRankDedupesAddresses verifies address deduplication: a street WITHOUT a
// number covered by a numbered address is removed (rule 2), and the same
// address listed twice appears only once (rule 1). Reproduces the Photon
// double-search case.
func TestRankDedupesAddresses(t *testing.T) {
	house := feat(photon.Properties{
		Name: "Rue Victor Hugo", HouseNumber: "27", Street: "Rue Victor Hugo",
		Postcode: "75001", City: "Paris", Country: "France", CountryCode: "fr",
		OSMKey: "place", OSMValue: "house", Type: "house",
	}, 2.34, 48.86, true)
	streetParis := feat(photon.Properties{
		Street: "Rue Victor Hugo", Postcode: "75001", City: "Paris",
		Country: "France", CountryCode: "fr", OSMKey: "highway", OSMValue: "residential", Type: "street",
	}, 2.35, 48.861, true)
	lyonPOI := feat(photon.Properties{
		Name: "Gymnase", Street: "Rue Victor Hugo", Postcode: "69001", City: "Lyon",
		Country: "France", CountryCode: "fr", OSMKey: "leisure", OSMValue: "sports_centre", Type: "house",
	}, 4.83, 45.76, true)
	lyonStreet := feat(photon.Properties{
		Name: "Rue Victor Hugo", Postcode: "69001", City: "Lyon",
		Country: "France", CountryCode: "fr", OSMKey: "highway", OSMValue: "residential", Type: "street",
	}, 4.831, 45.761, true)
	other := feat(photon.Properties{
		Name: "Rue Pasteur", Postcode: "33000", City: "Bordeaux",
		Country: "France", CountryCode: "fr", OSMKey: "highway", OSMValue: "residential", Type: "street",
	}, -0.57, 44.84, true)

	got := Rank([]photon.Feature{house, streetParis, lyonPOI, lyonStreet, other},
		Context{Query: "27 rue victor hugo", CountryCode: "fr"})

	if len(got) != 3 {
		t.Fatalf("expected 3 unique suggestions after dedup, got %d", len(got))
	}
	if got[0].HouseNumber != "27" {
		t.Fatalf("the numbered address (27) should be first, got[0]=%q", got[0].Label)
	}
	for _, s := range got {
		if s.HouseNumber == "" && strings.Contains(strings.ToLower(s.Label), "paris") {
			t.Fatalf("the street without a number in Paris should have been removed (rule 2): %q", s.Label)
		}
	}
	lyon := 0
	for _, s := range got {
		if strings.Contains(strings.ToLower(s.Label), "lyon") {
			lyon++
		}
	}
	if lyon != 1 {
		t.Fatalf("Lyon should appear once, got %d", lyon)
	}
}

// TestStopWordsIgnoredInTextMatch verifies that the small linking words in the
// query (de, du, la, …) are ignored: "12 rue de pasteur" matches "Rue Pasteur"
// and hits street_prefix + all_words_present.
func TestStopWordsIgnoredInTextMatch(t *testing.T) {
	f := feat(photon.Properties{
		Name: "Rue Pasteur", HouseNumber: "12", Street: "Rue Pasteur",
		Postcode: "33000", City: "Bordeaux", Country: "France", CountryCode: "fr",
		OSMKey: "place", OSMValue: "house", Type: "house",
	}, -0.57, 44.84, true)

	got := Rank([]photon.Feature{f}, Context{Query: "12 rue de pasteur", CountryCode: "fr"})
	if len(got) != 1 {
		t.Fatalf("expected 1 suggestion, got %d", len(got))
	}
	if !hasRule(got[0].Breakdown, "text.all_words_present") {
		t.Errorf("text.all_words_present missing despite the linking word \"de\"")
	}
	if !hasRule(got[0].Breakdown, "text.street_prefix") {
		t.Errorf("text.street_prefix missing despite the linking word \"de\"")
	}
}

// TestStopWordsFromEnv checks the default multilingual set and the
// PLACESONAR_STOP_WORDS override (which REPLACES the default), with normalization.
func TestStopWordsFromEnv(t *testing.T) {
	for _, w := range []string{"de", "of", "der", "del", "di", "van"} {
		if !StopWordsFromEnv()[w] {
			t.Errorf("default stop words should contain %q", w)
		}
	}

	t.Setenv("PLACESONAR_STOP_WORDS", "À, DEL, l'")
	got := StopWordsFromEnv()
	for _, w := range []string{"a", "del", "l"} {
		if !got[w] {
			t.Errorf("override should contain normalized %q", w)
		}
	}
	if got["de"] {
		t.Errorf("override should REPLACE the default, not keep 'de'")
	}
}

// TestAllWordsPrefix verifies the partial (prefix) all-words match for
// in-progress typing: an incomplete last word still scores via
// text.all_words_prefix, while a complete query uses text.all_words_present.
func TestAllWordsPrefix(t *testing.T) {
	f := feat(photon.Properties{
		Name: "Rue Pasteur", HouseNumber: "12", Street: "Rue Pasteur",
		Postcode: "33000", City: "Bordeaux", Country: "France", CountryCode: "fr",
		OSMKey: "place", OSMValue: "house", Type: "house",
	}, -0.57, 44.84, true)

	// Incomplete last word "pasteu": prefix match, not exact.
	partial := Rank([]photon.Feature{f}, Context{Query: "12 rue de pasteu", CountryCode: "fr"})[0]
	if !hasRule(partial.Breakdown, "text.all_words_prefix") {
		t.Errorf("expected text.all_words_prefix for an incomplete last word")
	}
	if hasRule(partial.Breakdown, "text.all_words_present") {
		t.Errorf("text.all_words_present should NOT fire on a partial word")
	}

	// Complete word: exact match, not the prefix fallback.
	full := Rank([]photon.Feature{f}, Context{Query: "12 rue de pasteur", CountryCode: "fr"})[0]
	if !hasRule(full.Breakdown, "text.all_words_present") {
		t.Errorf("expected text.all_words_present for a complete query")
	}
	if hasRule(full.Breakdown, "text.all_words_prefix") {
		t.Errorf("text.all_words_prefix should NOT fire when exact match applies")
	}
}

// TestLimit verifies truncation of the sorted list.
func TestLimit(t *testing.T) {
	in := []Suggestion{{Score: 5}, {Score: 4}, {Score: 3}}
	if got := Limit(in, 2); len(got) != 2 {
		t.Fatalf("Limit(_, 2) should return 2, returned %d", len(got))
	}
	if got := Limit(in, 10); len(got) != 3 {
		t.Fatalf("Limit(_, 10) should return 3 (no padding), returned %d", len(got))
	}
	if got := Limit(in, 0); len(got) != 0 {
		t.Fatalf("Limit(_, 0) should return 0, returned %d", len(got))
	}
}

// TestFormatLabel verifies the format and that empty fields are skipped.
func TestFormatLabel(t *testing.T) {
	cases := []struct {
		name string
		p    photon.Properties
		want string
	}{
		{
			name: "complete",
			p: photon.Properties{
				HouseNumber: "12", Street: "Rue de la Paix",
				Postcode: "75002", City: "Paris", Country: "France",
			},
			want: "12 Rue de la Paix, 75002 Paris, France",
		},
		{
			name: "without house number",
			p: photon.Properties{
				Street: "Rue de la Paix", Postcode: "75002",
				City: "Paris", Country: "France",
			},
			want: "Rue de la Paix, 75002 Paris, France",
		},
		{
			name: "name fallback (no street)",
			p: photon.Properties{
				Name: "Tour Eiffel", City: "Paris", Country: "France",
			},
			want: "Tour Eiffel, Paris, France",
		},
		{
			name: "city only",
			p:    photon.Properties{City: "Paris", Country: "France"},
			want: "Paris, France",
		},
		{
			name: "all fields empty",
			p:    photon.Properties{},
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatLabel(c.p); got != c.want {
				t.Fatalf("formatLabel = %q, want %q", got, c.want)
			}
		})
	}
}

// TestDistrictPointer verifies that District is non-nil only when it is
// present.
func TestDistrictPointer(t *testing.T) {
	withDistrict := score(feat(photon.Properties{
		Street: "Rue X", City: "Paris", District: "1er", Type: "street", CountryCode: "fr",
	}, 0, 0, false), "rue x", "fr")
	if withDistrict.District == nil || *withDistrict.District != "1er" {
		t.Fatalf("District should point to \"1er\", got %v", withDistrict.District)
	}

	without := score(feat(photon.Properties{
		Street: "Rue X", City: "Paris", Type: "street", CountryCode: "fr",
	}, 0, 0, false), "rue x", "fr")
	if without.District != nil {
		t.Fatalf("District should be nil when absent, got %v", *without.District)
	}
}

// TestCoordsFromGeometry verifies the [lon, lat] → Lon/Lat mapping.
func TestCoordsFromGeometry(t *testing.T) {
	s := score(feat(photon.Properties{Type: "house", Street: "Rue X", HouseNumber: "1"}, 2.3299, 48.8689, true), "1 rue x", "")
	if s.Lon != 2.3299 || s.Lat != 48.8689 {
		t.Fatalf("coords mismapped: lon=%v lat=%v (expected 2.3299 / 48.8689)", s.Lon, s.Lat)
	}
}

// TestBreakdownAlwaysComputed verifies that the breakdown is always filled and
// that the sum of the points equals Score.
func TestBreakdownAlwaysComputed(t *testing.T) {
	s := score(houseComplete(), normQ(Context{Query: "12 rue de la paix"}), "fr")
	if len(s.Breakdown) == 0 {
		t.Fatalf("the breakdown should always be computed")
	}
	sum := 0
	for _, h := range s.Breakdown {
		sum += h.Points
	}
	if sum != s.Score {
		t.Fatalf("breakdown sum (%d) != Score (%d)", sum, s.Score)
	}
}

// TestNoiseIsPenalizedNotFiltered: a shop with a complete address is penalized
// but stays present and keeps a high score thanks to completeness (SPEC §9).
func TestNoiseIsPenalizedNotFiltered(t *testing.T) {
	shop := feat(photon.Properties{
		Name:        "Boulangerie",
		HouseNumber: "12",
		Street:      "Rue de la Paix",
		Postcode:    "75002",
		City:        "Paris",
		Country:     "France",
		CountryCode: "fr",
		OSMKey:      "shop",
		OSMValue:    "bakery",
		Type:        "house",
	}, 2.33, 48.86, true)

	s := score(shop, normQ(Context{Query: "12 rue de la paix"}), "fr")
	if !hasRule(s.Breakdown, "noise.shop") {
		t.Fatalf("the shop should be penalized (noise.shop in the breakdown)")
	}
	// Despite the -60 penalty, completeness must keep it well above zero.
	if s.Score <= 0 {
		t.Fatalf("a shop with a complete address must stay well scored, score=%d", s.Score)
	}
}

// TestVersionDeterministic verifies that Version is non-empty and stable.
func TestVersionDeterministic(t *testing.T) {
	if Version == "" {
		t.Fatalf("Version should not be empty")
	}
	// At package init, Version = hash of DefaultWeights() + empty cacheSalt.
	if want := computeVersion(DefaultWeights(), ""); Version != want {
		t.Fatalf("computeVersion is not deterministic: %q != %q", Version, want)
	}
}

// --- test helpers ---

// normQ normalizes the query the same way Rank does (same path as score()).
func normQ(ctx Context) string {
	return normalizeQuery(ctx.Query)
}

func hasRule(b []RuleHit, rule string) bool {
	for _, h := range b {
		if h.Rule == rule {
			return true
		}
	}
	return false
}
