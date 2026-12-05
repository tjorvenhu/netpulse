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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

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
	base string
	// collectors is guarded by mu: the poll goroutine replaces it when
	// source answers with another list, status reads it.
	collectors []string
	source     CollectorSource // nil: collectors stays as configured at start
	scope      string
	interval   time.Duration
	settle     time.Duration
	maxFile    int64
	maxMRT     int64
	maxPerPoll int
	catchUp    int                 // backlog bound per collector, at least maxPerPoll
	positions  routeViewsPositions // nil: the position is kept in memory only
	client     *http.Client
	userAgent  string
	log        *slog.Logger
	clock      Clock
	tempDir    string

	// owned by the poll goroutine
	last     map[string]string // collector -> newest file name handled
	loaded   map[string]bool   // collector -> stored position loaded since run started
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

func newRouteViews(opt Options, policy safedial.Policy, positions routeViewsPositions, userAgent string, log *slog.Logger, clock Clock) *routeViews {
	return &routeViews{
		tempDir: opt.TempDir,
		base:    strings.TrimRight(opt.RouteViewsURL, "/"), collectors: opt.RouteViewsCollectors, scope: opt.RouteViewsScope,
		interval: opt.RouteViewsInterval, settle: opt.RouteViewsSettle, maxFile: opt.RouteViewsMaxFileBytes,
		maxMRT: opt.RouteViewsMaxMRTBytes, maxPerPoll: opt.RouteViewsMaxFilesPerPoll,
		catchUp: max(opt.RouteViewsCatchUpFiles, opt.RouteViewsMaxFilesPerPoll), positions: positions,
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
		last: map[string]string{}, loaded: map[string]bool{}, attempts: map[string]int{},
	}
}

// routeViewsBacklogPause is the wait between two polls while a collector
// still has files to catch up.
const routeViewsBacklogPause = time.Second

