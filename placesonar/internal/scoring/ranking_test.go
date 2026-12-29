package scoring

import (
	"cmp"
	"reflect"
	"strings"
	"testing"

	"placesonar/internal/photon"
)

// These fixtures follow the REAL Photon format: a street and a city only carry
// "name" (no "street", no "city"), and countrycode is upper case.

func pHouse(number, street, postcode, city string) photon.Feature {
	return feat(photon.Properties{
		HouseNumber: number, Street: street, Postcode: postcode, City: city,
		Country: "France", CountryCode: "FR", OSMKey: "place", OSMValue: "house", Type: "house",
	}, 2, 48, true)
}

func pBuilding(number, street, postcode, city string) photon.Feature {
	f := pHouse(number, street, postcode, city)
	f.Properties.OSMKey, f.Properties.OSMValue = "building", "house"
	return f
}

func pStreet(name, postcode, city string) photon.Feature {
	return feat(photon.Properties{
		Name: name, Postcode: postcode, City: city,
		Country: "France", CountryCode: "FR", OSMKey: "highway", OSMValue: "tertiary", Type: "street",
	}, 2, 48, true)
}

func pCity(name string) photon.Feature {
	return feat(photon.Properties{
		Name: name, Country: "France", CountryCode: "FR", OSMKey: "place", OSMValue: "city", Type: "city",
	}, 2, 48, true)
}

func labels(in []Suggestion) []string {
	out := make([]string, len(in))
	for i := range in {
		out[i] = in[i].Label
	}
	return out
}

