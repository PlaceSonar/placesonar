package ban

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"placesonar/internal/photon"
)

func TestSearch(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path + "?" + r.URL.RawQuery
		_, _ = w.Write([]byte(`{"features":[
			{"geometry":{"type":"Point","coordinates":[0.06,48.68]},"properties":{"type":"housenumber","name":"12 Le Bourg",
			 "housenumber":"12","street":"Le Bourg","postcode":"61570","city":"Boissei-la-Lande","context":"61, Orne, Normandie"}},
			{"properties":{"type":"street","name":"Rue de Paris","street":"Rue de Paris","postcode":"97400","city":"Saint-Denis","context":"974, La Réunion"}},
			{"properties":{"type":"locality","name":"Le Moulin","postcode":"01000","city":"Bourg"}},
			{"properties":{"type":"municipality","name":"Bourg","city":"Bourg"}}]}`))
	}))
	defer srv.Close()

	features, err := NewClient(srv.URL+"/", time.Second).Search(context.Background(), "12 le bourg", "de")
	if err != nil {
		t.Fatal(err)
	}
	if want := "/search/?autocomplete=1&limit=10&q=12+le+bourg"; got != want {
		t.Errorf("requested %s, want %s", got, want)
	}
	base := photon.Properties{Country: "Frankreich", CountryCode: "FR", Source: "ban"}
	house, street, hamlet := base, base, base
	house.Type, house.HouseNumber, house.Street, house.Postcode, house.City = "house", "12", "Le Bourg", "61570", "Boissei-la-Lande"
	house.County, house.State = "Orne", "Normandie"
	street.Type, street.Name, street.Street, street.Postcode, street.City = "street", "Rue de Paris", "Rue de Paris", "97400", "Saint-Denis"
	street.State = "La Réunion"
	hamlet.Type, hamlet.Name, hamlet.Postcode, hamlet.City = "locality", "Le Moulin", "01000", "Bourg"
	want := []photon.Properties{house, street, hamlet}
	if len(features) != len(want) {
		t.Fatalf("got %d features: %+v", len(features), features)
	}
	for i, f := range features {
		if !reflect.DeepEqual(f.Properties, want[i]) {
			t.Errorf("feature %d:\n got %+v\nwant %+v", i, f.Properties, want[i])
		}
	}
	if c := features[0].Geometry.Coordinates; len(c) != 2 || c[0] != 0.06 || c[1] != 48.68 {
		t.Errorf("coordinates: %v", c)
	}
}

func TestNewClient_Disabled(t *testing.T) {
	if NewClient("", time.Second) != nil {
		t.Error("no URL: want no client")
	}
}
