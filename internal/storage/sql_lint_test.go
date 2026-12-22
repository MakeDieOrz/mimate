package storage

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoUntypedParamIntervalArithmetic prevents PostgreSQL SQLSTATE 42883
// ("operator does not exist: timestamp with time zone >= interval") caused by
// pgx inferring untyped $N parameters as interval inside `$N - INTERVAL '...'`.
func TestNoUntypedParamIntervalArithmetic(t *testing.T) {
	badRE := regexp.MustCompile(`\$\d+\s*[-+]\s*INTERVAL`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob storage files: %v", err)
	}
	for _, f := range files {
		if f == "sql_lint_test.go" {
			continue
		}
		raw, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		if loc := badRE.Find(raw); loc != nil {
			t.Fatalf("%s contains untyped parameter interval arithmetic %q; compute bounds in Go instead", f, string(loc))
		}
	}
}

// TestAccountCredentialsCheckConstraintCoversAllFields ensures every encrypted
// vault.account_credentials field written by repo.go is allowed by the latest
// SQL CHECK constraint migration (prevents SQLSTATE 23514).
func TestAccountCredentialsCheckConstraintCoversAllFields(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", "0007_v14_cred_profile.sql"))
	if err != nil {
		t.Fatalf("read 0007 migration: %v", err)
	}
	sqlText := string(raw)
	for _, field := range []string{
		"pass_token",
		"service_token",
		"xiaomi_user_id",
		"c_user_id",
		"mobile_id",
		"device_profile",
		"ssecurity",
		"ph",
		"slh",
	} {
		if !strings.Contains(sqlText, "'"+field+"'") {
			t.Fatalf("0007_v14_cred_profile.sql missing allowed field_name %q", field)
		}
	}
}

func TestV15AddressesAndPlacesMigration(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", "0008_v15_addresses_and_places.sql"))
	if err != nil {
		t.Fatalf("read 0008 migration: %v", err)
	}
	sqlText := string(raw)
	for _, want := range []string{
		"core.addresses",
		"analytics.v_drives",
		"analytics.v_visited_places",
		"analytics.v_visited_districts",
		"GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("0008_v15_addresses_and_places.sql missing %q", want)
		}
	}
}

func TestV151MonthlyStatsMigration(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", "0009_v151_monthly_stats_and_views.sql"))
	if err != nil {
		t.Fatalf("read 0009 migration: %v", err)
	}
	sqlText := string(raw)
	for _, want := range []string{
		"core.monthly_vehicle_stats",
		"analytics.v_efficiency",
		"month_label",
		"official_ad_mileage_km",
		"GRANT SELECT ON ALL TABLES IN SCHEMA analytics TO mimate_grafana_ro",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("0009_v151_monthly_stats_and_views.sql missing %q", want)
		}
	}
}
