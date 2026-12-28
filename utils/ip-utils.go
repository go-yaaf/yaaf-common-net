package utils

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-yaaf/yaaf-common-net/model"
)

var wellKnownDNS = []string{
	"8.8.8.8", "8.8.4.4", // Google Public DNS
	"1.1.1.1", "1.0.0.1", // Cloudflare DNS
	"9.9.9.9", "149.112.112.112", // Quad9 DNS
	"208.67.222.222", "208.67.220.220", // OpenDNS
	"94.140.14.14", "94.140.15.15", // AdGuard DNS
	"77.88.8.8", "77.88.8.1", // Yandex DNS
	"76.76.19.19", "76.223.122.150", // Alternate DNS
	"185.228.168.9", "185.228.169.9", // CleanBrowsing DNS
}

var wellKnownDNSSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(wellKnownDNS))
	for _, ip := range wellKnownDNS {
		m[ip] = struct{}{}
	}
	return m
}()

const (
	bulkLookupURL                = "https://bulk.ip2location.io/"
	singleLookupURL              = "https://api.ip2location.io/"
	bulkLookupBatchSize          = 1000
	bulkLookupMaxWorker          = 4
	singleLookupWorkers          = 8
	bulkLookupFields             = "country_code,country_name,region_name,city_name,latitude,longitude,zip_code,time_zone,asn,as"
	maxBulkLookupResponseBytes   = 16 << 20 // 16 MiB
	maxSingleLookupResponseBytes = 1 << 20  // 1 MiB
)

var defaultIPUtilsHTTPClient = func() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 16
	transport.MaxIdleConnsPerHost = 8

	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: transport,
	}
}()

// IPUtilsStruct is a structure for IP utilities
type IPUtilsStruct struct {
	apiKey        string
	httpClient    *http.Client
	bulkBaseURL   string
	singleBaseURL string
}

// IPUtils is a factory method that acts as a static member.
// The IP2Location API key must be supplied by the caller; lookups return an
// error when it is empty (no shared/hardcoded key is used).
func IPUtils(apiKey string) *IPUtilsStruct {
	return &IPUtilsStruct{
		apiKey:        strings.TrimSpace(apiKey),
		httpClient:    defaultIPUtilsHTTPClient,
		bulkBaseURL:   bulkLookupURL,
		singleBaseURL: singleLookupURL,
	}
}

