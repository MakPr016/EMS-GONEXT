package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) Getenv { return func(k string) string { return m[k] } }

func validEnv() map[string]string {
	return map[string]string{
		"APP_ENV":           "development",
		"APP_URL":           "http://localhost:3000",
		"MONGODB_URI":       "mongodb://localhost:27027",
		"MONGODB_DB":        "gonext",
		"CRON_SECRET":       strings.Repeat("c", 32),
		"REVALIDATE_SECRET": strings.Repeat("r", 32),
	}
}

func TestParseCoreValid(t *testing.T) {
	c, err := parseCore(env(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if c.AppOrigin != "http://localhost:3000" || c.MongoMaxPool != 50 {
		t.Fatalf("unexpected: %+v", c)
	}
}

func TestParseCoreFailsFast(t *testing.T) {
	m := validEnv()
	delete(m, "MONGODB_URI")
	m["CRON_SECRET"] = "short"
	m["APP_ENV"] = "staging"
	_, err := parseCore(env(m))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"MONGODB_URI is required", "CRON_SECRET must be at least 32", "APP_ENV must be"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestProductionRequiresHTTPS(t *testing.T) {
	m := validEnv()
	m["APP_ENV"] = "production"
	if _, err := parseCore(env(m)); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("expected https error, got %v", err)
	}
}

func TestParseCIDRs(t *testing.T) {
	p, err := ParseCIDRs("10.0.0.0/8, 192.168.1.7 ,::1")
	if err != nil || len(p) != 3 || p[1].Bits() != 32 {
		t.Fatalf("got %v %v", p, err)
	}
	if _, err := ParseCIDRs("nope"); err == nil {
		t.Fatal("expected error")
	}
}
