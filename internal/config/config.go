// Package config reads the server's settings from environment variables.
package config

import (
	"fmt"
	"net"
	"strconv"
)

// Config is the server's runtime configuration.
type Config struct {
	Listen        string
	DataDir       string
	AdminUsername string
	AdminPassword string
	MaxPeersPerAB int
}

// Load reads RDAPI_* variables through getenv, applying defaults.
func Load(getenv func(string) string) (Config, error) {
	get := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}
	c := Config{
		Listen:        get("RDAPI_LISTEN", ":21114"),
		DataDir:       get("RDAPI_DATA_DIR", "/data"),
		AdminUsername: get("RDAPI_ADMIN_USERNAME", "admin"),
		AdminPassword: getenv("RDAPI_ADMIN_PASSWORD"),
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return Config{}, fmt.Errorf("RDAPI_LISTEN %q is not host:port: %w", c.Listen, err)
	}
	n, err := strconv.Atoi(get("RDAPI_MAX_PEERS_PER_AB", "0"))
	if err != nil || n < 0 {
		return Config{}, fmt.Errorf("RDAPI_MAX_PEERS_PER_AB must be a non-negative integer")
	}
	c.MaxPeersPerAB = n
	return c, nil
}