type bulkLookupResult struct {
	CountryCode string  `json:"country_code"`
	CountryName string  `json:"country_name"`
	RegionName  string  `json:"region_name"`
	CityName    string  `json:"city_name"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	ZipCode     string  `json:"zip_code"`
	TimeZone    string  `json:"time_zone"`
	ASNumber    string  `json:"asn"`
	ASName      string  `json:"as"`
}

type bulkLookupErrorResponse struct {
	Error struct {
		ErrorCode    int    `json:"error_code"`
		ErrorMessage string `json:"error_message"`
	} `json:"error"`
}

type bulkLookupRequestError struct {
	statusCode int
	errorCode  int
	message    string
}

func (e *bulkLookupRequestError) Error() string {
	if e.errorCode > 0 {
		return fmt.Sprintf("bulk lookup failed with status %d (code %d): %s", e.statusCode, e.errorCode, e.message)
	}
	return fmt.Sprintf("bulk lookup failed with status %d: %s", e.statusCode, e.message)
}

// GeoLookupWKT invokes Geo IP and returns location as a WKT string.
func (t *IPUtilsStruct) GeoLookupWKT(ip string) (string, error) {
	if strings.TrimSpace(t.apiKey) == "" {
		return "", errors.New("IP2Location API key is not set")
	}
	trimmed := strings.TrimSpace(ip)
	parsed := net.ParseIP(trimmed)
	if parsed == nil {
		return "", fmt.Errorf("invalid IP address: %q", ip)
	}

	res, err := t.fetchSingleLookup(context.Background(), parsed.String())
	if err != nil {
		return "", err
	}

	return model.NewIPGeoPoint(res.Longitude, res.Latitude).WKT(), nil
}

// AddressLookup invokes Geo IP and returns address as a formatted string.
func (t *IPUtilsStruct) AddressLookup(ip string, format string) (string, error) {
	ipga, err := t.FullAddressLookup(ip)
	if err != nil {
		return "", err
	}
	return ipga.Format(format), nil
}

// FullAddressLookup invokes Geo IP and returns address as an object.
func (t *IPUtilsStruct) FullAddressLookup(ip string) (*model.IPGeoAddress, error) {
	if strings.TrimSpace(t.apiKey) == "" {
		return nil, errors.New("IP2Location API key is not set")
	}
	trimmed := strings.TrimSpace(ip)
	parsed := net.ParseIP(trimmed)
	if parsed == nil {
		return nil, fmt.Errorf("invalid IP address: %q", ip)
	}

	res, err := t.fetchSingleLookup(context.Background(), parsed.String())
	if err != nil {
		return nil, err
	}

	ipga := model.NewIPGeoAddress().
		WithIP(trimmed).
		WithCountryCode(res.CountryCode).
		WithCountryName(res.CountryName).
		WithRegionName(res.RegionName).
		WithCityName(res.CityName).
		WithLatitude(res.Latitude).
		WithLongitude(res.Longitude).
		WithASName(res.ASName).
		WithASNumber(res.ASNumber).
		WithZipCode(res.ZipCode).
		WithTimeZone(res.TimeZone)
	return ipga, nil
}

// LookupGeoAndAddress resolves a list of IP addresses through the IP2Location APIs.
// It validates the input, removes non-public IPs (private, loopback, link-local, unspecified,
// and multicast), de-duplicates repeated public IPs, and attempts the bulk API first. When
// the bulk endpoint is unavailable for the current plan, it falls back to concurrent single-IP
// lookups while keeping the same method signature and returning a unique result set ordered by
// the first public occurrence of each IP in the input slice.
// The method returns an error if any IP is invalid, if both lookup strategies fail, or if the API
// omits data for one of the requested public IPs.
func (t *IPUtilsStruct) LookupGeoAndAddress(ips []string) ([]model.IPGeoAddress, error) {
	if len(ips) == 0 {
		return []model.IPGeoAddress{}, nil
	}
	if strings.TrimSpace(t.apiKey) == "" {
		return nil, errors.New("IP2Location API key is not set")
	}

	uniqueIPs, err := normalizeLookupIPs(ips)
	if err != nil {
		return nil, err
	}
	if len(uniqueIPs) == 0 {
		return []model.IPGeoAddress{}, nil
	}

	resultsByIP, err := t.lookupGeoAndAddressWithBulk(uniqueIPs)
	if err != nil {
		if !shouldFallbackToSingleLookup(err) {
			return nil, err
		}

		resultsByIP, err = t.lookupGeoAndAddressForSingleIp(uniqueIPs)
		if err != nil {
			return nil, err
		}
	}

	return buildOrderedAddresses(uniqueIPs, resultsByIP)
}

func (t *IPUtilsStruct) lookupGeoAndAddressWithBulk(uniqueIPs []string) (map[string]model.IPGeoAddress, error) {
	batches := splitIPBatches(uniqueIPs, bulkLookupBatchSize)
	workerCount := min(len(batches), bulkLookupMaxWorker)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	var mu sync.Mutex
	var errOnce sync.Once
	var nextIdx atomic.Int64
	nextIdx.Store(-1)
	errCh := make(chan error, 1)
	resultsByIP := make(map[string]model.IPGeoAddress, len(uniqueIPs))

	reportError := func(err error) {
		errOnce.Do(func() {
			errCh <- err
			cancel()
		})
	}

	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for {
				if ctx.Err() != nil {
					return
				}
				idx := int(nextIdx.Add(1))
				if idx >= len(batches) {
					return
				}
				batch := batches[idx]

				batchLookups, lookupErr := t.lookupGeoAndAddressBatch(ctx, batch)
				if lookupErr != nil {
					reportError(lookupErr)
					return
				}

				mu.Lock()
				for _, ip := range batch {
					addr, ok := batchLookups[ip]
					if !ok {
						mu.Unlock()
						reportError(fmt.Errorf("bulk lookup returned no result for IP %s", ip))
						return
					}
					resultsByIP[ip] = addr
				}
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	select {
	case err := <-errCh:
		return nil, err
	default:
		return resultsByIP, nil
	}
}

func (t *IPUtilsStruct) lookupGeoAndAddressForSingleIp(uniqueIPs []string) (map[string]model.IPGeoAddress, error) {
	workerCount := min(len(uniqueIPs), singleLookupWorkers)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	var mu sync.Mutex
	var errOnce sync.Once
	var nextIdx atomic.Int64
	nextIdx.Store(-1)
	errCh := make(chan error, 1)
	resultsByIP := make(map[string]model.IPGeoAddress, len(uniqueIPs))

	reportError := func(err error) {
		errOnce.Do(func() {
			errCh <- err
			cancel()
		})
	}

	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()

			for {
				if ctx.Err() != nil {
					return
				}
				idx := int(nextIdx.Add(1))
				if idx >= len(uniqueIPs) {
					return
				}
				ip := uniqueIPs[idx]

				addr, lookupErr := t.lookupGeoAndAddressSingle(ctx, ip)
				if lookupErr != nil {
					reportError(lookupErr)
					return
				}

				mu.Lock()
				resultsByIP[ip] = addr
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	select {
	case err := <-errCh:
		return nil, err
	default:
		return resultsByIP, nil
	}
}

func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response body exceeds %d bytes", limit)
	}
	return data, nil
}

func (t *IPUtilsStruct) lookupGeoAndAddressBatch(ctx context.Context, ips []string) (map[string]model.IPGeoAddress, error) {
	body, err := json.Marshal(ips)
	if err != nil {
		return nil, fmt.Errorf("marshal bulk lookup request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.resolveBulkLookupURL(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build bulk lookup request: %w", err)
	}

	query := req.URL.Query()
	query.Set("format", "json")
	query.Set("fields", bulkLookupFields)
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.apiKey)

	resp, err := t.resolveHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("bulk lookup request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	payload, err := readBoundedBody(resp.Body, maxBulkLookupResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("read bulk lookup response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, parseBulkLookupError(resp.StatusCode, payload)
	}

	raw := make(map[string]bulkLookupResult, len(ips))
	if err = json.Unmarshal(payload, &raw); err != nil {
		return nil, fmt.Errorf("decode bulk lookup response: %w", err)
	}

	result := make(map[string]model.IPGeoAddress, len(raw))
	for ip, item := range raw {
		result[ip] = mapLookupResult(ip, item)
	}
	return result, nil
}

func (t *IPUtilsStruct) fetchSingleLookup(ctx context.Context, ip string) (bulkLookupResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.resolveSingleLookupURL(), nil)
	if err != nil {
		return bulkLookupResult{}, fmt.Errorf("build single lookup request: %w", err)
	}

	query := req.URL.Query()
	query.Set("ip", ip)
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.apiKey)

	resp, err := t.resolveHTTPClient().Do(req)
	if err != nil {
		return bulkLookupResult{}, fmt.Errorf("single lookup request failed for IP %s: %w", ip, err)
	}
	defer func() { _ = resp.Body.Close() }()

	payload, err := readBoundedBody(resp.Body, maxSingleLookupResponseBytes)
	if err != nil {
		return bulkLookupResult{}, fmt.Errorf("read single lookup response for IP %s: %w", ip, err)
	}
	if resp.StatusCode != http.StatusOK {
		return bulkLookupResult{}, parseSingleLookupError(resp.StatusCode, payload)
	}

	var raw bulkLookupResult
	if err = json.Unmarshal(payload, &raw); err != nil {
		return bulkLookupResult{}, fmt.Errorf("decode single lookup response for IP %s: %w", ip, err)
	}
	return raw, nil
}

func (t *IPUtilsStruct) lookupGeoAndAddressSingle(ctx context.Context, ip string) (model.IPGeoAddress, error) {
	raw, err := t.fetchSingleLookup(ctx, ip)
	if err != nil {
		return model.IPGeoAddress{}, err
	}
	return mapLookupResult(ip, raw), nil
}

func normalizeLookupIPs(ips []string) ([]string, error) {
	uniqueIPs := make([]string, 0, len(ips))
	seen := make(map[string]struct{}, len(ips))

	for idx, rawIP := range ips {
		trimmed := strings.TrimSpace(rawIP)
		if trimmed == "" {
			return nil, fmt.Errorf("IP at index %d is empty", idx)
		}

		parsed := net.ParseIP(trimmed)
		if parsed == nil {
			return nil, fmt.Errorf("invalid IP at index %d: %q", idx, rawIP)
		}
		if !parsed.IsGlobalUnicast() || parsed.IsPrivate() {
			continue
		}

		canonical := parsed.String()
		if _, exists := seen[canonical]; !exists {
			uniqueIPs = append(uniqueIPs, canonical)
			seen[canonical] = struct{}{}
		}
	}

	return uniqueIPs, nil
}

func splitIPBatches(ips []string, size int) [][]string {
	if len(ips) == 0 || size <= 0 {
		return nil
	}

	batches := make([][]string, 0, (len(ips)+size-1)/size)
	for start := 0; start < len(ips); start += size {
		end := min(start+size, len(ips))
		batches = append(batches, ips[start:end])
	}
	return batches
}

func parseBulkLookupError(statusCode int, payload []byte) error {
	errorCode, message := parseLookupErrorPayload(statusCode, payload)
	return &bulkLookupRequestError{
		statusCode: statusCode,
		errorCode:  errorCode,
		message:    message,
	}
}

func (t *IPUtilsStruct) resolveBulkLookupURL() string {
	if strings.TrimSpace(t.bulkBaseURL) != "" {
		return t.bulkBaseURL
	}
	return bulkLookupURL
}

func (t *IPUtilsStruct) resolveSingleLookupURL() string {
	if strings.TrimSpace(t.singleBaseURL) != "" {
		return t.singleBaseURL
	}
	return singleLookupURL
}

func (t *IPUtilsStruct) resolveHTTPClient() *http.Client {
	if t.httpClient != nil {
		return t.httpClient
	}
	return defaultIPUtilsHTTPClient
}

func buildOrderedAddresses(uniqueIPs []string, resultsByIP map[string]model.IPGeoAddress) ([]model.IPGeoAddress, error) {
	results := make([]model.IPGeoAddress, 0, len(uniqueIPs))
	for _, ip := range uniqueIPs {
		addr, ok := resultsByIP[ip]
		if !ok {
			return nil, fmt.Errorf("lookup returned no result for IP %s", ip)
		}
		results = append(results, addr)
	}
	return results, nil
}

func mapLookupResult(ip string, item bulkLookupResult) model.IPGeoAddress {
	return model.IPGeoAddress{
		IP:          ip,
		CountryCode: item.CountryCode,
		CountryName: item.CountryName,
		RegionName:  item.RegionName,
		CityName:    item.CityName,
		Latitude:    item.Latitude,
		Longitude:   item.Longitude,
		ZipCode:     item.ZipCode,
		TimeZone:    item.TimeZone,
		ASName:      item.ASName,
		ASNumber:    item.ASNumber,
	}
}

func parseSingleLookupError(statusCode int, payload []byte) error {
	errorCode, message := parseLookupErrorPayload(statusCode, payload)
	if errorCode > 0 {
		return fmt.Errorf("single lookup failed with status %d (code %d): %s", statusCode, errorCode, message)
	}
	return fmt.Errorf("single lookup failed with status %d: %s", statusCode, message)
}

func parseLookupErrorPayload(statusCode int, payload []byte) (int, string) {
	var apiErr bulkLookupErrorResponse
	if err := json.Unmarshal(payload, &apiErr); err == nil && apiErr.Error.ErrorMessage != "" {
		return apiErr.Error.ErrorCode, apiErr.Error.ErrorMessage
	}

	message := strings.TrimSpace(string(payload))
	if message == "" {
		message = http.StatusText(statusCode)
	}
	return 0, message
}

func shouldFallbackToSingleLookup(err error) bool {
	var bulkErr *bulkLookupRequestError
	return errors.As(err, &bulkErr) && bulkErr.statusCode == http.StatusUnauthorized
}

// DnsLookup invokes the DNS resolver and returns a comma-separated list of DNS names.
func (t *IPUtilsStruct) DnsLookup(ip string) (string, error) {
	if ip == "" {
		return "", nil
	}
	r := net.Resolver{}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	names, err := r.LookupAddr(ctx, ip)
	if err != nil {
		return "", fmt.Errorf("dns lookup failed for IP %s: %w", ip, err)
	}
	if len(names) == 0 {
		return "", nil
	}
	return strings.Join(names, ", "), nil
}

// GetKnownDnsIPs returns a copy of the list of well-known public DNS IPs.
func (t *IPUtilsStruct) GetKnownDnsIPs() []string {
	return slices.Clone(wellKnownDNS)
}

// IsKnownDnsIP checks if the provided IP is in the list of well-known public DNS servers.
func (t *IPUtilsStruct) IsKnownDnsIP(ip string) bool {
	_, ok := wellKnownDNSSet[ip]
	return ok
}
