package textnorm

import (
	"regexp"
	"strings"
)

// The complement of an address ("bâtiment B", "2e étage", "chez Dupont") says where
// to go once at the address. No source knows it: Photon loses the street because of
// it, and its number may be taken for the house number.
var (
	// units come with a code: "appt 12", "bât. B2", "porte gauche".
	units = wordSet("batiment bat immeuble imm bloc appartement appart appt app apt escalier esc cage entree" +
		" etage porte hall lot code digicode interphone boite bte unit flat floor wohnung whg")
	unitCode = regexp.MustCompile(`^(\d{1,4}([a-z]\d{0,3})?|[a-z]\d{0,3}|droite|gauche)$`)

	// floors come after their rank: "2e étage", "2nd floor", "2. OG".
	floors    = wordSet("etage etg floor og")
	floorRank = regexp.MustCompile(`^(\d{1,2}(er|ere|e|eme|ieme|nd|de|st|rd|th)?|premier|deuxieme|troisieme|dernier)$`)

	// hosts come with a name of any length: "chez Dupont", "résidence les Lilas".
	hosts = wordSet("chez residence res immeuble imm batiment bat appartement appart appt")

	// linkWords call for what follows: "rue de la porte 3", "lieu-dit chez Durand".
	linkWords = wordSet("a au aux d de des du en et l la le les sous sur derriere dit")
	// streetTypes are not the name of a street yet: "12 rue résidence X".
	streetTypes = wordSet("rue route chemin allee avenue av boulevard bd place impasse voie ruelle lieudit lotissement")

	rawWord  = regexp.MustCompile(`[\pL\pM\pN]+`)
	postcode = regexp.MustCompile(`^\d{5}$`)
)

func wordSet(words string) map[string]bool {
	m := make(map[string]bool)
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// queryWord is a word of a raw query.
type queryWord struct {
	raw    string // as typed
	text   string // without case nor accents
	before string // the separator between the previous word and this one
}

// IsLinkWord reports whether a normalized word calls for what follows: "de", "les"…
func IsLinkWord(w string) bool { return linkWords[w] }

func startsWithDigit(w string) bool { return w != "" && w[0] >= '0' && w[0] <= '9' }

// SplitComplement separates the complement from the rest of the raw query. It either
// comes first or follows a street that already has a name.
func SplitComplement(q string) (address, complement string) {
	words := splitWords(q)
	kept := make([]queryWord, 0, len(words))
	named := false
	gap := "" // the separators around the complement just left out
	var left []string
	for i := 0; i < len(words); {
		first := len(kept) == 0
		if first || named && (!linkWords[kept[len(kept)-1].text] || strings.Contains(words[i].before, ",")) {
			n := unitLength(words[i:])
			if n == 0 {
				n = hostLength(words[i:], first, startsWithDigit(words[0].text))
			}
			if n > 0 {
				for _, w := range words[i : i+n] {
					gap += w.before + " "
					left = append(left, w.raw)
				}
				i += n
				continue
			}
		}
		w := words[i]
		if gap != "" {
			if w.before = " "; strings.Contains(gap+words[i].before, ",") {
				w.before = ", "
			}
			gap = ""
		}
		kept = append(kept, w)
		named = named || !linkWords[w.text] && !streetTypes[w.text] && !startsWithDigit(w.text)
		i++
	}
	if len(kept) == len(words) || !named || postcode.MatchString(kept[0].text) {
		return q, ""
	}
	var b strings.Builder
	for i, w := range kept {
		if i > 0 {
			b.WriteString(w.before)
		}
		b.WriteString(w.raw)
	}
	return b.String(), strings.Join(left, " ")
}

func splitWords(q string) []queryWord {
	var words []queryWord
	end := 0
	for _, at := range rawWord.FindAllStringIndex(q, -1) {
		raw := q[at[0]:at[1]]
		words = append(words, queryWord{raw: raw, text: strings.Join(fold(raw), ""), before: q[end:at[0]]})
		end = at[1]
	}
	return words
}

// unitLength counts the words of the unit that starts words, 0 if none does.
func unitLength(words []queryWord) int {
	at := func(i int) string {
		if i < len(words) {
			return words[i].text
		}
		return ""
	}
	n := 0
	switch {
	case at(0) == "au" && floorRank.MatchString(at(1)) && floors[at(2)]:
		n = 3
	case floorRank.MatchString(at(0)) && floors[at(1)],
		len(words) == 2 && floorRank.MatchString(at(0)) && strings.TrimRight(at(0), "0123456789") != "" && strings.HasPrefix("etage", at(1)):
		n = 2 // or "2e ét" being typed
	case at(0) == "rdc":
		n = 1
	case at(0) == "rez" && at(1) == "de" && at(2) == "chaussee":
		n = 3
	case units[at(0)]:
		n = 1
		if at(1) == "n" || at(1) == "no" || at(1) == "numero" {
			n = 2
		}
		if at(0) == "porte" && (at(1) == "d" || at(1) == "l") {
			return 0 // "porte d eau"
		}
		// Neither "porte à Nancy", "porte d'eau" nor "bat, 12 rue X".
		if n >= len(words) || !unitCode.MatchString(strings.ToLower(words[n].raw)) || strings.ContainsAny(words[n].before, ",'’") ||
			n+1 < len(words) && strings.ContainsAny(words[n+1].before, "'’") {
			return 0
		}
		n++
	default:
		return 0
	}
	if at(n) == "droite" || at(n) == "gauche" || at(n) == "face" {
		n++
	}
	return n
}

// hostLength counts the words of the named complement that starts words, 0 if none
// does. Coming first, it ends at the house number ("résidence les Lilas 14 rue X").
// After an address, which must have a house number, it ends at a comma, a postcode or
// the end of the query.
func hostLength(words []queryWord, first, numbered bool) int {
	careOf := words[0].text == "c" && len(words) > 1 && words[1].text == "o" && words[1].before == "/"
	if !hosts[words[0].text] && !careOf {
		return 0
	}
	if first {
		for i := 2; i+2 < len(words); i++ {
			if n := unitLength(words[i:]); n > 0 {
				i += n - 1 // "résidence Voltaire appt 5, 9 rue X"
				continue
			}
			year := len(words[i].text) == 4 && !streetTypes[words[i+1].text] // "résidence du 8 mai 1945"
			if PlausibleHouseNumber(words[i].text) && !postcode.MatchString(words[i+1].text) &&
				(strings.Contains(words[i].before, ",") || !year && !linkWords[words[i-1].text]) {
				return i
			}
		}
		return 0
	}
	if !numbered {
		return 0
	}
	n := 1
	for n < len(words) && !strings.Contains(words[n].before, ",") && !postcode.MatchString(words[n].text) {
		n++
	}
	return n
}
