package scoring

import (
	"strings"

	"placesonar/internal/photon"
	"placesonar/internal/textnorm"
)

// numberMatch qualifies the typed house number against a result.
type numberMatch int

const (
	numberUntyped   numberMatch = iota // no house number in the query
	numberMissing                      // typed, but the result has none
	numberDifferent                    // typed "12", result "27"
	numberSameBase                     // typed "12", result "12 bis"
	numberExact                        // same number, suffix included
)

// queryMatch is the reading of a query against ONE result. The same word may
// play a different part depending on the result: in "rue du 8 mai 1945" the "8"
// belongs to the street of one result and is a house number for another.
type queryMatch struct {
	number      numberMatch
	typedNumber string
	// numberOnStreet: the query places the typed number on the street of this
	// result, before it ("14 rue X") or after it ("Hauptstrasse 12").
	numberOnStreet bool
	// typed is the query without its house number; text also drops the stop words.
	typed, text []string
	// rest holds the words of text that are not part of the street.
	rest []string
	// postcode reports a typed postcode: exact, or partial while it is typed.
	postcodeExact, postcodePartial bool
	// unmatched holds the words of rest found nowhere in the result.
	unmatched []string
}

// matchQuery reads the normalized query (see normalizeQuery) against p.
func matchQuery(p photon.Properties, normQuery string) queryMatch {
	var m queryMatch
	words := strings.Fields(normQuery)
	street := strings.Fields(textnorm.Normalize(p.Street))
	postcode := strings.Fields(textnorm.Normalize(p.Postcode))
	resolveSt(p, words)

	inStreet := consumeStreet(words, street)
	isNumber := m.readHouseNumber(p, words, street, inStreet, postcode)

	places := placeWords(p, street)
	for i, w := range words {
		if isNumber[i] {
			continue
		}
		m.typed = append(m.typed, w)
		if stopWords[w] {
			continue
		}
		m.text = append(m.text, w)
		if inStreet[i] {
			continue
		}
		m.rest = append(m.rest, w)

		exact, partial := lookup(postcode, w)
		switch {
		case startsWithDigit(w) && exact:
			m.postcodeExact = true
		case startsWithDigit(w) && partial:
			m.postcodePartial = true
		case exact || partial:
			// Alphanumeric postcode (GB, NL…).
		case startsWithDigit(w) && len(postcode) == 0:
			// Nothing to compare the postcode with.
		default:
			// Each place word is used once: "rue de Lyon Lyon" is not fully
			// matched by "Rue Pasteur, Lyon".
			if j := indexOf(places, w); j >= 0 {
				places[j] = ""
			} else if _, pre := lookup(places, w); !pre {
				m.unmatched = append(m.unmatched, w)
			}
		}
	}
	return m
}

// consumeStreet flags the query words that belong to the street, each street
// word being used once. Exact words first, from the END of the query: in "8 rue
// du 8 mai 1945" the leading 8 stays available as the house number. Remaining
// words may then match as prefixes (typing in progress, "r." for "rue").
func consumeStreet(words, street []string) []bool {
	inStreet := make([]bool, len(words))
	used := make([]bool, len(street))
	take := func(i int, match func(streetWord, w string) bool) {
		for j, sw := range street {
			if !used[j] && match(sw, words[i]) {
				used[j], inStreet[i] = true, true
				return
			}
		}
	}
	for i := len(words) - 1; i >= 0; i-- {
		take(i, func(sw, w string) bool { return sw == w })
	}
	for i, w := range words {
		if !inStreet[i] && !startsWithDigit(w) {
			take(i, strings.HasPrefix)
		}
	}
	return inStreet
}

// readHouseNumber finds the typed house number, fills m.number and flags the
// words it uses. A number at the start of the query wins; otherwise the first
// number outside the street does ("Hauptstrasse 12, Berlin").
func (m *queryMatch) readHouseNumber(p photon.Properties, words, street []string, inStreet []bool, postcode []string) []bool {
	isNumber := make([]bool, len(words))
	matches := func(w string) textnorm.HouseNumberMatch {
		return textnorm.CompareHouseNumber(w, p.HouseNumber)
	}
	isPostcode := func(w string) bool {
		exact, partial := lookup(postcode, w)
		return exact || partial
	}

	// Leading run: one number, or the two bounds of a range ("12-14 rue X").
	last := -1
	for i, w := range words {
		if _, _, ok := textnorm.SplitHouseNumber(w); !ok || inStreet[i] {
			break
		}
		if matches(w) != textnorm.HouseNumberExact &&
			(!textnorm.PlausibleHouseNumber(w) || (len(w) == 4 && isPostcode(w))) {
			break
		}
		last = i
	}
	if last < 0 {
		for i, w := range words {
			if _, _, ok := textnorm.SplitHouseNumber(w); !ok || inStreet[i] {
				continue
			}
			if matches(w) != textnorm.HouseNumberExact && (!textnorm.PlausibleHouseNumber(w) || isPostcode(w)) {
				continue
			}
			m.setNumber(p, w, matches(w))
			m.numberOnStreet = followsStreet(p, words, inStreet, i)
			isNumber[i] = true
			return isNumber
		}
		return isNumber
	}
	for i := 0; i <= last; i++ {
		m.setNumber(p, words[i], matches(words[i]))
		isNumber[i] = true
	}
	// Followed by the street, or it may well be a 4-digit postcode ("1200 Genève").
	m.numberOnStreet = startsStreet(words[last+1:], street)
	return isNumber
}

