package routing

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// ErrVRPShrink is returned when a new VRP set is much smaller than the one
// in use. A validator that lost a trust anchor produces such a file, and
// using it would turn many "valid" routes into "not_found".
var ErrVRPShrink = errors.New("routing: VRP set shrank more than allowed")

// errVRPTooLarge is returned when the download exceeds the size limit.
var errVRPTooLarge = errors.New("routing: VRP download larger than the limit")

// VRPStats describes one parsed VRP file.
type VRPStats struct {
	Format    string // "json" or "csv"
	Entries   int    // well-formed entries read
	Skipped   int    // malformed entries
	Bytes     int64  // decompressed size
	Generated time.Time
}

type countingReader struct {
	r     io.Reader
	n     int64
	limit int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	if c.limit > 0 {
		// Read at most one byte beyond the limit, so that "exactly at the
		// limit" and "too large" can be told apart.
		remaining := c.limit - c.n + 1
		if remaining <= 0 {
			return 0, errVRPTooLarge
		}
		if int64(len(p)) > remaining {
			p = p[:remaining]
		}
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.limit > 0 && c.n > c.limit {
		return 0, errVRPTooLarge
	}
	return n, err
}

type wireVRP struct {
	ASN       json.RawMessage `json:"asn"`
	Prefix    string          `json:"prefix"`
	MaxLength *int            `json:"maxLength"`
}

type wireVRPMeta struct {
	Generated     int64  `json:"generated"`     // Routinator
	GeneratedTime string `json:"generatedTime"` // Routinator
	BuildTime     string `json:"buildtime"`     // rpki-client
}

// ParseVRPs reads a VRP export. Two formats are understood:
//
//   - JSON as written by Routinator ("json"), rpki-client ("-j") and the files
//     derived from them (Cloudflare rpki.json): an object with a "roas" array
//     of {asn, prefix, maxLength}. asn is "AS64496" or 64496. Other members
//     (aspas, routerKeys, bgpsec_keys) are skipped.
//   - CSV with the columns ASN, IP Prefix, Max Length (Routinator "csv",
//     rpki-client "-c", RIPE NCC roas.csv). A header line is skipped.
//
// The JSON is read as a stream, so memory use does not depend on the size of
// the file. maxBytes limits the decompressed size (0 means no limit).
func ParseVRPs(r io.Reader, maxBytes int64) (*VRPTable, VRPStats, error) {
	cr := &countingReader{r: r, limit: maxBytes}
	br := bufio.NewReaderSize(cr, 256<<10)
	var stats VRPStats
	var b vrpBuilder

	first, err := peekNonSpace(br)
	if err != nil {
		return nil, stats, fmt.Errorf("routing: VRP data is empty: %w", err)
	}
	if first == '{' {
		stats.Format = "json"
		err = parseVRPJSON(br, &b, &stats)
	} else {
		stats.Format = "csv"
		err = parseVRPCSV(br, &b, &stats)
	}
	stats.Bytes = cr.n
	if err != nil {
		return nil, stats, err
	}
	stats.Entries = b.Len()
	if stats.Entries == 0 {
		return nil, stats, errors.New("routing: VRP data holds no ROA payloads")
	}
	// More than 1 % malformed entries means the format is not what we think.
	if stats.Skipped*100 > stats.Entries {
		return nil, stats, fmt.Errorf("routing: %d of %d VRP entries are malformed", stats.Skipped, stats.Skipped+stats.Entries)
	}
	t := b.Build()
	t.Generated = stats.Generated
	return t, stats, nil
}

func peekNonSpace(br *bufio.Reader) (byte, error) {
	for {
		b, err := br.Peek(1)
		if err != nil {
			return 0, err
		}
		switch b[0] {
		case ' ', '\t', '\r', '\n', 0xEF, 0xBB, 0xBF:
			_, _ = br.Discard(1)
			continue
		}
		return b[0], nil
	}
}

func parseVRPJSON(r io.Reader, b *vrpBuilder, stats *VRPStats) error {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return fmt.Errorf("routing: VRP JSON does not start with an object: %w", orEOF(err))
	}
	sawROAs := false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("routing: VRP JSON: %w", err)
		}
		key, _ := keyTok.(string)
		switch key {
		case "metadata":
			var meta wireVRPMeta
			if err := dec.Decode(&meta); err != nil {
				return fmt.Errorf("routing: VRP JSON metadata: %w", err)
			}
			switch {
			case meta.Generated > 0:
				stats.Generated = time.Unix(meta.Generated, 0).UTC()
			case meta.GeneratedTime != "":
				stats.Generated, _ = time.Parse(time.RFC3339, meta.GeneratedTime)
			case meta.BuildTime != "":
				stats.Generated, _ = time.Parse(time.RFC3339, meta.BuildTime)
			}
		case "roas":
			if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
				return fmt.Errorf("routing: VRP JSON: \"roas\" is not an array: %w", orEOF(err))
			}
			sawROAs = true
			for dec.More() {
				var w wireVRP
				if err := dec.Decode(&w); err != nil {
					return fmt.Errorf("routing: VRP JSON entry %d: %w", b.Len()+stats.Skipped+1, err)
				}
				if !addWireVRP(b, string(bytes.Trim(w.ASN, `"`)), w.Prefix, w.MaxLength) {
					stats.Skipped++
				}
			}
			if _, err := dec.Token(); err != nil {
				return fmt.Errorf("routing: VRP JSON: %w", err)
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return fmt.Errorf("routing: VRP JSON member %q: %w", key, err)
			}
		}
	}
	if _, err := dec.Token(); err != nil {
		return fmt.Errorf("routing: VRP JSON is truncated: %w", err)
	}
	if !sawROAs {
		return errors.New("routing: VRP JSON has no \"roas\" member")
	}
	return nil
}

