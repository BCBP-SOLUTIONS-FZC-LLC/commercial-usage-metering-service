// Package envx reads configuration from the environment for the cmd/*
// composition roots (LLD §12). Standard library only.
package envx

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// AppEnv is APP_ENV (or ENVIRONMENT), lower-cased; "dev" when unset.
func AppEnv() string {
	for _, key := range []string{"APP_ENV", "ENVIRONMENT"} {
		if v := strings.ToLower(strings.TrimSpace(os.Getenv(key))); v != "" {
			return v
		}
	}
	return "dev"
}

// DevLike reports whether env is a developer environment.
func DevLike(env string) bool {
	switch env {
	case "local", "dev", "test":
		return true
	}
	return false
}

// LoggerEnv maps env onto what gincommon's logger treats as development.
func LoggerEnv(env string) string {
	if DevLike(env) {
		return "dev"
	}
	return env
}

// String returns key, trimmed, or def.
func String(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// Bool returns key parsed as a bool, or def when unset or invalid.
func Bool(key string, def bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

// Int returns key parsed as a positive int, or def.
func Int(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// Float returns key parsed as a positive number, or def.
func Float(key string, def float64) float64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			return f
		}
	}
	return def
}

// Duration returns key parsed as a positive duration, or def.
func Duration(key string, def time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return def
}

// StringMap reads key as a JSON object of strings (for example
// TASK_CLASS_MAP). Unset gives an empty map; malformed is an error.
func StringMap(key string) (map[string]string, error) {
	out := map[string]string{}
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(v), &out); err != nil {
		return nil, fmt.Errorf("%s must be a JSON object of strings: %w", key, err)
	}
	return out, nil
}

// Missing lists the keys that are unset or blank.
func Missing(keys ...string) []string {
	var out []string
	for _, k := range keys {
		if strings.TrimSpace(os.Getenv(k)) == "" {
			out = append(out, k)
		}
	}
	return out
}
