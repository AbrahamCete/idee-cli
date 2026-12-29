// Package idee queries the Spanish Spatial Data Infrastructure (IDEE / IGN) OGC API
// Features service, for transport and hydrography, in a strictly read-only way.
package idee

import "time"

const (
	// DefaultFeaturesURL is the production OGC API Features origin.
	DefaultFeaturesURL = "https://api-features.idee.es"

	// FeaturesEnv names the loopback-only testing override.
	FeaturesEnv = "IDEE_FEATURES_BASE_URL"

	// UserAgent identifies this tool honestly to the upstream services.
	UserAgent = "idee-cli/0.2 (+https://github.com/AbrahamCete/idee-cli)"

	// DefaultTimeout bounds one whole command, including pagination and one retry.
	DefaultTimeout = 60 * time.Second

	AttributionText = "IGN / IDEE"
	LicenseText     = "CC-BY 4.0"
	LicenseURL      = "https://www.ign.es/resources/licencia/Condiciones_licenciaUso_IGN.pdf"
)

// ValidationError reports invalid user input, detected before any network I/O.
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// UpstreamError reports a service, transport, or response-integrity failure.
type UpstreamError struct {
	StatusCode int
	Blocked    bool
	RetryAfter string
	Message    string
}

func (e *UpstreamError) Error() string { return e.Message }

// Source carries the attribution that must accompany every result.
type Source struct {
	Attribution string `json:"attribution"`
	License     string `json:"license"`
	LicenseURL  string `json:"license_url"`
	Dataset     string `json:"dataset"`
	ServiceURL  string `json:"service_url"`
	Loopback    bool   `json:"loopback_override,omitempty"`
}

func (c *Client) source(dataset string) Source {
	return Source{
		Attribution: AttributionText,
		License:     LicenseText,
		LicenseURL:  LicenseURL,
		Dataset:     dataset,
		ServiceURL:  c.baseURL,
		Loopback:    isLoopbackBaseURL(c.baseURL),
	}
}

// Feature is one normalized infrastructure record. Attributes that IDEE leaves null,
// blank, or filled with a sentinel are omitted.
type Feature struct {
	ID             string    `json:"id"`
	Name           *string   `json:"name,omitempty"`
	Lat            *float64  `json:"lat,omitempty"`
	Lon            *float64  `json:"lon,omitempty"`
	GeometryZM     *float64  `json:"geometry_z_m,omitempty"`
	GeometryType   string    `json:"geometry_type,omitempty"`
	GeometryBBox   []float64 `json:"geometry_bbox,omitempty"`
	GeometryStatus string    `json:"geometry_status"`
	DistanceM      *float64  `json:"distance_m,omitempty"`

	StationCode *string `json:"station_code,omitempty"`
	Platforms   *int64  `json:"platforms,omitempty"`
	Use         *string `json:"use,omitempty"`
	NodeType    *string `json:"node_type,omitempty"`

	Km        *int64  `json:"km,omitempty"`
	Network   *string `json:"network,omitempty"`
	RouteID   *string `json:"route_id,omitempty"`
	LinkID    *string `json:"link_id,omitempty"`
	Direction *string `json:"direction,omitempty"`

	IATA         *string  `json:"iata,omitempty"`
	ICAO         *string  `json:"icao,omitempty"`
	Type         *string  `json:"type,omitempty"`
	Category     *string  `json:"category,omitempty"`
	Altitude     *float64 `json:"altitude_as_published,omitempty"`
	AltitudeUnit *string  `json:"altitude_unit_as_published,omitempty"`

	RiverBasinDistrict *string  `json:"river_basin_district,omitempty"`
	CrestElevationM    *float64 `json:"crest_elevation_m,omitempty"`
	CrestLengthM       *float64 `json:"crest_length_m,omitempty"`
	crestOmitted       bool     // a filler crest value was dropped; reported as a result note
	Material           *string  `json:"material,omitempty"`
	Tidal              *bool    `json:"tidal,omitempty"`
	AreaM2             *float64 `json:"area_m2,omitempty"`

	Surface         *string `json:"surface,omitempty"`
	FormOfWay       *string `json:"form_of_way,omitempty"`
	FunctionalClass *string `json:"functional_class,omitempty"`
	Lanes           *int64  `json:"lanes,omitempty"`
	Fictitious      *bool   `json:"fictitious,omitempty"`

	Status     *string `json:"status,omitempty"`
	RecordedAt *string `json:"recorded_at,omitempty"`
}

// Geometry status values.
const (
	GeometryOK          = "ok"
	GeometryMissing     = "missing"
	GeometryOutOfBounds = "outside_spain_bounds"
)

// UpstreamCounts reports what IDEE itself declared for the server-side part of a query.
type UpstreamCounts struct {
	NumberMatched  *int `json:"number_matched,omitempty"`
	NumberReturned int  `json:"number_returned"`
	Requests       int  `json:"requests"`
}

// SearchResult is one page of features. NumberMatched is the exact total after every
// filter; it is omitted when IDEE does not declare a total.
type SearchResult struct {
	Source         Source         `json:"source"`
	Kind           string         `json:"kind"`
	Collection     string         `json:"collection"`
	CRS            string         `json:"crs"`
	BBox           []float64      `json:"bbox,omitempty"`
	NumberMatched  *int           `json:"number_matched,omitempty"`
	NumberReturned int            `json:"number_returned"`
	Offset         int            `json:"offset"`
	Truncated      bool           `json:"truncated"`
	NextOffset     *int           `json:"next_offset,omitempty"`
	Upstream       UpstreamCounts `json:"upstream"`
	Features       []Feature      `json:"features"`
	Notes          []string       `json:"notes,omitempty"`
}

// CatalogEntry describes one exposed upstream collection.
type CatalogEntry struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title,omitempty"`
	Available bool   `json:"available"`
	Scope     string `json:"scope"`
}

// Exclusion documents an upstream resource this tool deliberately does not expose.
type Exclusion struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// CatalogResult lists the exposed collections, checked live against IDEE.
type CatalogResult struct {
	Sources     []Source       `json:"sources"`
	Collections []CatalogEntry `json:"collections"`
	Excluded    []Exclusion    `json:"excluded"`
}