// TestRankingCases freezes the order expected by a checkout. The best result is
// always listed LAST in the input, so that Photon's order cannot help.
func TestRankingCases(t *testing.T) {
	vhLyon := pStreet("Rue Victor Hugo", "69002", "Lyon")
	cases := []struct {
		name, query string
		features    []photon.Feature
		want        []string // expected first labels, in order
	}{
		{
			name: "typed number known", query: "12 rue victor hugo lyon",
			features: []photon.Feature{vhLyon, pHouse("27", "Rue Victor Hugo", "69002", "Lyon"), pHouse("12", "Rue Victor Hugo", "69002", "Lyon")},
			want:     []string{"12 Rue Victor Hugo, 69002 Lyon, France", "27 Rue Victor Hugo, 69002 Lyon, France"},
		},
		{
			name: "typed number unknown: the street, before other numbers and other cities", query: "12 rue victor hugo lyon",
			features: []photon.Feature{pBuilding("12", "Rue Victor Hugo", "92240", "Malakoff"), pBuilding("27", "Rue Victor Hugo", "69002", "Lyon"), vhLyon},
			want:     []string{"12 Rue Victor Hugo, 69002 Lyon, France", "27 Rue Victor Hugo, 69002 Lyon, France", "12 Rue Victor Hugo, 92240 Malakoff, France"},
		},
		{
			name: "typed number unknown, postcode typed", query: "12 rue victor hugo 69002",
			features: []photon.Feature{pBuilding("12", "Rue Victor Hugo", "92240", "Malakoff"), vhLyon},
			want:     []string{"12 Rue Victor Hugo, 69002 Lyon, France"},
		},
		{
			name: "no number typed: the street first", query: "rue victor hugo lyon",
			features: []photon.Feature{pBuilding("27", "Rue Victor Hugo", "69002", "Lyon"), vhLyon},
			want:     []string{"Rue Victor Hugo, 69002 Lyon, France", "27 Rue Victor Hugo, 69002 Lyon, France"},
		},
		{
			name: "postcode being typed", query: "12 rue victor hugo, 69",
			features: []photon.Feature{pBuilding("12", "Rue Victor Hugo", "92240", "Malakoff"), pHouse("12", "Rue Victor Hugo", "69002", "Lyon")},
			want:     []string{"12 Rue Victor Hugo, 69002 Lyon, France"},
		},
		{
			name: "bis, separated by a space", query: "12 bis rue pasteur",
			features: []photon.Feature{pBuilding("12", "Rue Pasteur", "33000", "Bordeaux"), pHouse("12bis", "Rue Pasteur", "69007", "Lyon")},
			want:     []string{"12bis Rue Pasteur, 69007 Lyon, France"},
		},
		{
			name: "bis while the street is being typed", query: "12bis rue past",
			features: []photon.Feature{pBuilding("12", "Rue Pasteur", "33000", "Bordeaux"), pHouse("12 bis", "Rue Pasteur", "69007", "Lyon")},
			want:     []string{"12 bis Rue Pasteur, 69007 Lyon, France"},
		},
		{
			name: "letter suffix with the start of a postcode", query: "12B rue de luxembourg, 57",
			features: []photon.Feature{pBuilding("57", "Rue de Luxembourg", "57000", "Metz"), pHouse("12B", "Rue de Luxembourg", "57000", "Metz")},
			want:     []string{"12B Rue de Luxembourg, 57000 Metz, France"},
		},
		{
			name: "range typed", query: "12-14 rue pasteur",
			features: []photon.Feature{pBuilding("16", "Rue Pasteur", "33000", "Bordeaux"), pHouse("12-14", "Rue Pasteur", "33000", "Bordeaux")},
			want:     []string{"12-14 Rue Pasteur, 33000 Bordeaux, France"},
		},
		{
			name: "number in the street name", query: "rue du 8 mai 1945 lyon",
			features: []photon.Feature{pBuilding("8", "Rue du 8 Mai 1945", "69100", "Lyon"), pStreet("Rue du 8 Mai 1945", "69100", "Lyon")},
			want:     []string{"Rue du 8 Mai 1945, 69100 Lyon, France"},
		},
		{
			name: "number in the street name, street type omitted", query: "8 mai 1945 lyon",
			features: []photon.Feature{pBuilding("8", "Rue Pasteur", "69007", "Lyon"), pStreet("Rue du 8 Mai 1945", "69100", "Lyon")},
			want:     []string{"Rue du 8 Mai 1945, 69100 Lyon, France"},
		},
		{
			name: "house number and number in the street name", query: "8 rue du 8 mai 1945",
			features: []photon.Feature{pStreet("Rue du 8 Mai 1945", "69100", "Lyon"), pBuilding("45", "Rue du 8 Mai 1945", "69100", "Lyon"), pHouse("8", "Rue du 8 Mai 1945", "69100", "Lyon")},
			want:     []string{"8 Rue du 8 Mai 1945, 69100 Lyon, France"},
		},
		{
			name: "number after the street", query: "Strasse des 17. Juni 135 Berlin",
			features: []photon.Feature{pBuilding("17", "Strasse des 17. Juni", "10623", "Berlin"), pHouse("135", "Strasse des 17. Juni", "10623", "Berlin")},
			want:     []string{"135 Strasse des 17. Juni, 10623 Berlin, France"},
		},
		{
			name: "postcode first", query: "69002 lyon rue victor hugo 12",
			features: []photon.Feature{pBuilding("69", "Rue Victor Hugo", "33000", "Bordeaux"), pHouse("12", "Rue Victor Hugo", "69002", "Lyon")},
			want:     []string{"12 Rue Victor Hugo, 69002 Lyon, France"},
		},
		{
			name: "city alone", query: "lyon",
			features: []photon.Feature{pBuilding("5", "Rue de Lyon", "75012", "Paris"), pStreet("Rue de Lyon", "75012", "Paris"), pBuilding("1", "Rue Mercière", "69002", "Lyon"), pCity("Lyon")},
			want:     []string{"Lyon, France"},
		},
		{
			name: "city being typed", query: "saint-et",
			features: []photon.Feature{pBuilding("1", "Rue Pasteur", "42000", "Saint-Étienne"), pCity("Saint-Étienne")},
			want:     []string{"Saint-Étienne, France"},
		},
		{
			name: "a city name inside the street is not the typed city", query: "20 rue de lyon, 33",
			features: []photon.Feature{pBuilding("20", "Rue de Bordeaux", "33000", "Lyon"), pHouse("20", "Rue de Lyon", "33000", "Bordeaux")},
			want:     []string{"20 Rue de Lyon, 33000 Bordeaux, France"},
		},
		{
			name: "a named building does not outrank the street", query: "rue de la gare lyon",
			features: []photon.Feature{
				feat(photon.Properties{Name: "Gare", Street: "Rue de la Gare", Postcode: "69003", City: "Lyon", Country: "France", CountryCode: "FR", OSMKey: "building", OSMValue: "yes", Type: "house"}, 2, 48, true),
				pStreet("Rue de la Gare", "69002", "Lyon"),
			},
			want: []string{"Rue de la Gare, 69002 Lyon, France"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, cc := range []string{"fr", ""} {
				got := labels(Rank(c.features, Context{Query: c.query, CountryCode: cc}))
				if len(got) < len(c.want) {
					t.Fatalf("cc=%q: got %q, want %q", cc, got, c.want)
				}
				for i := range c.want {
					if got[i] != c.want[i] {
						t.Fatalf("cc=%q: got %q, want %q", cc, got, c.want)
					}
				}
			}
		})
	}
}

