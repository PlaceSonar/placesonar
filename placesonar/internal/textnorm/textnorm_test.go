package textnorm

import "testing"

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"  12,  Bd de l'Hôpital ": "12 boulevard de l hopital",
		"Saint-Étienne":           "saint etienne",
		"Ste Foy":                 "sainte foy",
		"!?":                      "",
		"Sacré-Cœur":              "sacre coeur",
		"GROẞE Straße":            "grosse strasse",
		"Łódź, Ærø":               "lodz aero",
		"5 Blvd Foch":             "5 boulevard foch",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeQueryKeepsSt(t *testing.T) {
	if got := NormalizeQuery("St Denis, bd de la Ste Foy"); got != "st denis boulevard de la sainte foy" {
		t.Errorf("got %q", got)
	}
}

func TestLeadingHouseNumber(t *testing.T) {
	for in, want := range map[string]string{
		"12 rue X": "12", "12bis rue X": "12 bis", "12 TER rue X": "12 ter", "12b rue X": "12B",
		"12 - 14 rue X": "12-14", "12/14b rue X": "12/14B", "12,rue X": "12",
		"75002 paris": "", "5th avenue": "", "rue X 12": "", "": "",
	} {
		if got := LeadingHouseNumber(in); got != want {
			t.Errorf("LeadingHouseNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJoinNumberSuffix(t *testing.T) {
	for in, want := range map[string]string{
		"12 bis rue Pasteur":     "12bis rue Pasteur",
		"12 Ter":                 "12Ter",
		"rue Pasteur 12 bis":     "rue Pasteur 12bis",
		"12 B rue Pasteur":       "12B rue Pasteur",
		"12 B, rue Pasteur":      "12B, rue Pasteur",
		"12 b":                   "12 b",         // may become "12 boulevard"
		"12 r pasteur":           "12 r pasteur", // "r" for "rue"
		"12 d'Artagnan":          "12 d'Artagnan",
		"12 avenue Foch":         "12 avenue Foch",
		"12 bistrot":             "12 bistrot",
		"75002 b paris":          "75002 b paris",
		"8 rue du 8 mai 1945":    "8 rue du 8 mai 1945",
		"12 bis, 14 ter rue Foo": "12bis, 14ter rue Foo",
	} {
		if got := JoinNumberSuffix(in); got != want {
			t.Errorf("JoinNumberSuffix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStripLeadingHouseNumber(t *testing.T) {
	for in, want := range map[string]string{
		"12 rue de la paix":  "rue de la paix",
		"12, rue de la paix": "rue de la paix",
		"12 bis rue pasteur": "rue pasteur",
		"12bis rue pasteur":  "rue pasteur",
		"12B rue pasteur":    "rue pasteur",
		"12-14 rue pasteur":  "rue pasteur",
		"75002 paris":        "", // postcode
		"5th avenue":         "", // street name
		"rue pasteur 12":     "",
		"12":                 "",
		"12 bis":             "",
		"12 1945":            "",
	} {
		got, ok := StripLeadingHouseNumber(in)
		if got != want || ok != (want != "") {
			t.Errorf("StripLeadingHouseNumber(%q) = %q, %v, want %q", in, got, ok, want)
		}
	}
}

func TestCompareHouseNumber(t *testing.T) {
	const diff, base, exact = HouseNumberDifferent, HouseNumberSameBase, HouseNumberExact
	for _, c := range []struct {
		typed, result string
		want          HouseNumberMatch
	}{
		{"12", "12", exact},
		{"12bis", "12 bis", exact},
		{"12bis", "12Bis", exact},
		{"12b", "12B", exact},
		{"12", "12 bis", base},
		{"12bis", "12", base},
		{"12bis", "12 ter", base},
		{"12", "120", diff},
		{"12", "27", diff},
		{"12", "", diff},
		{"14", "12;14", exact},
		{"14", "12-16", exact},
		{"13", "12-16", diff}, // other side of the street
		{"13", "12-13", exact},
		{"rue", "12", diff},
	} {
		if got := CompareHouseNumber(c.typed, c.result); got != c.want {
			t.Errorf("CompareHouseNumber(%q, %q) = %d, want %d", c.typed, c.result, got, c.want)
		}
	}
}
