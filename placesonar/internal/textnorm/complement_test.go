package textnorm

import "testing"

func TestSplitComplement(t *testing.T) {
	const address = "14 rue saint honore paris"
	for _, complement := range []string{
		"bâtiment B", "bat b", "bat. B2", "Bât 3", "appt 12", "appt n°7", "apt 4B", "escalier C", "esc A porte 104",
		"2eme etage", "2ème étage", "3e étage gauche", "au 2e étage", "étage 4", "dernier étage", "rdc",
		"rez-de-chaussée", "porte droite", "hall 2", "lot 14", "code 1234", "digicode 45A7", "chez Dupont",
		"chez Mme Martin", "c/o Durand", "résidence les Lilas", "résidence Beau Soleil bat C",
		"bâtiment Les Acacias", "bat b 3e etage appt 12", "bâtiment C, escalier 2, 4ème étage",
		"flat 3", "2nd floor", "Wohnung 7", "2. Etage",
		// Being typed.
		"bat", "batiment", "appt", "chez", "2eme et", "3e etag",
	} {
		for _, q := range []string{address + " " + complement, address + ", " + complement} {
			if got, _ := SplitComplement(q); got != address {
				t.Errorf("%q → %q", q, got)
			}
		}
	}
	for q, want := range map[string]string{
		"appartement 3, 14 rue saint honore paris":           address,
		"appt 12 14 rue saint honore paris":                  address,
		"bat b esc 2 14 rue saint honore paris":              address,
		"résidence les lilas 14 rue saint honore paris":      address,
		"résidence Voltaire appt 5 14 rue saint honore":      "14 rue saint honore",
		"chez Dupont, 14 rue saint honore paris":             address,
		"appt 3 rue saint honore paris":                      "rue saint honore paris",
		"résidence les lilas 1945 rue saint honore paris":    "1945 rue saint honore paris",
		"rue saint honore paris bat b":                       "rue saint honore paris",
		"14 rue saint honore bat b 75001 paris":              "14 rue saint honore 75001 paris",
		"14 rue saint honore, bat b, 75001 paris":            "14 rue saint honore, 75001 paris",
		"14 rue saint honore résidence les lilas 75001 pari": "14 rue saint honore 75001 pari",
		"14 rue saint honore, chez Dupont, 75001 paris":      "14 rue saint honore, 75001 paris",
		"14 grande rue, bat b, 35430 saint suliac":           "14 grande rue, 35430 saint suliac",
		"3 rue de la porte d'eau porte 5 lille":              "3 rue de la porte d'eau lille",
	} {
		if got, _ := SplitComplement(q); got != want {
			t.Errorf("%q → %q, want %q", q, got, want)
		}
	}
}

// TestSplitComplement_Names: the words of a complement are also those of streets and
// towns.
func TestSplitComplement_Names(t *testing.T) {
	for _, q := range []string{
		"", "14", "b", "bat b", "chez", "appt 12",
		"14 B rue saint honore paris", "14 bis rue saint honore paris", "14 rue saint honore paris 2e",
		"3 rue de la porte d'eau 59000 lille", "3 rue porte d eau", "12 rue de la porte 3", "12 rue porte à nancy",
		"5 rue des lilas 26800 porte-lès-valence", "5 rue des lilas porte les valence",
		"5 rue du lot 47000 agen", "5 rue des lilas villeneuve sur lot", "5 rue de l'escalier 31000 toulouse",
		"5 rue du grand escalier", "5 rue edouard escalier 16000 angouleme", "8 rue du hall", "5 rue flat 80120 vercourt",
		"12 rue des marchands apt", "12 rue des marchands 84400 apt", "84400 apt",
		"12 résidence les lilas 59000 lille", "résidence les lilas 59000 lille", "12 rue de la résidence 59000 lille",
		"residence du 8 mai 1945 lille", "residence espace 2000 pointe a pitre", "12 allée de la résidence du parc",
		"12 chez durand 16200 jarnac", "12 lieu-dit chez durand 16200 jarnac", "12 rue chez durand", "chez durand 16200 jarnac",
		"3 villa des roses 75020 paris", "3 cité voltaire 75011 paris", "3 impasse des lilas", "3 lieu-dit la porte",
		"12 bâtiment q 74140 chens", "bâtiment q 74140 chens-sur-leman",
		"12 rue du 2e etranger", "rue du 8 mai 1945 75001 paris",
	} {
		if got, _ := SplitComplement(q); got != q {
			t.Errorf("%q → %q", q, got)
		}
	}
}