// TestTypedStreetFirst: Photon and the BAN return the streets whose name contains
// the typed one, and those of a district of that name. With a known number, they
// must neither outrank the typed street nor push it out of the list.
func TestTypedStreetFirst(t *testing.T) {
	const paris1, paris8 = "75001", "75008"
	exact, faubourg := pStreet("Rue Saint-Honoré", paris1, "Paris"), "Rue du Faubourg Saint-Honoré"
	crowd := []photon.Feature{pBuilding("14", faubourg, paris8, "Paris"), pBuilding("14", "Rue du Marché Saint-Honoré", paris1, "Paris")}
	for i := range maxResults {
		f := pBuilding("14", "Rue "+string(rune('A'+i))+"xx", paris8, "Paris")
		f.Properties.Locality = "Faubourg Saint-Honoré"
		crowd = append(crowd, f)
	}
	bare := pStreet("Saint-Honoré", paris1, "Paris") // a street without a type
	for _, c := range []struct {
		name, query string
		features    []photon.Feature
		want        string
	}{
		{"number unknown", "14 rue saint honore paris", append(crowd, exact), "14 Rue Saint-Honoré, 75001 Paris, France"},
		{"with the postcode", "14 rue saint-honoré 75001 paris", append(crowd, exact), "14 Rue Saint-Honoré, 75001 Paris, France"},
		{"city being typed", "14 rue saint honore par", append(crowd, exact), "14 Rue Saint-Honoré, 75001 Paris, France"},
		{"type shortened", "14 r. saint honore paris", append(crowd, exact), "14 Rue Saint-Honoré, 75001 Paris, France"},
		{"no number", "rue saint honore paris", append([]photon.Feature{pStreet(faubourg, paris8, "Paris")}, exact), "Rue Saint-Honoré, 75001 Paris, France"},
		{"number known", "14 rue saint honore paris", append(crowd, exact, pHouse("14", "Rue Saint-Honoré", paris8, "Paris")), "14 Rue Saint-Honoré, 75008 Paris, France"},
		{"the longer street is typed", "14 rue du faubourg saint honore paris", append(crowd, exact), "14 " + faubourg + ", 75008 Paris, France"},
		{"in another city", "14 rue saint honore paris", append([]photon.Feature{pHouse("14", "Rue Saint-Honoré", "78000", "Versailles")}, crowd...), "14 " + faubourg + ", 75008 Paris, France"},
		{"one word, articles typed", "14 la canebiere marseille", []photon.Feature{pBuilding("14", "Rue de la Canebière", "13001", "Marseille"), pStreet("La Canebière", "13001", "Marseille")}, "14 La Canebière, 13001 Marseille, France"},
		{"a longer name being typed", "14 route du saule d'", []photon.Feature{pStreet("Route du Saule", "19360", "Cosnac"), pHouse("14", "Route du Saule d'Oingt", "69640", "Ville-sur-Jarnioux")}, "14 Route du Saule d'Oingt, 69640 Ville-sur-Jarnioux, France"},
		{"a single word typed", "14 route", []photon.Feature{pStreet("Route", "54200", "Bicqueley"), pHouse("14", "Route de Lyon", "69640", "Denicé")}, "14 Route de Lyon, 69640 Denicé, France"},
		{"one word of a longer name", "14 butte mor", []photon.Feature{pStreet("La Butte", "35540", "Morvan"), pHouse("14", "Butte Mortemart", "75016", "Paris")}, "14 Butte Mortemart, 75016 Paris, France"},
		{"a city, not the street of that name", "saint honore", []photon.Feature{bare, pCity("Saint-Honoré")}, "Saint-Honoré, France"},
	} {
		if got := labels(Rank(c.features, Context{Query: c.query, CountryCode: "fr"})); got[0] != c.want {
			t.Errorf("%s: got %q, want %q first", c.name, got[:min(3, len(got))], c.want)
		}
	}
}

