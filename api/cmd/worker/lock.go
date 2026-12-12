package main

import "hash/fnv"

// workerLockNamespace prefixes the source in the advisory-lock key so the key cannot
// collide with locks other code derives from the bare source string.
const workerLockNamespace = "fibrex-ingestion-worker:"

// workerLockKey returns the Postgres advisory-lock key for the ingestion worker of a
// source. Workers for different sources get different keys and can share a database;
// a second worker for the same source gets the same key and is refused (BUG-13).
func workerLockKey(source string) int64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(workerLockNamespace + source))
	return int64(hash.Sum64())
}
