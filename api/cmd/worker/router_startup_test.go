package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/router"
)

type fakeHuaweiConnector struct {
	identityErr   error
	authErrs      []error
	identityCalls int
	authCalls     int
}

func (f *fakeHuaweiConnector) Identity(context.Context) (router.Identity, error) {
	f.identityCalls++
	return router.Identity{Manufacturer: "Huawei", Model: "test"}, f.identityErr
}

func (f *fakeHuaweiConnector) Authenticate(context.Context) error {
	f.authCalls++
	if len(f.authErrs) == 0 {
		return nil
	}
	err := f.authErrs[0]
	f.authErrs = f.authErrs[1:]
	return err
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestConnectHuaweiWithoutWaitFailsFast(t *testing.T) {
	connector := &fakeHuaweiConnector{identityErr: errors.New("unreachable")}
	err := connectHuawei(context.Background(), discardLogger(), connector, nil, false)
	if err == nil || connector.identityCalls != 1 {
		t.Fatalf("error=%v identity calls=%d, want an error after 1 call", err, connector.identityCalls)
	}
}

func TestConnectHuaweiWaitHonoursCancellation(t *testing.T) {
	connector := &fakeHuaweiConnector{identityErr: errors.New("unreachable")}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := connectHuawei(ctx, discardLogger(), connector, nil, true)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(started); elapsed >= routerStartupBackoffMin {
		t.Fatalf("wait was not interrupted by cancellation: %v", elapsed)
	}
	if connector.identityCalls != 1 {
		t.Fatalf("identity calls = %d, want 1", connector.identityCalls)
	}
}

func TestConnectHuaweiWaitsForLoginDeferral(t *testing.T) {
	deferred := &router.LoginDeferredError{RetryAt: time.Now().Add(time.Hour), Reason: "test"}
	connector := &fakeHuaweiConnector{authErrs: []error{deferred}}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := connectHuawei(ctx, discardLogger(), connector, nil, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if connector.authCalls != 1 {
		t.Fatalf("auth calls = %d, want 1 while the login is deferred", connector.authCalls)
	}
}

func TestConnectHuaweiSucceeds(t *testing.T) {
	connector := &fakeHuaweiConnector{}
	if err := connectHuawei(context.Background(), discardLogger(), connector, nil, true); err != nil {
		t.Fatal(err)
	}
	if connector.identityCalls != 1 || connector.authCalls != 1 {
		t.Fatalf("identity calls=%d auth calls=%d, want 1 and 1", connector.identityCalls, connector.authCalls)
	}
}
