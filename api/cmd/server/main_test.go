package main

import (
	"context"
	"net"
	"os"
	"testing"

	"github.com/redis/go-redis/v9"
)

func TestRedisOptionsFailBeforeWriteTimeout(t *testing.T) {
	options, err := redisOptions("redis://localhost:6379/0")
	if err != nil {
		t.Fatal(err)
	}
	dials := 0
	options.Dialer = func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, os.ErrDeadlineExceeded
	}
	client := redis.NewClient(options)
	defer client.Close()
	if err := client.Ping(context.Background()).Err(); err == nil {
		t.Fatal("expected an error from an unreachable Redis")
	}
	// One attempt plus at most one retry, each of which may last DialTimeout.
	if worst := options.DialTimeout * 2; dials > 2 || worst >= writeTimeout {
		t.Fatalf("got %d dials of up to %s each, want at most 2 within %s", dials, options.DialTimeout, writeTimeout)
	}
}