// startsStreet reports whether the first word that means something is one of the
// street. inStreet cannot tell: in "12 La Roche, 17170 La Grève", the "la" of the
// street is taken by the city.
func startsStreet(words, street []string) bool {
	for i, w := range words {
		if stopWords[w] && i+1 < len(words) {
			continue
		}
		exact, partial := lookup(street, w)
		return exact || partial
	}
	return false
}

// numberLast lists the countries that write the house number after the street.
// Elsewhere, a number there is rather the start of a postcode.
var numberLast = map[string]bool{
	"at": true, "be": true, "bg": true, "ch": true, "cz": true, "de": true, "dk": true, "ee": true,
	"es": true, "fi": true, "gr": true, "hr": true, "hu": true, "is": true, "it": true, "li": true,
	"lt": true, "lv": true, "nl": true, "no": true, "pl": true, "pt": true, "ro": true, "rs": true,
	"se": true, "si": true, "sk": true,
}

// followsStreet reports whether words[i] is a house number written right after
// the whole street, in a country where it is the custom.
func followsStreet(p photon.Properties, words []string, inStreet []bool, i int) bool {
	base, _, _ := textnorm.SplitHouseNumber(words[i])
	if !numberLast[strings.ToLower(p.CountryCode)] || len(base) > 3 || i == 0 || !inStreet[i-1] {
		return false
	}
	typed := 0
	for _, in := range inStreet[:i] {
		if in {
			typed++
		}
	}
	return typed == len(strings.Fields(textnorm.Normalize(p.Street)))
}

// resolveSt replaces each "st" of the query by the word it stands for in p. A
// saint is followed by its name: "12 st james st" is in Saint James Street.
func resolveSt(p photon.Properties, words []string) {
	if indexOf(words, textnorm.AmbiguousSt) < 0 {
		return
	}
	result := strings.Fields(textnorm.Normalize(strings.Join([]string{p.Street, p.Name, p.City, p.District, p.Locality}, " ")))
	for i, w := range words {
		if w != textnorm.AmbiguousSt {
			continue
		}
		words[i] = "saint"
		if indexOf(result, "street") >= 0 {
			words[i] = "street"
		} else if _, partial := lookup(result, w); partial {
			words[i] = w // "Strasbourg" being typed
		}
		for j, r := range result {
			isSaint := r == "saint" || r == "sankt" || r == "sint"
			if isSaint && i+1 < len(words) && j+1 < len(result) && strings.HasPrefix(result[j+1], words[i+1]) {
				words[i] = r
				break
			}
		}
	}
}

// setNumber keeps the best match among the numbers of a range.
func (m *queryMatch) setNumber(p photon.Properties, typed string, match textnorm.HouseNumberMatch) {
	n := numberDifferent
	switch {
	case p.HouseNumber == "":
		n = numberMissing
	case match == textnorm.HouseNumberExact:
		n = numberExact
	case match == textnorm.HouseNumberSameBase:
		n = numberSameBase
	}
	if n > m.number {
		m.number, m.typedNumber = n, typed
	}
}

// placeWords lists the words that locate p, street excluded: in "rue de Lyon
// Lyon", the second "Lyon" must match the city.
func placeWords(p photon.Properties, street []string) []string {
	parts := []string{p.City, p.District, p.Locality, p.County, p.State, p.Country, p.CountryCode}
	if name := textnorm.Normalize(p.Name); name != strings.Join(street, " ") {
		parts = append(parts, p.Name)
	}
	return strings.Fields(textnorm.Normalize(strings.Join(parts, " ")))
}

// lookup reports whether w is one of the words, or the start of one of them.
func lookup(words []string, w string) (exact, partial bool) {
	for _, x := range words {
		if x == w {
			return true, false
		}
		partial = partial || strings.HasPrefix(x, w)
	}
	return false, partial
}

func indexOf(words []string, w string) int {
	for i, x := range words {
		if x == w {
			return i
		}
	}
	return -1
}

func startsWithDigit(w string) bool { return w != "" && w[0] >= '0' && w[0] <= '9' }

// normalizeQuery prepares the raw query for matchQuery.
func normalizeQuery(q string) string {
	return textnorm.NormalizeQuery(textnorm.JoinNumberSuffix(q))
}
