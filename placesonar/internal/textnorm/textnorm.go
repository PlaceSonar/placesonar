// Package textnorm provides the text normalization shared by the scoring
// (comparing the input ↔ Photon fields). It is a common foundation: see
// SPEC §9.
package textnorm

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// abbreviations maps common street-type abbreviations to their expanded form
// (applied word by word after normalization).
var abbreviations = map[string]string{
	"st":   "saint",
	"ste":  "sainte",
	"av":   "avenue",
	"bd":   "boulevard",
	"bld":  "boulevard",
	"bvd":  "boulevard",
	"blvd": "boulevard",
	"rte":  "route",
}

// letters maps the (lowercase) letters that have no canonical decomposition to
// what people type without them.
var letters = map[rune]string{
	'œ': "oe", 'æ': "ae", 'ß': "ss", 'ł': "l", 'ø': "o", 'đ': "d", 'ð': "d", 'þ': "th", 'ı': "i",
}

// Normalize puts a string into a canonical form for comparison:
//   - lowercase,
//   - accent removal (NFD decomposition + filtering out diacritics), and letters
//     such as œ or ß spelled out,
//   - punctuation removal (replaced with spaces),
//   - whitespace collapse,
//   - expansion of street-type abbreviations (st→saint, ste→sainte, …).
func Normalize(s string) string {
	fields := fold(s)
	for i, w := range fields {
		if dev, ok := abbreviations[w]; ok {
			fields[i] = dev
		}
	}
	return strings.Join(fields, " ")
}

// AmbiguousSt is the word NormalizeQuery leaves as typed: "St Denis" is a saint,
// "Main St" a street. Only the result it is compared with can tell.
const AmbiguousSt = "st"

// NormalizeQuery is Normalize for what the user typed, AmbiguousSt excepted.
func NormalizeQuery(s string) string {
	fields := fold(s)
	for i, w := range fields {
		if dev, ok := abbreviations[w]; ok && w != AmbiguousSt {
			fields[i] = dev
		}
	}
	return strings.Join(fields, " ")
}

// fold splits s into lowercase words without accents nor punctuation.
func fold(s string) []string {
	// Canonical decomposition: separates base letters from diacritics.
	decomposed := norm.NFD.String(s)

	var b strings.Builder
	b.Grow(len(decomposed))
	for _, r := range decomposed {
		switch {
		case unicode.Is(unicode.Mn, r):
			// Nonspacing mark (diacritic): drop it.
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			r = unicode.ToLower(r)
			if spelled, ok := letters[r]; ok {
				b.WriteString(spelled)
			} else {
				b.WriteRune(r)
			}
		default:
			// Punctuation, symbols, spaces: normalized separator.
			b.WriteByte(' ')
		}
	}

	// strings.Fields splits on any run of whitespace (collapse) and trims
	// leading/trailing spaces.
	return strings.Fields(b.String())
}