// TestStreetAndCityFields: the checkout fills its form from these fields.
func TestStreetAndCityFields(t *testing.T) {
	st := Rank([]photon.Feature{pStreet("Rue Victor Hugo", "69002", "Lyon")}, Context{Query: "rue victor hugo"})[0]
	if st.Street != "Rue Victor Hugo" || st.City != "Lyon" || hasRule(st.Breakdown, "business.not_deliverable") {
		t.Errorf("street: %+v", st)
	}
	square := pStreet("Place Carnot", "69002", "Lyon")
	square.Properties.Type, square.Properties.OSMKey, square.Properties.OSMValue = "locality", "place", "square"
	sq := Rank([]photon.Feature{square}, Context{Query: "16 place carnot"})[0]
	if sq.Street != "Place Carnot" || sq.Type != "street" || sq.HouseNumber != "16" || !sq.HouseNumberUnverified {
		t.Errorf("square: %+v", sq)
	}
	for _, c := range []struct{ value, query, street, label string }{
		{"hamlet", "le bourg", "Le Bourg", "Le Bourg, 23000 Guéret, France"},
		{"hamlet", "16 bis le bourg gueret", "Le Bourg", "16 bis Le Bourg, 23000 Guéret, France"},
		{"quarter", "le bourg", "", "Le Bourg, 23000 Guéret, France"},
		{"quarter", "16 le bourg", "Le Bourg", "16 Le Bourg, 23000 Guéret, France"},
		{"quarter", "16 gueret le bourg", "", "Le Bourg, 23000 Guéret, France"},
	} {
		f := pStreet("Le Bourg", "23000", "Guéret")
		f.Properties.Type, f.Properties.OSMKey, f.Properties.OSMValue = "locality", "place", c.value
		if s := Rank([]photon.Feature{f}, Context{Query: c.query})[0]; s.Type != "locality" || s.Street != c.street || s.Label != c.label || s.HouseNumberUnverified != (s.HouseNumber != "") {
			t.Errorf("%s, %q: %+v", c.value, c.query, s)
		}
	}
	ci := Rank([]photon.Feature{pCity("Lyon")}, Context{Query: "lyon"})[0]
	if ci.City != "Lyon" || ci.Street != "" || ci.Label != "Lyon, France" {
		t.Errorf("city: %+v", ci)
	}
}

// TestCityOrder: between cities of the same name, Photon's order (importance)
// wins, whatever OSM tells about each of them. The typed postcode still decides.
func TestCityOrder(t *testing.T) {
	big := at(pCity("Saint-Denis"), "Seine-Saint-Denis", "", 2.36, 48.94)
	big.Properties.OSMKey, big.Properties.OSMValue = "boundary", "administrative"
	village := at(pCity("Saint-Denis"), "Aude", "", 2.22, 43.36)
	village.Properties.Postcode = "11310"
	for query, want := range map[string][]string{
		"saint-denis":       {"Saint-Denis, France", "11310 Saint-Denis, France"},
		"saint-de":          {"Saint-Denis, France", "11310 Saint-Denis, France"},
		"11310 saint-denis": {"11310 Saint-Denis, France", "Saint-Denis, France"},
		"93200 saint-denis": {"Saint-Denis, France", "11310 Saint-Denis, France"},
	} {
		if got := labels(Rank([]photon.Feature{big, village}, Context{Query: query})); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", query, got, want)
		}
	}
}

