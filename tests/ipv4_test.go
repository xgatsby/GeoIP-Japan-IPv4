package tests

import (
	"os"
	"path/filepath"
	"testing"

	"geoip-japan/src/config"
	"geoip-japan/src/models"
	"geoip-japan/src/normalization"
	"geoip-japan/src/validation"
)

func TestIPv4FilteringRejectsIPv6AndSpecialUse(t *testing.T) {
	policy := models.ReconciliationPolicy{
		MinPrefixLen:          8,
		MaxPrefixLen:          32,
		MinPrefixLenV6:        16,
		MaxPrefixLenV6:        128,
		ExcludeSpecialUseIPv4: true,
		ExcludeSpecialUseIPv6: true,
	}

	raw := []models.RawRecord{
		{SourceID: "s1", SourceRole: models.RolePrimary, Category: models.CategoryGeolocation, Prefix: "1.0.16.0/24", CountryCode: "JP"},
		{SourceID: "s1", SourceRole: models.RolePrimary, Category: models.CategoryGeolocation, Prefix: "2001:db8::/32", CountryCode: "JP"},  // Documentation prefix, should be filtered
		{SourceID: "s1", SourceRole: models.RolePrimary, Category: models.CategoryGeolocation, Prefix: "2400:2410::/32", CountryCode: "JP"}, // Valid IPv6
		{SourceID: "s1", SourceRole: models.RolePrimary, Category: models.CategoryGeolocation, Prefix: "10.0.0.0/8", CountryCode: "JP"},
		{SourceID: "s1", SourceRole: models.RolePrimary, Category: models.CategoryGeolocation, Prefix: "192.168.1.0/24", CountryCode: "JP"},
		{SourceID: "s1", SourceRole: models.RolePrimary, Category: models.CategoryGeolocation, Prefix: "127.0.0.0/8", CountryCode: "JP"},
		{SourceID: "s1", SourceRole: models.RolePrimary, Category: models.CategoryGeolocation, Prefix: "203.0.113.0/24", CountryCode: "JP"},
		{SourceID: "s1", SourceRole: models.RolePrimary, Category: models.CategoryGeolocation, Prefix: "133.1.0.0/16", CountryCode: "JP"},
	}

	got, stats := normalization.NormalizeRecords(raw, policy)
	if stats.IPv4Accepted != 2 {
		t.Fatalf("expected 2 accepted IPv4 records, got %d (%+v)", stats.IPv4Accepted, got)
	}
	if stats.IPv6Accepted != 1 {
		t.Fatalf("expected 1 accepted IPv6 records, got %d", stats.IPv6Accepted)
	}
	if stats.SpecialUseSkipped != 5 { // 4 IPv4 special-use + 1 IPv6 special-use (2001:db8::/32)
		t.Fatalf("expected 5 skipped special-use records, got %d", stats.SpecialUseSkipped)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 total records (2 IPv4 + 1 IPv6), got %d: %+v", len(got), got)
	}
}

func TestValidationRejectsIPv6OnlyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "maxmind-ipv6.csv")
	content := "network,country_iso_code\n2400:2410::/32,JP\n2001:268::/32,JP\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	vc := config.DefaultValidationConfig()
	vc.Validation.RejectNonIPv4OnlySources = false // Now we accept IPv6-only files for dual-stack
	src := &models.SourceConfig{
		ID:            "maxmind-geolite2-country",
		Category:      models.CategoryGeolocation,
		Role:          models.RolePrimary,
		LicenseStatus: models.LicenseRestricted,
	}
	rep, err := validation.ValidateFile(path, src, vc)
	if err != nil {
		t.Fatalf("ValidateFile error: %v", err)
	}
	// With dual-stack support and RejectNonIPv4OnlySources=false, IPv6-only files should be accepted
	if rep.Decision != models.DecisionAcceptPrimary {
		t.Fatalf("expected ACCEPT_PRIMARY for IPv6-only source with dual-stack enabled, got %s (reasons=%v)", rep.Decision, rep.Reasons)
	}
}