func orEOF(err error) error {
	if err == nil {
		return errors.New("unexpected token")
	}
	return err
}

func parseVRPCSV(r io.Reader, b *vrpBuilder, stats *VRPStats) error {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true
	cr.LazyQuotes = true
	line := 0
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("routing: VRP CSV: %w", err)
		}
		line++
		if len(rec) < 3 {
			stats.Skipped++
			continue
		}
		if line == 1 && !strings.ContainsAny(rec[1], "./:") {
			continue // header
		}
		var maxLen *int
		if n, err := strconv.Atoi(strings.TrimSpace(rec[2])); err == nil {
			maxLen = &n
		}
		if !addWireVRP(b, strings.TrimSpace(rec[0]), strings.TrimSpace(rec[1]), maxLen) {
			if line == 1 {
				continue // header with unusual column names
			}
			stats.Skipped++
		}
	}
}

func addWireVRP(b *vrpBuilder, asn, prefix string, maxLength *int) bool {
	asn = strings.TrimPrefix(strings.ToUpper(asn), "AS")
	n, err := strconv.ParseUint(asn, 10, 32)
	if err != nil {
		return false
	}
	p, err := netip.ParsePrefix(prefix)
	if err != nil {
		return false
	}
	ml := p.Bits()
	if maxLength != nil {
		ml = *maxLength
	}
	return b.Add(p.Masked(), ml, uint32(n)) == nil
}

// vrpSource fetches the VRP export from a URL or a local file.
type vrpSource struct {
	url       string
	client    *http.Client
	userAgent string
	maxBytes  int64
	minVRPs   int
	maxShrink float64

	// Validators of the last successful download.
	etag         string
	lastModified string
}

// vrpLoad is the result of one fetch.
type vrpLoad struct {
	Table       *VRPTable // nil if NotModified
	NotModified bool
	Stats       VRPStats
	// DataTime is when the data was produced: the validator's own timestamp,
	// else Last-Modified or the file time, else the time of the fetch.
	DataTime time.Time
}

