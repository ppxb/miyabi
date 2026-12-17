package magnet

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

type stubSource struct {
	name    string
	magnets []domain.Magnet
	err     error
	delay   time.Duration
}

func (s *stubSource) Name() string { return s.name }

func (s *stubSource) Find(ctx context.Context, ref domain.MovieRef) ([]domain.Magnet, error) {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.magnets, s.err
}

func TestAggregatorDeduplicationAndMerging(t *testing.T) {
	hashCommon := "30291c52bb72d46affc1574ec01a4e16fc28a292"
	hashJavDBOnly := "1111111111111111111111111111111111111111"
	hashJavBusOnly := "2222222222222222222222222222222222222222"

	srcJavDB := &stubSource{name: "javdb", magnets: []domain.Magnet{
		{Hash: hashCommon, Name: "SSIS-001 Cleaned", Size: 2000, HD: true, CreatedAt: "2025-10-30", Sources: []string{"javdb"}, Tags: []string{domain.MagnetTagHD}},
		{Hash: hashJavDBOnly, Name: "SSIS-001 JavDB Only", Size: 1000, HasSubtitle: true, Sources: []string{"javdb"}, Tags: []string{domain.MagnetTagSubtitle}},
	}}
	srcJavBus := &stubSource{name: domain.MagnetSourceJavBus, magnets: []domain.Magnet{
		{Hash: hashCommon, Name: "SSIS-001 Raw", Size: 2500, HasSubtitle: true, CreatedAt: "2025-10-28", Sources: []string{domain.MagnetSourceJavBus}, Tags: []string{domain.MagnetTagSubtitle}},
		{Hash: hashJavBusOnly, Name: "SSIS-001 JavBus Only", Size: 5000, HD: true, Sources: []string{domain.MagnetSourceJavBus}, Tags: []string{domain.MagnetTagHD}},
	}}

	results, err := NewAggregator([]Source{srcJavBus, srcJavDB}, time.Second).Find(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 merged magnets, got %d", len(results))
	}

	common := results[0]
	if common.Hash != hashCommon {
		t.Fatalf("expected the merged magnet first, got %+v", common)
	}
	if common.Name != "SSIS-001 Raw" || common.Size != 2500 || !common.HasSubtitle || !common.HD || common.CreatedAt != "2025-10-28" {
		t.Errorf("merge rules violated: %+v", common)
	}
	if len(common.Sources) != 2 || common.Sources[0] != domain.MagnetSourceJavBus || common.Sources[1] != "javdb" {
		t.Errorf("expected sources [javbus javdb] regardless of source order, got %v", common.Sources)
	}
	if results[1].Hash != hashJavDBOnly || results[2].Hash != hashJavBusOnly {
		t.Errorf("expected subtitle before HD-only: %s, %s", results[1].Hash, results[2].Hash)
	}
}