// TestHamletOrder: a hamlet typed in full comes before the way that leads to it,
// unless the way, or a number confirmed on it, is what was typed.
func TestHamletOrder(t *testing.T) {
	hamlet := pStreet("Le Chêne", "61340", "Perche en Nocé")
	hamlet.Properties.Type, hamlet.Properties.OSMKey, hamlet.Properties.OSMValue = "locality", "place", "hamlet"
	way := pStreet("Chemin du Chêne", "61340", "Perche en Nocé")
	way.Properties.OSMKey, way.Properties.OSMValue, way.Properties.Source = "", "", photon.SourceBAN
	quarter := hamlet
	quarter.Properties.OSMValue = "quarter"
	official := hamlet
	official.Properties.OSMKey, official.Properties.OSMValue, official.Properties.Source = "", "", photon.SourceBAN
	const isWay, isHamlet = "Chemin du Chêne", "Le Chêne"
	for _, c := range []struct {
		query string
		place photon.Feature
		first string
	}{
		{"le chêne, 61340 perche en nocé", hamlet, isHamlet},
		{"le chene", hamlet, isHamlet},
		{"987 le chêne 61340", hamlet, isHamlet},
		{"le chêne 61340", official, isHamlet},
		{"chêne 61340", hamlet, isWay},
		{"chemin du chêne 61340", hamlet, isWay},
		{"le chêne 61340", quarter, isWay},
	} {
		got := Rank([]photon.Feature{way, c.place}, Context{Query: c.query})
		if first := cmp.Or(got[0].Street, got[0].Label); !strings.HasPrefix(first, c.first) {
			t.Errorf("%q (%s): got %q", c.query, c.place.Properties.OSMValue, labels(got))
		}
	}
	house := way
	house.Properties.Type, house.Properties.HouseNumber = "house", "12"
	if got := Rank([]photon.Feature{hamlet, house}, Context{Query: "12 le chêne 61340"}); got[0].Type != "house" {
		t.Errorf("confirmed number: got %q", labels(got))
	}
}

// TestBANSource: the BAN and OSM write the same street differently, it must come
// out once; and the BAN, which has no OSM signal, must not rank last for that.
func TestBANSource(t *testing.T) {
	osm, official := pStreet("Rue du Capitaine Seigle", "59000", "Lille"), pStreet("Rue Capitaine Seigle", "59000", "Lille")
	official.Properties.OSMKey, official.Properties.OSMValue, official.Properties.Source = "", "", photon.SourceBAN
	if got := labels(Rank([]photon.Feature{osm, official}, Context{Query: "rue capitaine seigle"})); len(got) != 1 {
		t.Errorf("same street twice: %q", got)
	}
	other := pStreet("Rue des Moulins", "59000", "Lille")
	if got := labels(Rank([]photon.Feature{pStreet("Rue du Moulin", "59000", "Lille"), other}, Context{Query: "rue moulin"})); len(got) != 2 {
		t.Errorf("different streets merged: %q", got)
	}
	s := Rank([]photon.Feature{official}, Context{Query: "rue capitaine seigle"})[0]
	if s.Source != "ban" {
		t.Errorf("source %q", s.Source)
	}
	for _, b := range s.Breakdown {
		if b.Rule == "source.ban" && b.Points == 80 {
			return
		}
	}
	t.Errorf("no bonus for the BAN: %+v", s.Breakdown)
}

