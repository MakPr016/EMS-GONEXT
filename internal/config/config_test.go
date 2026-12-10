package config

import (
	"strings"
	"testing"
	"time"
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

func TestParsePayments(t *testing.T) {
	p, err := parsePayments(env(map[string]string{"CASHFREE_MODE": "mock", "CASHFREE_CLIENT_SECRET": "0123456789abcdef"}))
	if err != nil || p.Hold != 20*time.Minute || p.HoldGrace != 5*time.Minute || p.MaxActiveHolds != 1 || p.GSTPercent != 0 || p.CashfreeAPIVersion != "2025-01-01" {
		t.Fatalf("defaults: %+v %v", p, err)
	}
	bad := []map[string]string{
		{},
		{"CASHFREE_MODE": "mock", "CASHFREE_CLIENT_SECRET": "0123456789abcdef", "APP_ENV": "production", "ORG_NAME": "X"},
		{"CASHFREE_MODE": "sandbox", "CASHFREE_CLIENT_ID": "id", "CASHFREE_CLIENT_SECRET": "s", "APP_ENV": "production", "ORG_NAME": "X"},
		{"CASHFREE_MODE": "production", "CASHFREE_CLIENT_ID": "id"},
		{"CASHFREE_MODE": "mock", "CASHFREE_CLIENT_SECRET": "0123456789abcdef", "HOLD_MINUTES": "15"},
		{"CASHFREE_MODE": "production", "CASHFREE_CLIENT_ID": "id", "CASHFREE_CLIENT_SECRET": "s", "APP_ENV": "production"}, // ORG_NAME
	}
	for i, m := range bad {
		if _, err := parsePayments(env(m)); err == nil {
			t.Errorf("case %d accepted: %v", i, m)
		}
	}
	p, err = parsePayments(env(map[string]string{"CASHFREE_MODE": "production", "CASHFREE_CLIENT_ID": "id", "CASHFREE_CLIENT_SECRET": "s",
		"APP_ENV": "production", "ORG_NAME": "Org"}))
	if err != nil || p.BaseURL() != "https://api.cashfree.com/pg" {
		t.Fatalf("production: %v", err)
	}
}

func TestTicketsConfig(t *testing.T) {
	get := func(m map[string]string) Getenv { return func(k string) string { return m[k] } }
	if _, err := parseTickets(get(map[string]string{})); err == nil {
		t.Fatal("missing TICKET_QR_SECRETS accepted")
	}
	if _, err := parseTickets(get(map[string]string{"TICKET_QR_SECRETS": "q1:short"})); err == nil {
		t.Fatal("short QR secret accepted")
	}
	c, err := parseTickets(get(map[string]string{"TICKET_QR_SECRETS": "q2:" + strings.Repeat("b", 32) + ",q1:" + strings.Repeat("a", 32)}))
	if err != nil || len(c.QRKeys) != 2 || c.QRKeys[0].ID != "q2" {
		t.Fatalf("parse: %+v %v", c, err)
	}
}
