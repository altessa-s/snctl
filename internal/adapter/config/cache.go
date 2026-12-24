// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package config

import (
	"fmt"
	"time"
)

// EnvCacheTTL overrides how long reads may trust the last listing.
const EnvCacheTTL = "SNCTL_CACHE_TTL"

// duration parses value as a non-negative duration and names key in the error when it is invalid.
func duration(key, value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%w: %s = %q: expected a nonnegative duration", ErrConfig, key, value)
	}

	return d, nil
}

// checkCache validates the budget and the TTL of c, naming key in any error.
func checkCache(key string, c fileCache) error {
	if _, err := parseBudget(key+".budget", c.Budget); err != nil {
		return err
	}

	if c.TTL != nil {
		_, err := duration(key+".ttl", *c.TTL)
		return err
	}

	return nil
}

// cacheSettings returns the listing TTL and the offline flag for profile. The profile's table overrides the global
// one, and SNCTL_CACHE_TTL overrides both. The TTL defaults to 0 and offline to false.
func cacheSettings(env map[string]string, f File, profile string) (time.Duration, bool, error) {
	ttl, offline := "0", false

	for _, c := range []fileCache{f.Cache, f.Profiles[profile].Cache} {
		if c.TTL != nil {
			ttl = *c.TTL
		}

		if c.Offline != nil {
			offline = *c.Offline
		}
	}

	key := "cache.ttl"
	if v := env[EnvCacheTTL]; v != "" {
		ttl, key = v, EnvCacheTTL
	}

	d, err := duration(key, ttl)

	return d, offline, err
}
