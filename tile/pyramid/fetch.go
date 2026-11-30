package pyramid

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sync"
	"time"

	"nimbleterminal.dev/ntmaps/tile"
)

// Gentle defaults: two requests at a time and two a second is slower than
// any tile server notices.
const (
	DefaultConcurrency = 2
	DefaultRate        = 2.0
	DefaultRetries     = 4
	DefaultBackoff     = 500 * time.Millisecond
	maxBackoff         = 30 * time.Second
)

// Source is a tile source and what the caller says about it. The text
// fields are carried into the provenance file as given; nothing here
// reads or judges them.
type Source struct {
	// Tiles supplies the tiles. Its Info().Name keys the disk cache.
	Tiles tile.DataSource `json:"-"`

	Name        string `json:"name"`
	Address     string `json:"address,omitempty"`
	Layer       string `json:"layer,omitempty"`
	Date        string `json:"date,omitempty"`
	Attribution string `json:"attribution,omitempty"`
	Terms       string `json:"terms,omitempty"`
}

// Fetch tunes how tiles are asked for. The zero value is gentle.
type Fetch struct {
	// Concurrency is the number of tiles in flight. Zero means 2.
	Concurrency int
	// Rate is the most requests a second sent to a remote source. Zero
	// means 2; negative means no limit. Tiles already in the disk cache,
	// and sources that are local files, do not count against it.
	Rate float64
	// Retries is how many more times a failed request is tried. Zero
	// means 4; negative means none. A tile the source says it does not
	// have is never retried.
	Retries int
	// Backoff is the wait before the first retry; it doubles each time.
	// Zero means half a second.
	Backoff time.Duration
	// Loader fetches through its disk cache, which is what makes a run
	// resumable. Nil means a Loader over CacheDir with no size cap.
	Loader *tile.Loader
	// CacheDir is the disk cache used when Loader is nil. Empty means no
	// cache: an interrupted run starts over.
	CacheDir string
}

type limiter struct {
	mu    sync.Mutex
	every time.Duration
	next  time.Time
}

