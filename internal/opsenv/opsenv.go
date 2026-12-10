// Package opsenv reads ops-only environment variables for the CLIs in cmd/. The application
// never imports this package and never requires these variables.
package opsenv

import (
	"fmt"
	"os"
	"strings"
)

// Require returns the named variables or an error listing every missing one.
func Require(keys ...string) (map[string]string, error) {
	out := map[string]string{}
	var missing []string
	for _, k := range keys {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			missing = append(missing, k)
		}
		out[k] = v
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required ops environment: %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// Get returns an optional variable or def.
func Get(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// AppDBName is the application database name for ops tools (MONGODB_DB, default "gonext").
func AppDBName() string { return Get("MONGODB_DB", "gonext") }

// APPEnvProduction reports whether APP_ENV=production.
func APPEnvProduction() bool { return Get("APP_ENV", "development") == "production" }
