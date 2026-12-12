package main

import (
	"context"
	"errors"
	"testing"

	"github.com/local/mtn-fibrex/api/internal/router"
)

type fakeCapabilitySource struct {
	identity        router.Identity
	identityErr     error
	capabilities    router.Capabilities
	capabilitiesErr error
}

func (f fakeCapabilitySource) Identity(context.Context) (router.Identity, error) {
	return f.identity, f.identityErr
}

func (f fakeCapabilitySource) Capabilities(context.Context) (router.Capabilities, error) {
	return f.capabilities, f.capabilitiesErr
}

type fakeCapabilityWriter struct {
	calls        int
	source       string
	identity     router.Identity
	capabilities router.Capabilities
}

func (f *fakeCapabilityWriter) UpsertRouterCapabilities(_ context.Context, source string, identity router.Identity, capabilities router.Capabilities) error {
	f.calls++
	f.source, f.identity, f.capabilities = source, identity, capabilities
	return nil
}

func TestRecordRouterCapabilitiesStoresIdentityAndCapabilities(t *testing.T) {
	source := fakeCapabilitySource{
		identity:     router.Identity{Manufacturer: "Huawei", Model: "TEST-MODEL"},
		capabilities: router.Capabilities{ConnectionCounters: true, DeviceBlocking: true},
	}
	writer := &fakeCapabilityWriter{}
	if err := recordRouterCapabilities(context.Background(), discardLogger(), writer, source, "huawei-web"); err != nil {
		t.Fatal(err)
	}
	if writer.calls != 1 || writer.source != "huawei-web" || writer.identity != source.identity || writer.capabilities != source.capabilities {
		t.Fatalf("writer = %+v", writer)
	}
}

func TestRecordRouterCapabilitiesStoresCapabilitiesWhenIdentityFails(t *testing.T) {
	source := fakeCapabilitySource{
		identityErr:  errors.New("login page unreachable"),
		capabilities: router.Capabilities{ConnectionCounters: true, ConnectedDevices: true},
	}
	writer := &fakeCapabilityWriter{}
	if err := recordRouterCapabilities(context.Background(), discardLogger(), writer, source, "huawei-web"); err != nil {
		t.Fatal(err)
	}
	if writer.calls != 1 || writer.identity != (router.Identity{}) || writer.capabilities != source.capabilities {
		t.Fatalf("writer = %+v", writer)
	}
}

func TestRecordRouterCapabilitiesSkipsWriteWhenCapabilitiesFail(t *testing.T) {
	source := fakeCapabilitySource{capabilitiesErr: errors.New("boom")}
	writer := &fakeCapabilityWriter{}
	if err := recordRouterCapabilities(context.Background(), discardLogger(), writer, source, "huawei-web"); err == nil {
		t.Fatal("want error")
	}
	if writer.calls != 0 {
		t.Fatalf("writer called %d times, want 0", writer.calls)
	}
}