// TestQueryReading checks the part given to each typed word.
func TestQueryReading(t *testing.T) {
	cases := []struct {
		query  string
		result photon.Feature
		rule   string
		points int // 0: the rule must not fire
	}{
		{"12 rue pasteur 69007", pHouse("12", "Rue Pasteur", "69007", "Lyon"), "text.postcode_match", 150},
		{"12 rue pasteur 690", pHouse("12", "Rue Pasteur", "69007", "Lyon"), "text.postcode_prefix", 75},
		{"12 rue pasteur 33000", pHouse("12", "Rue Pasteur", "69007", "Lyon"), "text.unmatched_words", -400},
		{"rue de lyon lyon", pStreet("Rue de Lyon", "69007", "Lyon"), "text.unmatched_words", 0},
		{"rue de lyon lyon", pStreet("Rue Pasteur", "69007", "Lyon"), "text.unmatched_words", -400},
		{"12 rue pasteur lille nord", pHouse("12", "Rue Pasteur", "69007", "Lyon"), "text.unmatched_words", -800},
		{"12 rue pasteur lille nord france europe", pHouse("12", "Rue Pasteur", "69007", "Lyon"), "text.unmatched_words", -800},
		// The first 8 is the house number even when the postcode starts with 8.
		{"8 rue du 8 mai 1945", pHouse("45", "Rue du 8 Mai 1945", "80000", "Amiens"), "text.housenumber_mismatch", -300},
		{"12 rue pasteur", pHouse("12 bis", "Rue Pasteur", "69007", "Lyon"), "text.housenumber_mismatch", 0},
		{"rue de lyon", pStreet("Rue de Lyon", "69007", "Lyon"), "text.city_in_query", 0},
	}
	for _, c := range cases {
		s := Rank([]photon.Feature{c.result}, Context{Query: c.query, CountryCode: "fr"})[0]
		got := 0
		for _, h := range s.Breakdown {
			if h.Rule == c.rule {
				got = h.Points
			}
		}
		if got != c.points {
			t.Errorf("%q vs %q: %s = %d, want %d", c.query, s.Label, c.rule, got, c.points)
		}
	}
}

// TestReadmeExampleScore keeps the example of the README true. When it changes,
// update the README and consider bumping algoVersion.
func TestReadmeExampleScore(t *testing.T) {
	if got := Rank([]photon.Feature{houseComplete()}, Context{Query: "12 rue de la paix", CountryCode: "fr"})[0].Score; got != 2690 {
		t.Errorf("score = %d, want 2690", got)
	}
}

// TestStreetHiddenOnlyByTheTypedNumber protects dedup rule 2: another number of
// the street must never replace it.
func TestStreetHiddenOnlyByTheTypedNumber(t *testing.T) {
	street := pStreet("Rue des Lilas", "93260", "Les Lilas")
	n12, n12bis := pHouse("12", "Rue des Lilas", "93260", "Les Lilas"), pHouse("12 bis", "Rue des Lilas", "93260", "Les Lilas")
	for query, want := range map[string]int{
		"14 rue des lilas":     3, // unknown number: street kept
		"rue des lilas":        3, // no number
		"12 rue des lilas":     2, // street covered by n° 12
		"12 bis rue des lilas": 2,
	} {
		if got := Rank([]photon.Feature{n12, n12bis, street}, Context{Query: query}); len(got) != want {
			t.Errorf("%q: got %q, want %d results", query, labels(got), want)
		}
	}
}

// TestRankingStableWhileTyping: once the street is typed, the right address must
// stay first at every further keystroke.
func TestRankingStableWhileTyping(t *testing.T) {
	features := []photon.Feature{
		pBuilding("12", "Rue Victor Hugo", "92240", "Malakoff"),
		pBuilding("69", "Rue Victor Hugo", "33700", "Mérignac"),
		pStreet("Rue Victor Hugo", "69002", "Lyon"),
		pHouse("12 bis", "Rue Victor Hugo", "69002", "Lyon"),
	}
	const full, from = "12 bis rue victor hugo 69002 lyon", len("12 bis r")
	for i := from; i <= len(full); i++ {
		if got := Rank(features, Context{Query: full[:i], CountryCode: "fr"}); got[0].HouseNumber != "12 bis" {
			t.Errorf("%q: got %q", full[:i], labels(got))
		}
	}
}
