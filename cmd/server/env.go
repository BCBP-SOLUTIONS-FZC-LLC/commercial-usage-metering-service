package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// resolveAppEnv returns APP_ENV (or ENVIRONMENT), lower-cased; "dev" when unset.
func resolveAppEnv() string {
	for _, key := range []string{"APP_ENV", "ENVIRONMENT"} {
		if v := strings.ToLower(strings.TrimSpace(os.Getenv(key))); v != "" {
			return v
		}
	}
	return "dev"
}

// isDevLikeAppEnv reports whether appEnv is a developer environment.
func isDevLikeAppEnv(appEnv string) bool {
	switch appEnv {
	case "local", "dev", "test":
		return true
	}
	return false
}

// loggerEnv maps appEnv onto the value gincommon's logger understands: it
// treats only "dev"/"local" as development, so "test" would otherwise get
// production JSON logs.
func loggerEnv(appEnv string) string {
	if isDevLikeAppEnv(appEnv) {
		return "dev"
	}
	return appEnv
}

// requiredEnvMissing lists the required variables that are unset. The server
// exits before any network call when one is missing, which keeps the image
// smoke test dependency-free (run with no env, expect a non-zero exit).
//
// The api process needs the app pool (DATABASE_URL) and the system pool
// for the outbox runner (DATABASE_SYSTEM_URL) (LLD §12).
func requiredEnvMissing(getenv func(string) string) []string {
	var missing []string
	for _, key := range []string{"DATABASE_URL", "DATABASE_SYSTEM_URL"} {
		if strings.TrimSpace(getenv(key)) == "" {
			missing = append(missing, key)
		}
	}
	return missing
}

func validateRequiredEnv() {
	if missing := requiredEnvMissing(os.Getenv); len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "startup aborted: required env vars not set: %s\n", strings.Join(missing, ", "))
		os.Exit(1)
	}
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}