// Fetch downloads and validates the VRP set. previous is the number of VRPs
// currently in use (0 if none); a new set that is smaller by more than
// maxShrink is rejected with ErrVRPShrink unless force is set.
func (s *vrpSource) Fetch(ctx context.Context, now time.Time, previous int, force bool) (vrpLoad, error) {
	u, err := url.Parse(s.url)
	if err != nil {
		return vrpLoad{}, fmt.Errorf("routing: VRP URL: %w", err)
	}
	var (
		body     io.ReadCloser
		modified time.Time
		etag     string
		lastMod  string
	)
	switch u.Scheme {
	case "file":
		path := u.Path
		if u.Host != "" && u.Host != "localhost" {
			path = u.Host + path // file://C:/x
		}
		if len(path) >= 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:] // file:///C:/x on Windows
		}
		f, err := os.Open(path)
		if err != nil {
			return vrpLoad{}, fmt.Errorf("routing: open VRP file: %w", err)
		}
		if st, err := f.Stat(); err == nil {
			modified = st.ModTime().UTC()
		}
		body = f
	case "http", "https":
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
		if err != nil {
			return vrpLoad{}, fmt.Errorf("routing: VRP request: %w", err)
		}
		req.Header.Set("User-Agent", s.userAgent)
		req.Header.Set("Accept", "application/json, text/csv;q=0.5")
		if previous > 0 && !force {
			if s.etag != "" {
				req.Header.Set("If-None-Match", s.etag)
			}
			if s.lastModified != "" {
				req.Header.Set("If-Modified-Since", s.lastModified)
			}
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return vrpLoad{}, fmt.Errorf("routing: fetch VRPs: %w", err)
		}
		if resp.StatusCode == http.StatusNotModified {
			resp.Body.Close()
			return vrpLoad{NotModified: true}, nil
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return vrpLoad{}, fmt.Errorf("routing: fetch VRPs: HTTP %d", resp.StatusCode)
		}
		etag = resp.Header.Get("ETag")
		lastMod = resp.Header.Get("Last-Modified")
		if t, err := http.ParseTime(lastMod); err == nil {
			modified = t.UTC()
		}
		body = resp.Body
	default:
		return vrpLoad{}, fmt.Errorf("routing: VRP URL scheme %q is not supported", u.Scheme)
	}
	defer body.Close()

	table, stats, err := ParseVRPs(body, s.maxBytes)
	if err != nil {
		return vrpLoad{Stats: stats}, err
	}
	if table.Len() < s.minVRPs {
		return vrpLoad{Stats: stats}, fmt.Errorf("routing: VRP set has %d entries, fewer than the required minimum of %d", table.Len(), s.minVRPs)
	}
	if previous > 0 && !force && float64(table.Len()) < float64(previous)*(1-s.maxShrink) {
		return vrpLoad{Stats: stats}, fmt.Errorf("%w: %d entries, %d in use", ErrVRPShrink, table.Len(), previous)
	}
	s.etag, s.lastModified = etag, lastMod

	dataTime := stats.Generated
	if dataTime.IsZero() {
		dataTime = modified
	}
	if dataTime.IsZero() || dataTime.After(now) {
		dataTime = now
	}
	return vrpLoad{Table: table, Stats: stats, DataTime: dataTime}, nil
}

// rpkiData is the VRP set in use together with its provenance.
type rpkiData struct {
	table    *VRPTable
	dataTime time.Time // when the validator produced it
	loadedAt time.Time
}

// validate returns the validation result, or RPKIUnknown if there is no data
// or the data is older than maxAge.
func (d *rpkiData) validate(now time.Time, maxAge time.Duration, prefix netip.Prefix, origin uint32) Validation {
	if d == nil || d.table == nil || now.Sub(d.dataTime) > maxAge {
		return Validation{Status: RPKIUnknown}
	}
	return d.table.Validate(prefix, origin)
}