func TestAggregatorSortsUncensoredAndCrackedFirst(t *testing.T) {
	source := &stubSource{name: domain.MagnetSourceJavBus, magnets: []domain.Magnet{
		{Hash: "1111111111111111111111111111111111111111", Name: "SSIS-001 4K", Size: 10000, Sources: []string{domain.MagnetSourceJavBus}},
		{Hash: "2222222222222222222222222222222222222222", Name: "SSIS-001 中文字幕", Size: 9000, HasSubtitle: true, Sources: []string{domain.MagnetSourceJavBus}},
		{Hash: "3333333333333333333333333333333333333333", Name: "SSIS-001-UC 4K", Size: 1000, Sources: []string{domain.MagnetSourceJavBus}},
		{Hash: "4444444444444444444444444444444444444444", Name: "SSIS-001.Leaked.720p", Size: 2000, Sources: []string{domain.MagnetSourceJavBus}},
	}}
	results, err := NewAggregator([]Source{source}, time.Second).Find(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 4 {
		t.Fatalf("magnets = %d, want 4", len(results))
	}
	if !IsUncensored(results[0]) || !IsUncensored(results[1]) || IsUncensored(results[2]) || IsUncensored(results[3]) {
		t.Fatalf("uncensored/cracked magnets are not first: %+v", results)
	}
	if !HasSubtitle(results[2]) || !IsHD(results[3]) {
		t.Fatalf("remaining priority changed: %+v", results)
	}
}

func TestAggregatorMarksInferredTags(t *testing.T) {
	src := &stubSource{name: domain.MagnetSourceJavBus, magnets: []domain.Magnet{
		{Hash: "3333333333333333333333333333333333333333", Name: "SSIS-001-C 4K", Sources: []string{domain.MagnetSourceJavBus}},
		{Hash: "4444444444444444444444444444444444444444", Name: "SSIS-001", HD: true, Tags: []string{domain.MagnetTagHD}, Sources: []string{domain.MagnetSourceJavBus}},
	}}
	results, err := NewAggregator([]Source{src}, time.Second).Find(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil {
		t.Fatal(err)
	}
	inferred, verified := results[0], results[1]
	if !inferred.Inferred || inferred.HasSubtitle || !HasSubtitle(inferred) || !IsHD(inferred) {
		t.Errorf("name-derived tags must be marked inferred without touching site flags: %+v", inferred)
	}
	if verified.Inferred {
		t.Errorf("site-labelled magnet must not be marked inferred: %+v", verified)
	}
}

func TestAggregatorPreparesMagnetsForPicker(t *testing.T) {
	const (
		verifiedHash   = "1111111111111111111111111111111111111111"
		inferredHash   = "2222222222222222222222222222222222222222"
		uncensoredHash = "3333333333333333333333333333333333333333"
	)
	source := &stubSource{name: "javdb", magnets: []domain.Magnet{
		{Hash: verifiedHash, Name: "SSIS-001", Size: 1000, HasSubtitle: true, HD: true,
			Tags: []string{domain.MagnetTagSubtitle, domain.MagnetTagHD}, Sources: []string{"javdb"}},
		{Hash: inferredHash, Name: "SSIS-001-C 4K", Size: 2000, Sources: []string{"javdb"}},
		{Hash: uncensoredHash, Name: "SSIS-001-UC 4K", Size: 3000, Sources: []string{"javdb"}},
	}}
	magnets, err := NewAggregator([]Source{source}, time.Second).Find(t.Context(), domain.MovieRef{Code: "movie-1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		prefs Preferences
		want  string
	}{
		{name: "verified flags outrank larger inferred magnets", prefs: DefaultPreferences(), want: verifiedHash},
		{
			name:  "inferred subtitle and 4K satisfy requirements",
			prefs: Preferences{Subtitle: PreferenceRequired, HD: PreferenceRequired, Uncensored: UncensoredExclude},
			want:  inferredHash,
		},
		{
			name:  "uncensored exclusion survives aggregation",
			prefs: Preferences{Subtitle: PreferenceAny, HD: PreferenceAny, Uncensored: UncensoredExclude},
			want:  inferredHash,
		},
		{
			name:  "uncensored requirement survives aggregation",
			prefs: Preferences{Subtitle: PreferenceAny, HD: PreferenceAny, Uncensored: UncensoredRequired},
			want:  uncensoredHash,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			best, found := NewPicker(test.prefs).Pick(magnets)
			if !found || best.Hash != test.want {
				t.Fatalf("pick = %+v, found = %v, want %s", best, found, test.want)
			}
		})
	}
}

func TestAggregatorSingleSourceFailure(t *testing.T) {
	ok := &stubSource{name: "javdb", magnets: []domain.Magnet{{Hash: "1111111111111111111111111111111111111111", Name: "Item 1", Sources: []string{"javdb"}}}}
	broken := &stubSource{name: domain.MagnetSourceJavBus, err: errors.New("network timeout")}
	results, err := NewAggregator([]Source{ok, broken}, time.Second).Find(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil || len(results) != 1 {
		t.Fatalf("one healthy source must succeed: %v, %d results", err, len(results))
	}
}

func TestAggregatorSingleSourceTimeout(t *testing.T) {
	fast := &stubSource{name: "javdb", magnets: []domain.Magnet{{Hash: "1111111111111111111111111111111111111111", Name: "Fast", Sources: []string{"javdb"}}}}
	slow := &stubSource{name: domain.MagnetSourceJavBus, delay: time.Second, magnets: []domain.Magnet{{Hash: "2222222222222222222222222222222222222222", Name: "Slow", Sources: []string{domain.MagnetSourceJavBus}}}}
	started := time.Now()
	results, err := NewAggregator([]Source{fast, slow}, 50*time.Millisecond).Find(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil {
		t.Fatalf("a timed-out source must not fail the query: %v", err)
	}
	if len(results) != 1 || results[0].Name != "Fast" {
		t.Fatalf("expected only the fast source's magnet, got %+v", results)
	}
	if time.Since(started) > 500*time.Millisecond {
		t.Fatalf("aggregator waited for the slow source past its timeout")
	}
}

func TestAggregatorAllSourcesFailed(t *testing.T) {
	sources := []Source{
		&stubSource{name: "javdb", err: errors.New("javdb down")},
		&stubSource{name: domain.MagnetSourceJavBus, err: errors.New("javbus blocked")},
	}
	_, err := NewAggregator(sources, time.Second).Find(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if !domain.IsKind(err, domain.KindUpstream) {
		t.Fatalf("expected KindUpstream when all sources fail, got %v", err)
	}
}

func TestAggregatorSkippedSourceDoesNotMaskFailure(t *testing.T) {
	sources := []Source{
		&stubSource{name: "javdb", err: errors.New("javdb down")},
		&stubSource{name: domain.MagnetSourceJavBus, err: ErrSkipped},
	}
	_, err := NewAggregator(sources, time.Second).Find(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if !domain.IsKind(err, domain.KindUpstream) {
		t.Fatalf("expected KindUpstream when the only active source fails, got %v", err)
	}
}

func TestAggregatorEmptyResultWithPartialFailureReportsPartial(t *testing.T) {
	sources := []Source{
		&stubSource{name: "javdb", err: errors.New("javdb down")},
		&stubSource{name: domain.MagnetSourceJavBus, magnets: nil},
	}
	results, partial, err := NewAggregator(sources, time.Second).FindDetailed(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil || len(results) != 0 || !partial {
		t.Fatalf("expected 0 results, partial=true, nil err; got results=%d partial=%v err=%v", len(results), partial, err)
	}
}

func TestAggregatorFindDetailedReportsPartialFailure(t *testing.T) {
	ok := &stubSource{name: "javdb", magnets: []domain.Magnet{{Hash: "1111111111111111111111111111111111111111", Name: "Item 1", Sources: []string{"javdb"}}}}
	broken := &stubSource{name: domain.MagnetSourceJavBus, err: errors.New("network timeout")}
	results, partial, err := NewAggregator([]Source{ok, broken}, time.Second).FindDetailed(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil || len(results) != 1 || !partial {
		t.Fatalf("expected 1 result with partial=true and err=nil, got results=%d partial=%v err=%v", len(results), partial, err)
	}
}

func TestAggregatorAllSourcesSkipped(t *testing.T) {
	sources := []Source{
		&stubSource{name: "javdb", err: ErrSkipped},
		&stubSource{name: domain.MagnetSourceJavBus, err: ErrSkipped},
	}
	results, err := NewAggregator(sources, time.Second).Find(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil || len(results) != 0 {
		t.Fatalf("expected 0 results and nil err when all skipped, got results=%d err=%v", len(results), err)
	}
}

func TestAggregatorBlockedWithoutSuccessfulSource(t *testing.T) {
	for _, other := range []error{domain.Blocked("challenge"), ErrSkipped, errors.New("down")} {
		sources := []Source{
			&stubSource{name: domain.MagnetSourceJavBus, err: domain.Blocked("challenge")},
			&stubSource{name: domain.MagnetSourceSukebei, err: other},
		}
		results, partial, err := NewAggregator(sources, time.Second).FindDetailed(t.Context(), domain.MovieRef{Code: "SSIS-001"})
		if len(results) != 0 || partial || !domain.IsKind(err, domain.KindUpstream) || !errors.Is(err, domain.ErrBlocked) {
			t.Errorf("blocked + %v: results=%d partial=%v err=%v", other, len(results), partial, err)
		}
	}
}

type countingSource struct {
	name  string
	calls int
	err   error
}

func (s *countingSource) Name() string { return s.name }

func (s *countingSource) Find(context.Context, domain.MovieRef) ([]domain.Magnet, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return []domain.Magnet{{Hash: "3333333333333333333333333333333333333333", Name: "ok", Sources: []string{s.name}}}, nil
}

// A source failing breakerThreshold times in a row is left out for
// breakerCooldown, then probed again; a success closes the breaker.
func TestAggregatorBreakerCoolsDownFailingSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		healthy := &countingSource{name: "javdb"}
		broken := &countingSource{name: domain.MagnetSourceJavBus, err: domain.Blocked("challenge")}
		agg := NewAggregator([]Source{healthy, broken}, time.Second)
		ref := domain.MovieRef{Code: "SSIS-001"}
		find := func() bool {
			t.Helper()
			magnets, partial, err := agg.FindDetailed(t.Context(), ref)
			if err != nil || len(magnets) != 1 {
				t.Fatalf("healthy source result: %d magnets, %v", len(magnets), err)
			}
			return partial
		}

		for range breakerThreshold {
			if !find() {
				t.Fatal("a blocked source must make the healthy result partial")
			}
		}
		if !find() || broken.calls != breakerThreshold {
			t.Fatalf("open breaker still queried the source: %d calls", broken.calls)
		}

		time.Sleep(breakerCooldown)
		broken.err = nil
		if find() || broken.calls != breakerThreshold+1 {
			t.Fatalf("cooldown did not probe the source again: %d calls", broken.calls)
		}
		broken.err = errors.New("connection refused")
		find()
		find()
		if find(); broken.calls != breakerThreshold+4 {
			t.Fatalf("a success did not reset the failure count: %d calls", broken.calls)
		}
	})
}

// When every source is cooling down the query fails as all-unavailable, and a
// caller cancelling its own request does not count against a source.
func TestAggregatorBreakerAllCoolingAndCallerCancel(t *testing.T) {
	broken := &countingSource{name: "javdb", err: errors.New("down")}
	agg := NewAggregator([]Source{broken}, time.Second)
	ref := domain.MovieRef{Code: "SSIS-001"}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for range breakerThreshold {
		_, _ = agg.Find(cancelled, ref)
	}
	if !agg.admit(0) {
		t.Fatal("caller cancellations opened the breaker")
	}

	for range breakerThreshold {
		_, _ = agg.Find(t.Context(), ref)
	}
	calls := broken.calls
	if _, err := agg.Find(t.Context(), ref); !domain.IsKind(err, domain.KindUpstream) || broken.calls != calls {
		t.Fatalf("all-cooling query: err = %v, calls %d -> %d", err, calls, broken.calls)
	}
}
