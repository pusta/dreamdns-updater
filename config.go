package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Config is loaded from a JSON file (see config.example.json).
type Config struct {
	// How often to check the public IP. Go duration string, e.g. "1h", "15m".
	Interval string `json:"interval"`
	// Address for the status web page, e.g. ":8080".
	Listen string `json:"listen"`
	// Where to persist change counts between restarts.
	StateFile string `json:"state_file"`
	// URLs that return the caller's public IPv4 address as plain text.
	IPSources []string `json:"ip_sources"`
	// Default DreamHost API key, used by any record that doesn't set its own.
	APIKey string `json:"api_key"`
	// DNS A records to keep pointed at the public IP.
	Records []RecordConfig `json:"records"`

	interval time.Duration
}

type RecordConfig struct {
	Domain string `json:"domain"` // zone, e.g. "example.com"
	Host   string `json:"host"`   // record name relative to the zone; "@" for the apex
	APIKey string `json:"api_key"`
}

// FQDN returns the full hostname, e.g. "home.example.com".
func (r RecordConfig) FQDN() string {
	if r.Host == "@" {
		return r.Domain
	}
	return r.Host + "." + r.Domain
}

var defaultIPSources = []string{
	"https://api.ipify.org",
	"https://ipv4.icanhazip.com",
	"https://checkip.amazonaws.com",
	"https://ifconfig.me/ip",
}

func LoadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Allow ${VAR} references so API keys can come from the environment.
	raw = []byte(os.ExpandEnv(string(raw)))

	var c Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	if c.Interval == "" {
		c.Interval = "1h"
	}
	if c.interval, err = time.ParseDuration(c.Interval); err != nil {
		return nil, fmt.Errorf("interval: %w", err)
	}
	if c.interval < time.Minute {
		return nil, errors.New("interval must be at least 1m")
	}
	if c.Listen == "" {
		c.Listen = ":8080"
	}
	if c.StateFile == "" {
		c.StateFile = "/data/state.json"
	}
	if len(c.IPSources) == 0 {
		c.IPSources = defaultIPSources
	}
	if len(c.Records) == 0 {
		return nil, errors.New("no records configured")
	}

	seen := map[string]bool{}
	for i := range c.Records {
		r := &c.Records[i]
		r.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Domain)), ".")
		r.Host = strings.ToLower(strings.TrimSpace(r.Host))
		if r.Host == "" {
			r.Host = "@"
		}
		// Accept a fully qualified host by mistake ("home.example.com").
		if r.Host == r.Domain {
			r.Host = "@"
		} else {
			r.Host = strings.TrimSuffix(r.Host, "."+r.Domain)
		}
		if r.APIKey == "" {
			r.APIKey = c.APIKey
		}
		if r.Domain == "" {
			return nil, fmt.Errorf("records[%d]: domain is required", i)
		}
		if r.APIKey == "" {
			return nil, fmt.Errorf("records[%d] (%s): no api_key set and no default api_key", i, r.FQDN())
		}
		if seen[r.FQDN()] {
			return nil, fmt.Errorf("records[%d]: %s is listed twice", i, r.FQDN())
		}
		seen[r.FQDN()] = true
	}
	return &c, nil
}