func (l *limiter) wait(ctx context.Context) error {
	if l == nil || l.every <= 0 {
		return ctx.Err()
	}
	l.mu.Lock()
	now := time.Now()
	at := l.next
	if at.Before(now) {
		at = now
	}
	l.next = at.Add(l.every)
	l.mu.Unlock()
	return sleep(ctx, at.Sub(now))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type fetcher struct {
	sources []Source
	loader  *tile.Loader
	limit   *limiter
	retries int
	backoff time.Duration
	conc    int
}

func newFetcher(sources []Source, o Fetch) (*fetcher, error) {
	seen := map[string]bool{}
	for i, s := range sources {
		if s.Tiles == nil || !tile.Fetchable(s.Tiles) {
			return nil, fmt.Errorf("pyramid: source %d (%q) has no tiles", i, s.Name)
		}
		if s.Name == "" {
			return nil, fmt.Errorf("pyramid: source %d has no name", i)
		}
		// The cache is keyed by the tile source's own name, so two
		// sources sharing one would read each other's tiles.
		for _, key := range []string{"name:" + s.Name, "cache:" + s.Tiles.Info().Name} {
			if seen[key] {
				return nil, fmt.Errorf("pyramid: two sources share the %s", key)
			}
			seen[key] = true
		}
	}
	f := &fetcher{sources: sources, loader: o.Loader, retries: o.Retries, backoff: o.Backoff, conc: o.Concurrency}
	if f.conc <= 0 {
		f.conc = DefaultConcurrency
	}
	if f.loader == nil {
		f.loader = tile.NewLoader(tile.Options{Dir: o.CacheDir, DiskCap: -1, MemoryCap: -1, Concurrency: f.conc})
	}
	switch {
	case f.retries == 0:
		f.retries = DefaultRetries
	case f.retries < 0:
		f.retries = 0
	}
	if f.backoff <= 0 {
		f.backoff = DefaultBackoff
	}
	rate := o.Rate
	if rate == 0 {
		rate = DefaultRate
	}
	if rate > 0 {
		f.limit = &limiter{every: time.Duration(float64(time.Second) / rate)}
	}
	return f, nil
}

func local(s tile.Source) bool {
	p, ok := s.(tile.DiskCachePolicy)
	return ok && !p.DiskCacheable()
}

func retryable(err error) bool {
	if errors.Is(err, tile.ErrNotFound) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var he *tile.HTTPError
	if errors.As(err, &he) {
		return he.StatusCode >= 500 || he.StatusCode == 429 || he.StatusCode == 408
	}
	var ue *url.Error
	var ne net.Error
	return errors.As(err, &ue) || errors.As(err, &ne)
}

func (f *fetcher) from(ctx context.Context, s Source, id tile.ID) ([]byte, error) {
	remote := !local(s.Tiles)
	if remote {
		if data, ok := f.loader.CachedData(s.Tiles, id); ok {
			return data, nil
		}
	}
	for attempt := 0; ; attempt++ {
		if remote {
			if err := f.limit.wait(ctx); err != nil {
				return nil, err
			}
		}
		data, err := f.loader.FetchData(ctx, s.Tiles, id)
		if err == nil {
			return data, nil
		}
		if attempt >= f.retries || !retryable(err) || ctx.Err() != nil {
			return nil, err
		}
		wait := maxBackoff
		if attempt < 16 {
			wait = min(maxBackoff, f.backoff<<uint(attempt))
		}
		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// errMissing marks a tile that every declared source said it does not
// have, as opposed to one a source failed to deliver.
type errMissing struct{ err error }

func (e errMissing) Error() string { return e.err.Error() }
func (e errMissing) Unwrap() error { return e.err }

// get returns a tile and the index of the source that supplied it. Only
// declared sources are tried, in order; when none has the tile the error
// names it and every source's reason.
func (f *fetcher) get(ctx context.Context, id tile.ID) ([]byte, int, error) {
	var errs []error
	missing := true
	for i, s := range f.sources {
		data, err := f.from(ctx, s, id)
		if err == nil {
			return data, i, nil
		}
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		missing = missing && errors.Is(err, tile.ErrNotFound)
		errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
	}
	err := fmt.Errorf("pyramid: tile %d/%d/%d: %w", id.Z, id.X, id.Y, errors.Join(errs...))
	if missing {
		return nil, 0, errMissing{err}
	}
	return nil, 0, err
}

type fetched struct {
	data   []byte
	source int
	// from is the ancestor an overzoomed tile was enlarged from; skipped
	// marks a planned tile left out of the archive.
	from    *tile.ID
	skipped bool
}

// all fetches every id with f.conc workers, stopping at the first failure.
// each, when not nil, turns a tile's bytes into what is kept. missing,
// when not nil, is asked what to do about a tile no source has.
func (f *fetcher) all(ctx context.Context, ids []tile.ID, each func(tile.ID, []byte) ([]byte, error), missing func(context.Context, tile.ID, error) (fetched, error), progress func(done, total int)) (map[tile.ID]fetched, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
		out      = make(map[tile.ID]fetched, len(ids))
		jobs     = make(chan tile.ID)
	)
	fail := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}
	for range min(f.conc, max(1, len(ids))) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				var got fetched
				data, src, err := f.get(ctx, id)
				var gone errMissing
				switch {
				case err == nil:
					got = fetched{data: data, source: src}
					if each != nil {
						if got.data, err = each(id, data); err != nil {
							err = fmt.Errorf("pyramid: tile %d/%d/%d: %w", id.Z, id.X, id.Y, err)
						}
					}
				case missing != nil && errors.As(err, &gone):
					got, err = missing(ctx, id, err)
				}
				if err != nil {
					fail(err)
					continue
				}
				mu.Lock()
				out[id] = got
				done := len(out)
				if progress != nil {
					progress(done, len(ids))
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, id := range ids {
		select {
		case jobs <- id:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
