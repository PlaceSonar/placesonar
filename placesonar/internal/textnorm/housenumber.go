package textnorm

import (
	"regexp"
	"strconv"
	"strings"
)

// Longest number still read as a house number when nothing confirms it. Five
// digits and more are postcodes in most countries.
const maxHouseDigits = 4

var (
	// spacedSuffix matches a number separated from its suffix ("12 bis",
	// "12 B rue …"). A single letter only counts when another word follows: "12 b"
	// may be the start of "12 boulevard". An elision ("12 d'Artagnan") never
	// matches because the letter must be followed by a space or a comma.
	spacedSuffix = regexp.MustCompile(`(?i)(^|[^\pL\pN])(\d{1,4})\s+(?:(bis|ter|quater|quinquies)([^\pL\pN]|$)|([a-h])([\s,]+[\pL\pN]))`)

	// leadingNumber captures what follows a leading house number or range, once
	// the suffixes are joined.
	leadingNumber = regexp.MustCompile(`(?i)^\d{1,4}(?:bis|ter|quater|quinquies|[a-h])?(?:\s*[-/]\s*\d{1,4}[a-h]?)?[\s,]+(.*\pL.*)$`)

	// typedNumber captures the number or range that starts a query, once the
	// suffixes are joined.
	typedNumber = regexp.MustCompile(`(?i)^(\d{1,4})(bis|ter|quater|quinquies|[a-h])?(?:\s*([-/])\s*(\d{1,4})([a-h])?)?(?:[\s,]|$)`)

	houseToken  = regexp.MustCompile(`^(\d+)(bis|ter|quater|quinquies|[a-z])?$`)
	numberRange = regexp.MustCompile(`^(\d{1,4})\s*-\s*(\d{1,4})$`)
)

// JoinNumberSuffix glues a house-number suffix to its number, so that "12 bis"
// and "12bis" compare equal once normalized. The rest of s is left untouched.
func JoinNumberSuffix(s string) string {
	return spacedSuffix.ReplaceAllString(s, "$1$2$3$4$5$6")
}

// StripLeadingHouseNumber returns the raw query without its leading house number
// ("12 bis rue Pasteur" → "rue Pasteur"). ok is false when the query does not
// start with a house number followed by some text: "75002 paris" starts with a
// postcode and "5th avenue" with a street name.
func StripLeadingHouseNumber(q string) (rest string, ok bool) {
	m := leadingNumber.FindStringSubmatch(strings.TrimSpace(JoinNumberSuffix(q)))
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

// LeadingHouseNumber returns the house number that starts the raw query, spelled
// as on an address: "12bis rue X" → "12 bis", "12b rue X" → "12B", "12 - 14 rue
// X" → "12-14". Empty when there is none.
func LeadingHouseNumber(q string) string {
	m := typedNumber.FindStringSubmatch(strings.TrimSpace(JoinNumberSuffix(q)))
	if m == nil {
		return ""
	}
	return m[1] + displaySuffix(m[2]) + m[3] + m[4] + displaySuffix(m[5])
}

// DisplayHouseNumber spells a normalized token as on an address.
func DisplayHouseNumber(token string) string {
	base, suffix, ok := SplitHouseNumber(token)
	if !ok {
		return token
	}
	return base + displaySuffix(suffix)
}

func displaySuffix(s string) string {
	if len(s) > 1 {
		return " " + strings.ToLower(s)
	}
	return strings.ToUpper(s)
}

// SplitHouseNumber splits a normalized token into its number and suffix
// ("12bis" → "12", "bis"). ok is false when the token is not a number.
func SplitHouseNumber(token string) (base, suffix string, ok bool) {
	m := houseToken.FindStringSubmatch(token)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// PlausibleHouseNumber reports whether token can be read as a house number
// without any confirmation from the result.
func PlausibleHouseNumber(token string) bool {
	base, _, ok := SplitHouseNumber(token)
	return ok && len(base) <= maxHouseDigits
}

// HouseNumberMatch qualifies a typed number against the number of a result.
type HouseNumberMatch int

const (
	HouseNumberDifferent HouseNumberMatch = iota // "12" vs "27"
	HouseNumberSameBase                          // "12" vs "12 bis"
	HouseNumberExact                             // "12bis" vs "12 Bis", "14" vs "12-16"
)

// CompareHouseNumber compares a normalized typed token with the raw house number
// of a result, which may hold a list ("12;14") or a range ("12-16").
func CompareHouseNumber(typed, result string) HouseNumberMatch {
	base, _, ok := SplitHouseNumber(typed)
	if !ok {
		return HouseNumberDifferent
	}
	best := HouseNumberDifferent
	for _, part := range strings.FieldsFunc(result, func(r rune) bool { return r == ';' || r == ',' }) {
		part = strings.TrimSpace(part)
		if m := numberRange.FindStringSubmatch(part); m != nil && base == typed {
			n, _ := strconv.Atoi(base)
			low, _ := strconv.Atoi(m[1])
			high, _ := strconv.Atoi(m[2])
			// Street sides: a range only covers the numbers of its own parity.
			if n == high || (n >= low && n <= high && (n-low)%2 == 0) {
				return HouseNumberExact
			}
			continue
		}
		for _, w := range strings.Fields(Normalize(JoinNumberSuffix(part))) {
			if w == typed {
				return HouseNumberExact
			}
			if b, _, ok := SplitHouseNumber(w); ok && b == base {
				best = HouseNumberSameBase
			}
		}
	}
	return best
}
