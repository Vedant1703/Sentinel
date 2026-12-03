package main

import (
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/Vedant1703/Sentinel/config"
)

// Regression: an empty REDIS_ADDR returned a typed nil *redis.Client. Stored
// in an interface that is not == nil, so the server crashed on its first
// Redis call. Assigning to the interface, as run does, catches it.
func TestNewRedisWithoutAddressIsNil(t *testing.T) {
	cfg := config.Defaults()
	cfg.RedisAddr = ""
	var client redis.UniversalClient
	client, err := newRedis(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if client != nil {
		t.Fatalf("got %#v, want a nil interface", client)
	}
}

func TestNewRedisURL(t *testing.T) {
	cfg := config.Defaults()
	cfg.RedisAddr = "redis://default:pw@example.com:6380/0"
	client, err := newRedis(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()

	cfg.RedisAddr = "redis://%zz"
	if _, err := newRedis(cfg); err == nil {
		t.Fatal("invalid URL accepted")
	}
}
