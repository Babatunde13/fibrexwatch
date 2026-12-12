package main

import "testing"

func TestWorkerLockKeyIsStablePerSource(t *testing.T) {
	if workerLockKey("huawei-web") != workerLockKey("huawei-web") {
		t.Fatal("same source must map to the same lock key")
	}
}

func TestWorkerLockKeyDiffersBetweenSources(t *testing.T) {
	sources := []string{"huawei-web", "simulated", "openwrt", ""}
	seen := map[int64]string{}
	for _, source := range sources {
		key := workerLockKey(source)
		if previous, ok := seen[key]; ok {
			t.Fatalf("sources %q and %q share lock key %d", previous, source, key)
		}
		seen[key] = source
	}
}