// run polls until ctx ends. ingest hands one record to the processor and
// blocks while it is busy. Every run loads the stored positions again, so a
// process that becomes leader a second time continues where the last leader
// stopped.
func (rv *routeViews) run(ctx context.Context, ingest func(context.Context, *MRTRecord) error) {
	clear(rv.loaded)
	for {
		wait := rv.interval
		if rv.poll(ctx, ingest) {
			wait = routeViewsBacklogPause
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// poll reads the new files of every collector, at most maxPerPoll each. It
// reports whether a collector has more files waiting.
func (rv *routeViews) poll(ctx context.Context, ingest func(context.Context, *MRTRecord) error) (more bool) {
	failed := false
	for _, c := range rv.currentCollectors(ctx) {
		if ctx.Err() != nil {
			return false
		}
		files, backlog, err := rv.pending(ctx, c)
		if err != nil {
			failed = true
			rv.noteError(fmt.Errorf("%s: %w", c, err))
			continue
		}
		more = more || backlog
		for _, f := range files {
			if ctx.Err() != nil {
				return
			}
			if err := rv.readFile(ctx, f, ingest); err != nil {
				if ctx.Err() != nil {
					return false
				}
				failed = true
				rv.noteError(fmt.Errorf("%s/%s: %w", f.collector, f.name, err))
			}
		}
	}
	rv.mu.Lock()
	rv.lastPoll, rv.lastPollErr = rv.clock.Now(), failed
	rv.mu.Unlock()
	return more && !failed
}

func (rv *routeViews) noteError(err error) {
	rv.log.Warn("routing: RouteViews archive", "error", err.Error())
	rv.mu.Lock()
	rv.lastError, rv.lastErrorAt = err.Error(), rv.clock.Now()
	rv.mu.Unlock()
}

// pending lists the complete files of a collector to read in this poll,
// oldest first (see selectRouteViewsFiles), and reports whether more are
// waiting. The first call after run started loads the stored position.
func (rv *routeViews) pending(ctx context.Context, collector string) ([]routeViewsFile, bool, error) {
	if rv.positions != nil && !rv.loaded[collector] {
		stored, err := rv.positions.load(ctx, collector)
		if err != nil {
			return nil, false, err
		}
		rv.loaded[collector] = true
		if stored > rv.last[collector] {
			rv.last[collector] = stored
		}
	}
	now := rv.clock.Now().UTC()
	ready := now.Add(-routeViewsFilePeriod - rv.settle)
	months := []time.Time{ready}
	last := rv.last[collector]
	if last == "" || !strings.HasPrefix(last, "updates."+ready.Format("200601")) {
		// The newest complete file may be in the previous month, and so
		// may files we have not read yet. Older months are not listed: a
		// gap that long is far beyond the catch-up bound anyway.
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
			return nil, false, err
		}
		all = append(all, files...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].name < all[j].name })
	var newer []routeViewsFile
	for _, f := range all {
		if f.start.After(ready) || f.name <= last {
			continue
		}
		newer = append(newer, f)
	}
	skipped, read, more := selectRouteViewsFiles(newer, last != "", rv.maxPerPoll, rv.catchUp)
	if len(skipped) > 0 {
		rv.filesSkipped.Add(uint64(len(skipped)))
		rv.log.Warn("routing: RouteViews files skipped, the backlog is longer than the catch-up bound", "collector", collector,
			"skipped", len(skipped), "from", skipped[0].name, "through", skipped[len(skipped)-1].name, "catch_up_files", rv.catchUp)
		rv.advance(ctx, skipped[len(skipped)-1])
	}
	return read, more, nil
}

// selectRouteViewsFiles decides what one poll does with the files that are
// newer than the position, sorted oldest first.
//
// Without a position (first start of a collector) only the newest file is
// read; the older ones are not missed data, they were never wanted. With a
// position the backlog is bounded by catchUp: older files beyond it are
// skipped and counted. Of the rest the oldest maxPerPoll are read now, and
// more reports that the next poll should follow soon.
func selectRouteViewsFiles(newer []routeViewsFile, hasPosition bool, maxPerPoll, catchUp int) (skipped, read []routeViewsFile, more bool) {
	if len(newer) == 0 {
		return nil, nil, false
	}
	if !hasPosition {
		return nil, newer[len(newer)-1:], false
	}
	maxPerPoll = max(maxPerPoll, 1)
	catchUp = max(catchUp, maxPerPoll)
	if len(newer) > catchUp {
		skipped, newer = newer[:len(newer)-catchUp], newer[len(newer)-catchUp:]
	}
	if len(newer) > maxPerPoll {
		return skipped, newer[:maxPerPoll], true
	}
	return skipped, newer, false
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
			rv.advance(ctx, f)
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
	rv.advance(ctx, f)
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

// advance moves the position of a collector forward and stores it. A
// failed write is logged; the position in memory still moves, and the next
// write stores the newer one.
func (rv *routeViews) advance(ctx context.Context, f routeViewsFile) {
	if f.name <= rv.last[f.collector] {
		return
	}
	rv.last[f.collector] = f.name
	if rv.positions == nil {
		return
	}
	if err := rv.positions.save(context.WithoutCancel(ctx), f, rv.clock.Now()); err != nil {
		rv.noteError(fmt.Errorf("%s: %w", f.collector, err))
	}
}

// routeViewsPositions stores the read position per collector.
type routeViewsPositions interface {
	// load returns the newest file handled for the collector, "" if none.
	load(ctx context.Context, collector string) (string, error)
	// save records f as handled. The stored position never moves back.
	save(ctx context.Context, f routeViewsFile, now time.Time) error
}

// pgRouteViewsPositions keeps the positions in routing_archive_positions.
type pgRouteViewsPositions struct {
	pool *pgxpool.Pool
}

func (p pgRouteViewsPositions) load(ctx context.Context, collector string) (string, error) {
	var name string
	err := p.pool.QueryRow(ctx, `SELECT last_file FROM routing_archive_positions WHERE source = $1 AND collector = $2`,
		SourceRouteViews, collector).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("routing: load RouteViews position: %w", err)
	}
	return name, nil
}

func (p pgRouteViewsPositions) save(ctx context.Context, f routeViewsFile, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := p.pool.Exec(ctx, `INSERT INTO routing_archive_positions AS p (source, collector, last_file, file_start, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (source, collector) DO UPDATE SET last_file = EXCLUDED.last_file, file_start = EXCLUDED.file_start,
			updated_at = EXCLUDED.updated_at
		WHERE p.last_file < EXCLUDED.last_file`,
		SourceRouteViews, f.collector, f.name, f.start.UTC(), now.UTC())
	if err != nil {
		return fmt.Errorf("routing: save RouteViews position: %w", err)
	}
	return nil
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
	if rv.tempDir != "" {
		if err := os.MkdirAll(rv.tempDir, 0o700); err != nil {
			return nil, 0, err
		}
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
		Scope: rv.scope,
		Files: rv.files.Load(), FilesFailed: rv.filesFailed.Load(), FilesSkipped: rv.filesSkipped.Load(),
		Bytes: rv.bytes.Load(), Records: rv.records.Load(), Events: rv.events.Load(), EventsDiscarded: rv.discarded.Load(),
		PeerStates: rv.peerStates.Load(), Malformed: rv.malformed.Load(), Unsupported: rv.unsupported.Load(),
	}
	rv.mu.Lock()
	st.Collectors = append([]string(nil), rv.collectors...)
	st.LastPollAt, st.LastFile, st.LastFileAt, st.LastFileTime = rv.lastPoll, rv.lastFile, rv.lastFileAt, rv.lastFileTime
	st.LastError, st.LastErrorAt = rv.lastError, rv.lastErrorAt
	pollErr := rv.lastPollErr
	rv.mu.Unlock()
	// A collector publishes a file every 15 minutes. An hour without one
	// is more than a slow archive.
	stale := 2*rv.interval + time.Hour
	switch {
	case len(st.Collectors) == 0:
		// Configured at run time (CollectorSource) and switched off there.
		st.State = "disabled"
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
