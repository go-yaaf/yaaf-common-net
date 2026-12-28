package model

import (
	"fmt"
	"strconv"
	"strings"
)

// IPGeoAddress represents a WGS84 geographic location
type IPGeoAddress struct {
	IP          string  `json:"ip"`           // IP address
	CountryCode string  `json:"country_code"` // Country code (2 letters)
	CountryName string  `json:"country_name"` // Country name
	RegionName  string  `json:"region_name"`  // Region name
	CityName    string  `json:"city_name"`    // City name
	Latitude    float64 `json:"latitude"`     // Latitude
	Longitude   float64 `json:"longitude"`    // Longitude
	ZipCode     string  `json:"zip_code"`     // Zip code
	TimeZone    string  `json:"time_zone"`    // Time zone
	ASName      string  `json:"as_name"`      // Autonomous System name
	ASNumber    string  `json:"as_number"`    // Autonomous System number
}

// NewIPGeoAddress creates a new IPGeoAddress instance
func NewIPGeoAddress() *IPGeoAddress {
	return &IPGeoAddress{}
}

// WithIP sets the IP address
func (p *IPGeoAddress) WithIP(value string) *IPGeoAddress {
	p.IP = value
	return p
}

// WithCountryCode sets the country code
func (p *IPGeoAddress) WithCountryCode(value string) *IPGeoAddress {
	p.CountryCode = value
	return p
}

// WithCountryName sets the country name
func (p *IPGeoAddress) WithCountryName(value string) *IPGeoAddress {
	p.CountryName = value
	return p
}

// WithRegionName sets the region name
func (p *IPGeoAddress) WithRegionName(value string) *IPGeoAddress {
	p.RegionName = value
	return p
}

// WithCityName sets the city name
func (p *IPGeoAddress) WithCityName(value string) *IPGeoAddress {
	p.CityName = value
	return p
}

// WithLatitude sets the latitude
func (p *IPGeoAddress) WithLatitude(value float64) *IPGeoAddress {
	p.Latitude = value
	return p
}

// WithLongitude sets the longitude
func (p *IPGeoAddress) WithLongitude(value float64) *IPGeoAddress {
	p.Longitude = value
	return p
}

// WithZipCode sets the zip code
func (p *IPGeoAddress) WithZipCode(value string) *IPGeoAddress {
	p.ZipCode = value
	return p
}

// WithTimeZone sets the time zone
func (p *IPGeoAddress) WithTimeZone(value string) *IPGeoAddress {
	p.TimeZone = value
	return p
}

// WithASName sets the AS name
func (p *IPGeoAddress) WithASName(value string) *IPGeoAddress {
	p.ASName = value
	return p
}

// WithASNumber sets the AS number
func (p *IPGeoAddress) WithASNumber(value string) *IPGeoAddress {
	p.ASNumber = value
	return p
}

// String returns the default string representation of the address (implements fmt.Stringer).
func (p *IPGeoAddress) String() string {
	return fmt.Sprintf("[%s], %s, %s, %s %s", p.ASName, p.CityName, p.RegionName, p.CountryName, p.ZipCode)
}

// Format returns a string representation of the address in the provided format.
// If format is empty, the default String() format is used.
func (p *IPGeoAddress) Format(format string) string {
	if len(format) == 0 {
		return p.String()
	}
	replacer := strings.NewReplacer(
		"{ip}", p.IP,
		"{country_code}", p.CountryCode,
		"{country_name}", p.CountryName,
		"{region_name}", p.RegionName,
		"{city_name}", p.CityName,
		"{latitude}", strconv.FormatFloat(p.Latitude, 'f', 6, 64),
		"{longitude}", strconv.FormatFloat(p.Longitude, 'f', 6, 64),
		"{zip_code}", p.ZipCode,
		"{time_zone}", p.TimeZone,
		"{as_name}", p.ASName,
		"{as_number}", p.ASNumber,
	)
	return replacer.Replace(format)
}
