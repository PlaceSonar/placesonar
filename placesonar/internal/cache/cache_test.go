package cache

import "testing"

// TestKey checks the cache key construction: SIMPLE normalization
// (lowercase + collapsed whitespace), format "psn:<version>:<normQ>|<lang>|<cc>",
// and absence of limit in the key.
func TestKey(t *testing.T) {
	tests := []struct {
		name    string
		version string
		q       string
		lang    string
		cc      string
		want    string
	}{
		{
			name:    "lowercase and collapsed whitespace",
			version: "v1",
			q:       "12  Rue   De La Paix",
			lang:    "fr",
			cc:      "fr",
			want:    "psn:v1:12 rue de la paix|fr|fr",
		},
		{
			name:    "edge whitespace trimmed (Fields)",
			version: "v1",
			q:       "   lyon  ",
			lang:    "",
			cc:      "",
			want:    "psn:v1:lyon||",
		},
		{
			name:    "tabs and newlines treated as whitespace",
			version: "abc123",
			q:       "12\tRue\nDe\tLa Paix",
			lang:    "en",
			cc:      "de",
			want:    "psn:abc123:12 rue de la paix|en|de",
		},
		{
			name:    "empty q yields empty normQ",
			version: "v1",
			q:       "",
			lang:    "fr",
			cc:      "",
			want:    "psn:v1:|fr|",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Key(tt.version, tt.q, tt.lang, tt.cc); got != tt.want {
				t.Errorf("Key(%q,%q,%q,%q) = %q, want %q",
					tt.version, tt.q, tt.lang, tt.cc, got, tt.want)
			}
		})
	}
}

// TestKeyLangDistinction: without lang (...||fr) must differ from lang=fr
// (...|fr|fr) — intended behavior (SPEC §10).
func TestKeyLangDistinction(t *testing.T) {
	noLang := Key("v1", "paris", "", "fr")
	withLang := Key("v1", "paris", "fr", "fr")
	if noLang == withLang {
		t.Fatalf("identical keys despite differing lang: %q == %q", noLang, withLang)
	}
	if noLang != "psn:v1:paris||fr" {
		t.Errorf("noLang = %q, want %q", noLang, "psn:v1:paris||fr")
	}
	if withLang != "psn:v1:paris|fr|fr" {
		t.Errorf("withLang = %q, want %q", withLang, "psn:v1:paris|fr|fr")
	}
}

// TestKeyVersionInvalidation: a version change changes the key
// (automatic invalidation of the stale cache, SPEC §10).
func TestKeyVersionInvalidation(t *testing.T) {
	k1 := Key("v1", "12 rue de la paix", "fr", "fr")
	k2 := Key("v2", "12 rue de la paix", "fr", "fr")
	if k1 == k2 {
		t.Fatalf("identical keys despite a different version: %q", k1)
	}
}

// TestKeyNormalizationCollapsesEquivalentQueries: two inputs that differ only
// in case and spacing land on the same key.
func TestKeyNormalizationCollapsesEquivalentQueries(t *testing.T) {
	a := Key("v1", "12 Rue de la Paix", "fr", "fr")
	b := Key("v1", "12   RUE  de  la  paix", "fr", "fr")
	if a != b {
		t.Fatalf("different keys for equivalent inputs: %q != %q", a, b)
	}
}
