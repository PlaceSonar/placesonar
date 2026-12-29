package scoring

import (
	"reflect"
	"testing"

	"placesonar/internal/photon"
)

func in(cc string, f photon.Feature) photon.Feature {
	f.Properties.CountryCode = cc
	return f
}

// TestTypedNumberIsKept: OSM does not know the typed number of these streets.
func TestTypedNumberIsKept(t *testing.T) {
	lilas := pStreet("Rue des Lilas", "69008", "Lyon")
	mai := pStreet("Rue du 8 Mai 1945", "69100", "Villeurbanne")
	haupt := pStreet("Hauptstraße", "10827", "Berlin")
	for _, c := range []struct {
		query  string
		street photon.Feature
		want   string // expected house number, "" when none may be added
	}{
		{"14 rue des lilas", lilas, "14"},
		{"14, rue des lilas 69008 lyon", lilas, "14"},
		{"14 rue des li", lilas, "14"},
		{"14 r des lilas", lilas, "14"},
		{"14bis rue des lilas", lilas, "14 bis"},
		{"14 BIS rue des lilas", lilas, "14 bis"},
		{"14 b rue des lilas", lilas, "14B"},
		{"12 - 14 rue des lilas", lilas, "12-14"},
		{"1200 rue des lilas", lilas, "1200"},
		{"8 rue du 8 mai 1945", mai, "8"},
		{"12 la roche, 17170 la greve", pStreet("La Roche", "17170", "La Grève-sur-Mignon"), "12"},
		{"12 rue foch 80120 rue", pStreet("Rue Foch", "80120", "Rue"), "12"},
		{"12 la", pStreet("La Roche", "17170", "La Grève-sur-Mignon"), "12"},
		{"5 blvd foch", pStreet("Boulevard Foch", "49100", "Angers"), "5"},

		{"rue des lilas", lilas, ""},
		{"rue du 8 mai 1945", mai, ""},
		{"8 mai 1945", mai, ""},
		{"69008 lyon rue des lilas", lilas, ""},
		{"rue des lilas 750", lilas, ""}, // postcode being typed
		{"1200 genève rue des lilas", in("CH", pStreet("Rue des Lilas", "1201", "Genève")), ""}, // 4-digit postcode

		{"1200 la chaux rue des lilas", in("CH", pStreet("Rue de la Paix", "2300", "La Chaux-de-Fonds")), ""},

		{"hauptstraße 12", in("DE", haupt), "12"},
		{"hauptstrasse 12b, berlin", in("DE", haupt), "12B"},
		{"1010 wien hauptstrasse 12", in("AT", pStreet("Hauptstraße", "1010", "Wien")), "12"},
		{"haupt 12", in("DE", pStreet("Neue Hauptstraße", "10827", "Berlin")), ""}, // street not typed in full
		{"hauptstrasse 1082", in("DE", haupt), ""},
		{"hauptstrasse 8001", in("CH", pStreet("Hauptstrasse", "3000", "Bern")), ""}, // postcode of another city
	} {
		s := Rank([]photon.Feature{c.street}, Context{Query: c.query})[0]
		bare := formatLabel(c.street.Properties)
		if s.HouseNumber != c.want || s.HouseNumberUnverified != (c.want != "") || s.Label != joinSpace(c.want, bare) {
			t.Errorf("%q: number %q, unverified %v, label %q; want %q", c.query, s.HouseNumber, s.HouseNumberUnverified, s.Label, c.want)
		}
	}
}

// TestTypedNumberNotDoubled: a number OSM knows is never proposed as unverified
// on another stretch of the same street.
func TestTypedNumberNotDoubled(t *testing.T) {
	got := Rank([]photon.Feature{
		pStreet("Rue de Vaugirard", "75006", "Paris"),
		pHouse("200", "Rue de Vaugirard", "75015", "Paris"),
		pStreet("Rue de Vaugirard", "92190", "Meudon"),
	}, Context{Query: "200 rue de vaugirard"})
	want := []string{"200 Rue de Vaugirard, 75015 Paris, France", "Rue de Vaugirard, 75006 Paris, France", "200 Rue de Vaugirard, 92190 Meudon, France"}
	if !reflect.DeepEqual(labels(got), want) {
		t.Errorf("got %q, want %q", labels(got), want)
	}
	for _, s := range got {
		if s.HouseNumberUnverified != (s.City == "Meudon") {
			t.Errorf("%q: unverified = %v", s.Label, s.HouseNumberUnverified)
		}
	}
}

func at(f photon.Feature, county, state string, lon, lat float64) photon.Feature {
	f.Properties.County, f.Properties.State = county, state
	f.Geometry.Coordinates = []float64{lon, lat}
	return f
}

