package routing

import (
	"compress/bzip2"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tjorvenhu/netpulse/backend/internal/notify/safedial"
)

// SourceRouteViews is the value of routing_events.source for events read
// from RouteViews archive files and the id of its external_sources row.
const SourceRouteViews = "routeviews"

// DefaultRouteViewsURL is the HTTPS archive of the RouteViews collectors.
const DefaultRouteViewsURL = "https://archive.routeviews.org"

// RouteViews scopes: which events of a file are processed.
const (
	RouteViewsScopeWatched = "watched" // events of watched prefixes only
	RouteViewsScopeAll     = "all"     // every event is also counted in routing_stats_1m
)

// routeViewsFilePeriod is the length of one UPDATES file. The archive
// documentation says the files "are rotated every 15 minutes".
const routeViewsFilePeriod = 15 * time.Minute

// routeViewsMaxListingBytes bounds one directory listing. A month of
// UPDATES files is about 3,000 lines of HTML, roughly 300 kB.
const routeViewsMaxListingBytes = 4 << 20

// routeViewsMaxAttempts is how often a file that cannot be downloaded is
// tried before it is skipped.
const routeViewsMaxAttempts = 3

var (
	errRouteViewsTooLarge = errors.New("routing: RouteViews file exceeds the size limit")
	routeViewsFileRe      = regexp.MustCompile(`href="(updates\.(\d{8})\.(\d{4})\.bz2)"`)
	routeViewsCollectorRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*)*$`)
	risCollectorRe        = regexp.MustCompile(`^rrc[0-9]+$`)
)

// validRouteViewsCollector reports whether a name can be used as a path
// element of the archive and does not collide with a RIS collector name.
func validRouteViewsCollector(c string) bool {
	return len(c) <= 63 && routeViewsCollectorRe.MatchString(c) && !risCollectorRe.MatchString(c)
}

// RouteViewsStatus describes the archive reader.
type RouteViewsStatus struct {
	// State is disabled, waiting (no poll yet), ok, degraded (the last poll
	// had errors) or failing (no file could be read for an hour).
	State           string
	Collectors      []string
	Scope           string
	LastPollAt      time.Time
	LastFile        string // collector/file of the newest file read
	LastFileAt      time.Time
	LastFileTime    time.Time // start of the period the newest file covers
	LastError       string
	LastErrorAt     time.Time
	Files           uint64 // files read completely
	FilesFailed     uint64 // files that could not be downloaded or ended early
	FilesSkipped    uint64 // files left out to catch up after a long pause
	Bytes           uint64 // compressed bytes downloaded
	Records         uint64
	Events          uint64 // events handed to the processor
	EventsDiscarded uint64 // events outside the watchlist with scope "watched"
	PeerStates      uint64
	Malformed       uint64 // records whose body could not be decoded
	Unsupported     uint64 // records of other MRT types
}

type routeViewsFile struct {
	collector string
	name      string    // updates.YYYYMMDD.HHMM.bz2
	month     string    // YYYY.MM
	start     time.Time // start of the covered period
}

func (f routeViewsFile) url(base string) string {
	return base + "/" + f.collector + "/bgpdata/" + f.month + "/UPDATES/" + f.name
}

// routeViews polls the archive and hands the events of each new UPDATES file
// to the processor. It never drops: when the processor is busy it waits.
type routeViews struct {
	base       string
	collectors []string
	scope      string
	interval   time.Duration
	settle     time.Duration
	maxFile    int64
	maxMRT     int64
	maxPerPoll int
	client     *http.Client
	userAgent  string
	log        *slog.Logger
	clock      Clock
	tempDir    string

	// owned by the poll goroutine
	last     map[string]string // collector -> newest file name handled
	attempts map[string]int    // collector/file -> failed downloads

	files, filesFailed, filesSkipped, bytes atomic.Uint64
	records, events, discarded, peerStates  atomic.Uint64
	malformed, unsupported                  atomic.Uint64

	mu           sync.Mutex
	lastPoll     time.Time
	lastPollErr  bool
	lastFile     string
	lastFileAt   time.Time
	lastFileTime time.Time
	lastError    string
	lastErrorAt  time.Time
}

func newRouteViews(opt Options, policy safedial.Policy, userAgent string, log *slog.Logger, clock Clock) *routeViews {
	return &routeViews{
		base: strings.TrimRight(opt.RouteViewsURL, "/"), collectors: opt.RouteViewsCollectors, scope: opt.RouteViewsScope,
		interval: opt.RouteViewsInterval, settle: opt.RouteViewsSettle, maxFile: opt.RouteViewsMaxFileBytes,
		maxMRT: opt.RouteViewsMaxMRTBytes, maxPerPoll: opt.RouteViewsMaxFilesPerPoll,
		client: &http.Client{
			Transport: policy.Transport(30 * time.Second),
			Timeout:   opt.RouteViewsTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("routing: too many redirects")
				}
				_, err := policy.CheckURL(req.URL.String())
				return err
			},
		},
		userAgent: userAgent, log: log, clock: clock,
		last: map[string]string{}, attempts: map[string]int{},
	}
}

// run polls until ctx ends. ingest hands one record to the processor and
// blocks while it is busy.
func (rv *routeViews) run(ctx context.Context, ingest func(context.Context, *MRTRecord) error) {
	for {
		rv.poll(ctx, ingest)
		select {
		case <-ctx.Done():
			return
		case <-time.After(rv.interval):
		}
	}
}

// poll reads every new file of every collector once.
func (rv *routeViews) poll(ctx context.Context, ingest func(context.Context, *MRTRecord) error) {
	failed := false
	for _, c := range rv.collectors {
		if ctx.Err() != nil {
			return
		}
		files, err := rv.pending(ctx, c)
		if err != nil {
			failed = true
			rv.noteError(fmt.Errorf("%s: %w", c, err))
			continue
		}
		for _, f := range files {
			if ctx.Err() != nil {
				return
			}
			if err := rv.readFile(ctx, f, ingest); err != nil {
				if ctx.Err() != nil {
					return
				}
				failed = true
				rv.noteError(fmt.Errorf("%s/%s: %w", f.collector, f.name, err))
			}
		}
	}
	rv.mu.Lock()
	rv.lastPoll, rv.lastPollErr = rv.clock.Now(), failed
	rv.mu.Unlock()
}

func (rv *routeViews) noteError(err error) {
	rv.log.Warn("routing: RouteViews archive", "error", err.Error())
	rv.mu.Lock()
	rv.lastError, rv.lastErrorAt = err.Error(), rv.clock.Now()
	rv.mu.Unlock()
}

// pending lists the complete files of a collector that were not read yet,
// oldest first. After a start only the newest file is read; after a long
// pause at most maxPerPoll files, the newest ones.
func (rv *routeViews) pending(ctx context.Context, collector string) ([]routeViewsFile, error) {
	now := rv.clock.Now().UTC()
	ready := now.Add(-routeViewsFilePeriod - rv.settle)
	months := []time.Time{ready}
	last := rv.last[collector]
	if last == "" || !strings.HasPrefix(last, "updates."+ready.Format("200601")) {
		// The newest complete file may be in the previous month, and so
		// may files we have not read yet.
		months = append([]time.Time{ready.AddDate(0, -1, 0)}, months...)
	}
	var all []routeViewsFile
	for _, m := range months {
		files, err := rv.list(ctx, collector, m.Format("2006.01"))
		if err != nil {
			var he *routeViewsHTTPError
			if errors.As(err, &he) && he.status == http.StatusNotFound && len(months) > 1 {
				continue // a month without data, e.g. a collector that started later
			}
			return nil, err
		}
		all = append(all, files...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].name < all[j].name })
	var out []routeViewsFile
	for _, f := range all {
		if f.start.After(ready) || f.name <= last {
			continue
		}
		out = append(out, f)
	}
	switch {
	case last == "" && len(out) > 1:
		out = out[len(out)-1:]
	case len(out) > rv.maxPerPoll:
		skipped := len(out) - rv.maxPerPoll
		rv.filesSkipped.Add(uint64(skipped))
		rv.log.Warn("routing: RouteViews files skipped to catch up", "collector", collector, "skipped", skipped)
		out = out[skipped:]
	}
	return out, nil
}

type routeViewsHTTPError struct {
	status int
	url    string
}

func (e *routeViewsHTTPError) Error() string {
	return fmt.Sprintf("GET %s: status %d", e.url, e.status)
}

func (rv *routeViews) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", rv.userAgent)
	req.Header.Set("Accept", "*/*")
	resp, err := rv.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		safedial.Drain(resp.Body, 1<<16)
		return nil, &routeViewsHTTPError{status: resp.StatusCode, url: url}
	}
	return resp, nil
}

// list reads the UPDATES directory of one month.
func (rv *routeViews) list(ctx context.Context, collector, month string) ([]routeViewsFile, error) {
	resp, err := rv.get(ctx, rv.base+"/"+collector+"/bgpdata/"+month+"/UPDATES/")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, routeViewsMaxListingBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read listing: %w", err)
	}
	if len(body) > routeViewsMaxListingBytes {
		return nil, fmt.Errorf("listing of %s %s is larger than %d bytes", collector, month, routeViewsMaxListingBytes)
	}
	return parseRouteViewsListing(body, collector, month), nil
}

// parseRouteViewsListing takes the file names out of an Apache directory
// listing. Names that do not belong to the month are ignored.
func parseRouteViewsListing(body []byte, collector, month string) []routeViewsFile {
	var out []routeViewsFile
	seen := map[string]bool{}
	for _, m := range routeViewsFileRe.FindAllSubmatch(body, -1) {
		name := string(m[1])
		t, err := time.Parse("20060102 1504", string(m[2])+" "+string(m[3]))
		if err != nil || t.Format("2006.01") != month || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, routeViewsFile{collector: collector, name: name, month: month, start: t.UTC()})
	}
	return out
}

// readFile downloads one file into a temporary file and streams its
// records to the processor.
func (rv *routeViews) readFile(ctx context.Context, f routeViewsFile, ingest func(context.Context, *MRTRecord) error) error {
	key := f.collector + "/" + f.name
	tmp, n, err := rv.download(ctx, f.url(rv.base))
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		rv.attempts[key]++
		if rv.attempts[key] >= routeViewsMaxAttempts || errors.Is(err, errRouteViewsTooLarge) {
			delete(rv.attempts, key)
			rv.advance(f)
			rv.filesFailed.Add(1)
			return fmt.Errorf("skipped: %w", err)
		}
		return err
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	delete(rv.attempts, key)
	rv.bytes.Add(uint64(n))
	// From here on events reach the processor: the file counts as handled
	// even if it ends early, because its first part cannot be taken back.
	rv.advance(f)
	err = rv.stream(ctx, f, tmp, ingest)
	if err != nil {
		if ctx.Err() == nil {
			rv.filesFailed.Add(1)
		}
		return err
	}
	rv.files.Add(1)
	rv.mu.Lock()
	rv.lastFile, rv.lastFileAt, rv.lastFileTime = key, rv.clock.Now(), f.start
	rv.mu.Unlock()
	return nil
}

func (rv *routeViews) advance(f routeViewsFile) {
	if f.name > rv.last[f.collector] {
		rv.last[f.collector] = f.name
	}
}

func (rv *routeViews) download(ctx context.Context, url string) (*os.File, int64, error) {
	resp, err := rv.get(ctx, url)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.ContentLength > rv.maxFile {
		return nil, 0, fmt.Errorf("%w: %d bytes announced, limit %d", errRouteViewsTooLarge, resp.ContentLength, rv.maxFile)
	}
	tmp, err := os.CreateTemp(rv.tempDir, "netpulse-routeviews-*.bz2")
	if err != nil {
		return nil, 0, err
	}
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, rv.maxFile+1))
	if err == nil && n > rv.maxFile {
		err = fmt.Errorf("%w: more than %d bytes", errRouteViewsTooLarge, rv.maxFile)
	}
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, 0, err
	}
	return tmp, n, nil
}

// stream decompresses and decodes one file. The decompressed size is
// capped, so a small file cannot expand without bound.
func (rv *routeViews) stream(ctx context.Context, f routeViewsFile, r io.Reader, ingest func(context.Context, *MRTRecord) error) error {
	mr := NewMRTReader(&capReader{r: bzip2.NewReader(r), left: rv.maxMRT}, f.collector, SourceRouteViews, DefaultMRTMaxRecordBytes)
	defer func() {
		rv.records.Add(mr.Stats.Records)
		rv.malformed.Add(mr.Stats.Malformed)
		rv.unsupported.Add(mr.Stats.Unsupported)
		if mr.Stats.Malformed > 0 {
			rv.log.Warn("routing: RouteViews records could not be decoded and were skipped", "file", f.collector+"/"+f.name,
				"malformed", mr.Stats.Malformed, "last_error", mr.Stats.LastMalforms)
		}
	}()
	for {
		rec, err := mr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(rec.Events) == 0 && rec.PeerState == nil {
			continue
		}
		if err := ingest(ctx, &rec); err != nil {
			return err
		}
	}
}

// capReader fails once more than left bytes would be read.
type capReader struct {
	r    io.Reader
	left int64
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		if n, err := c.r.Read(one[:]); n > 0 {
			return 0, fmt.Errorf("%w: decompressed data exceeds the limit", errRouteViewsTooLarge)
		} else if err != nil {
			return 0, err
		}
		return 0, nil
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

func (rv *routeViews) status(now time.Time) RouteViewsStatus {
	st := RouteViewsStatus{
		Collectors: append([]string(nil), rv.collectors...), Scope: rv.scope,
		Files: rv.files.Load(), FilesFailed: rv.filesFailed.Load(), FilesSkipped: rv.filesSkipped.Load(),
		Bytes: rv.bytes.Load(), Records: rv.records.Load(), Events: rv.events.Load(), EventsDiscarded: rv.discarded.Load(),
		PeerStates: rv.peerStates.Load(), Malformed: rv.malformed.Load(), Unsupported: rv.unsupported.Load(),
	}
	rv.mu.Lock()
	st.LastPollAt, st.LastFile, st.LastFileAt, st.LastFileTime = rv.lastPoll, rv.lastFile, rv.lastFileAt, rv.lastFileTime
	st.LastError, st.LastErrorAt = rv.lastError, rv.lastErrorAt
	pollErr := rv.lastPollErr
	rv.mu.Unlock()
	// A collector publishes a file every 15 minutes. An hour without one
	// is more than a slow archive.
	stale := 2*rv.interval + time.Hour
	switch {
	case st.LastPollAt.IsZero():
		st.State = "waiting"
	case st.LastFileAt.IsZero() && pollErr, !st.LastFileAt.IsZero() && now.Sub(st.LastFileAt) > stale:
		st.State = "failing"
	case pollErr:
		st.State = "degraded"
	default:
		st.State = "ok"
	}
	return st
}
