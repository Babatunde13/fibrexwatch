package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeSourceLookup struct {
	source string
	err    error
	calls  int
}

func (f *fakeSourceLookup) lookup(context.Context) (string, error) {
	f.calls++
	return f.source, f.err
}

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func newTestResolver(lookup *fakeSourceLookup, clock *fakeClock) *SourceResolver {
	return newSourceResolver(lookup.lookup, "configured", 30*time.Second, clock.Now)
}

func TestSourceResolverPrefersDatabaseSource(t *testing.T) {
	lookup := &fakeSourceLookup{source: "huawei-web"}
	resolver := newTestResolver(lookup, &fakeClock{now: time.Unix(0, 0)})
	source, err := resolver.Source(context.Background())
	if err != nil || source != "huawei-web" {
		t.Fatalf("Source() = %q, %v; want huawei-web", source, err)
	}
}

func TestSourceResolverFallsBackWhenNoData(t *testing.T) {
	lookup := &fakeSourceLookup{}
	resolver := newTestResolver(lookup, &fakeClock{now: time.Unix(0, 0)})
	source, err := resolver.Source(context.Background())
	if err != nil || source != "configured" {
		t.Fatalf("Source() = %q, %v; want configured", source, err)
	}
}

func TestSourceResolverCachesUntilTTLExpires(t *testing.T) {
	lookup := &fakeSourceLookup{source: "simulated"}
	clock := &fakeClock{now: time.Unix(0, 0)}
	resolver := newTestResolver(lookup, clock)
	ctx := context.Background()

	resolver.Source(ctx) //nolint:errcheck
	lookup.source = "huawei-web"
	clock.now = clock.now.Add(29 * time.Second)
	if source, _ := resolver.Source(ctx); source != "simulated" || lookup.calls != 1 {
		t.Fatalf("within TTL: source=%q calls=%d; want cached simulated, 1 call", source, lookup.calls)
	}

	clock.now = clock.now.Add(2 * time.Second)
	if source, _ := resolver.Source(ctx); source != "huawei-web" || lookup.calls != 2 {
		t.Fatalf("after TTL: source=%q calls=%d; want huawei-web, 2 calls", source, lookup.calls)
	}
}

func TestSourceResolverKeepsLastSourceOnError(t *testing.T) {
	lookup := &fakeSourceLookup{source: "huawei-web"}
	clock := &fakeClock{now: time.Unix(0, 0)}
	resolver := newTestResolver(lookup, clock)
	ctx := context.Background()
	resolver.Source(ctx) //nolint:errcheck

	lookup.err = errors.New("database unavailable")
	clock.now = clock.now.Add(time.Minute)
	source, err := resolver.Source(ctx)
	if err == nil || source != "huawei-web" {
		t.Fatalf("Source() = %q, %v; want last source with error", source, err)
	}

	// The failure is not cached: the next call asks the database again.
	lookup.err = nil
	lookup.source = "simulated"
	if source, err := resolver.Source(ctx); err != nil || source != "simulated" {
		t.Fatalf("after recovery: Source() = %q, %v; want simulated", source, err)
	}
}

func TestSourceResolverUsesFallbackOnFirstError(t *testing.T) {
	lookup := &fakeSourceLookup{err: errors.New("database unavailable")}
	resolver := newTestResolver(lookup, &fakeClock{now: time.Unix(0, 0)})
	source, err := resolver.Source(context.Background())
	if err == nil || source != "configured" {
		t.Fatalf("Source() = %q, %v; want fallback with error", source, err)
	}
}