func TestNamesakes(t *testing.T) {
	city := pCity("Saint-Denis")
	north := at(city, "Seine-Saint-Denis", "Île-de-France", 2.36, 48.94)
	south := at(city, "Aude", "Occitanie", 2.22, 43.36)
	street, house := pStreet("Rue Pasteur", "", "Saint-Denis"), pHouse("12", "Rue Pasteur", "", "Saint-Denis")
	for _, c := range []struct {
		name, query string
		features    []photon.Feature
		want        []string
	}{
		{"two cities", "saint-denis", []photon.Feature{north, south},
			[]string{"Saint-Denis, Seine-Saint-Denis, France", "Saint-Denis, Aude, France"}},
		{"region when there is no county", "saint-denis", []photon.Feature{at(city, "", "Île-de-France", 2.36, 48.94), at(city, "", "Occitanie", 2.22, 43.36)},
			[]string{"Saint-Denis, Île-de-France, France", "Saint-Denis, Occitanie, France"}},
		{"one city, described twice", "saint-denis", []photon.Feature{north, at(city, "", "Île-de-France", 2.35, 48.93)},
			[]string{"Saint-Denis, France"}},
		{"far apart in the same county", "saint-denis", []photon.Feature{north, at(city, "Seine-Saint-Denis", "Île-de-France", 2.6, 48.94)},
			[]string{"Saint-Denis, France"}},
		{"region unknown", "saint-denis", []photon.Feature{north, at(city, "", "", 2.22, 43.36)},
			[]string{"Saint-Denis, France"}},
		{"a known number only covers its own street", "12 rue pasteur",
			[]photon.Feature{at(house, "Seine-Saint-Denis", "", 2.36, 48.94), at(street, "Seine-Saint-Denis", "", 2.36, 48.94), at(street, "Aude", "", 2.22, 43.36)},
			[]string{"12 Rue Pasteur, Saint-Denis, France", "Rue Pasteur, Saint-Denis, France"}},
	} {
		if got := labels(Rank(c.features, Context{Query: c.query})); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestSt: "st" is read as a saint or a street depending on the result.
func TestSt(t *testing.T) {
	for _, c := range []struct {
		query  string
		result photon.Feature
	}{
		{"12 main st", pHouse("12", "Main Street", "02134", "Boston")},
		{"12 main st boston", pHouse("12", "Main Street", "02134", "Boston")},
		{"12 st james st", pHouse("12", "Saint James Street", "02134", "Boston")},
		{"12 st james st", pHouse("12", "St. James Street", "02134", "Boston")},
		{"12 main st st louis", pHouse("12", "Main Street", "63101", "Saint Louis")},
		{"12 rue st denis", pHouse("12", "Rue Saint-Denis", "75002", "Paris")},
		{"12 rue pasteur st et", pHouse("12", "Rue Pasteur", "42000", "Saint-Étienne")},
		{"12 rue pasteur st", pHouse("12", "Rue Pasteur", "67000", "Strasbourg")},
		{"12 markt st polten", pHouse("12", "Markt", "3100", "Sankt Pölten")},
		{"12 rue du sacre coeur", pHouse("12", "Rue du Sacré-Cœur", "75018", "Paris")},
		{"12 hauptstr", pHouse("12", "Hauptstraße", "10827", "Berlin")},
	} {
		s := Rank([]photon.Feature{c.result}, Context{Query: c.query})[0]
		if hasRule(s.Breakdown, "text.unmatched_words") || !(hasRule(s.Breakdown, "text.all_words_present") || hasRule(s.Breakdown, "text.all_words_prefix")) {
			t.Errorf("%q vs %q: %+v", c.query, s.Label, s.Breakdown)
		}
	}
	// "st" does not make any street match.
	if s := Rank([]photon.Feature{pHouse("12", "Rue Pasteur", "69007", "Lyon")}, Context{Query: "12 main st"})[0]; !hasRule(s.Breakdown, "text.unmatched_words") {
		t.Errorf("%+v", s.Breakdown)
	}
}

// TestTypedComplement: the BAN has streets named after a building. The complement,
// left out of the query, still tells them apart.
func TestTypedComplement(t *testing.T) {
	features := []photon.Feature{
		pStreet("Résidence du Parc Bâtiment A", "87200", "Saint-Junien"),
		pStreet("Résidence du Parc Bâtiment B", "87200", "Saint-Junien"),
		pStreet("Résidence du Parc", "87200", "Saint-Junien"),
	}
	c := Context{Query: "12 residence du parc 87200 saint junien", Complement: "batiment b",
		Typed: "12 residence du parc batiment b 87200 saint junien"}
	if got := Rank(features, c)[0].Label; got != "12 Résidence du Parc Bâtiment B, 87200 Saint-Junien, France" {
		t.Errorf("first: %q", got)
	}
}

// TestTypedComplement_City: without a comma, a name takes the city along.
func TestTypedComplement_City(t *testing.T) {
	features := []photon.Feature{
		pStreet("Rue Alain", "35000", "Rennes"),
		pStreet("Rue Alain", "93260", "Les Lilas"),
		pStreet("Rue Alain", "75014", "Paris"),
	}
	for complement, want := range map[string]string{
		"chez Dupont Paris":   "11 Rue Alain, 75014 Paris, France",
		"résidence les Lilas": "11 Rue Alain, 35000 Rennes, France",
	} {
		c := Context{Query: "11 rue alain", Complement: complement, Typed: "11 rue alain " + complement}
		if got := Rank(features, c)[0].Label; got != want {
			t.Errorf("%s: first %q, want %q", complement, got, want)
		}
	}
}
