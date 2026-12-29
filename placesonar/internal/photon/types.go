package photon

// Response is the GeoJSON response returned by Photon.
type Response struct {
	Features []Feature `json:"features"`
}

// Feature is an individual Photon result.
type Feature struct {
	Geometry   Geometry   `json:"geometry"`
	Properties Properties `json:"properties"`
}

// Geometry carries the coordinates of a Feature.
type Geometry struct {
	Coordinates []float64 `json:"coordinates"` // [lon, lat]
}

// Properties groups the address attributes returned by Photon.
type Properties struct {
	Name        string `json:"name"`
	HouseNumber string `json:"housenumber"`
	Street      string `json:"street"`
	Postcode    string `json:"postcode"`
	City        string `json:"city"`
	District    string `json:"district"`
	Locality    string `json:"locality"`
	County      string `json:"county"`
	State       string `json:"state"`
	Country     string `json:"country"`
	CountryCode string `json:"countrycode"`
	OSMKey      string `json:"osm_key"`
	OSMValue    string `json:"osm_value"`
	Type        string `json:"type"` // house, street, city, locality, district...

	// Source is empty for Photon, SourceBAN for an address of the BAN.
	Source string `json:"source,omitempty"`
}

// SourceBAN marks what comes from the Base Adresse Nationale (see package ban).
const SourceBAN = "ban"
