# Code Review: IPv4-to-Dual-Stack Transformation

**Commit:** f226e0e135301c11ecc0b08f35a6bb92cc6a5892  
**Date:** 2026-12-30 00:11:55 +0900  
**Reviewer:** Code Review Agent  
**Review Date:** 2026-12-30

## Executive Summary

**VERDICT: CHANGES_REQUESTED**

The code changes successfully implement dual-stack (IPv4+IPv6) support across the codebase with correct module rename, IPv6 special-use filtering, and data model updates. However, **critical blockers prevent approval**: the actual output files were not renamed to match the new configuration, creating a mismatch between declared intent and reality.

---

## Findings

### 🔴 BLOCKER 1: Output Files Not Renamed

**Location:** `output/sing-box/`  
**Issue:** Configuration declares `ruleset_name: "geoip-jp"` but actual files remain:
- `geoip-jp-ipv4.json` (should be `geoip-jp.json`)
- `geoip-jp-ipv4.srs` (should be `geoip-jp.srs`)
- `manifest.json` contains `"name": "geoip-jp-ipv4"` (should be `"geoip-jp"`)

**Evidence:**
```
config/validation.yaml:81: ruleset_name: "geoip-jp"

Actual files in output/sing-box/:
- geoip-jp-ipv4.json (341,496 bytes)
- geoip-jp-ipv4.srs (73,428 bytes)
- manifest.json shows "name": "geoip-jp-ipv4"
```

**User-Visible Consequence:**  
Users expecting `geoip-jp.srs` will not find it. GitHub release URLs referencing the new name will be broken. CI/CD pipelines expecting the new filename will fail.

**Root Cause:**  
The code changes are correct (compiler.go:97 uses `vcfg.Release.RuleSetName`), but `geoip-jp build` was not re-run after the configuration change. The old output files from the previous `geoip-jp-ipv4` build remain.

**Required Correction:**  
1. Delete old files: `output/sing-box/geoip-jp-ipv4.{json,srs}`
2. Run: `go run ./cmd/geoip-jp build --release-version v1.0.2`
3. Verify new files exist: `output/sing-box/geoip-jp.{json,srs}`
4. Commit the new output files

---

### 🔴 BLOCKER 2: Master CSV File Not Renamed

**Location:** `data/master/`  
**Issue:** File remains `geoip-jp-ipv4-master.csv` instead of `geoip-jp-master.csv`

**Evidence:**
```
data/master/geoip-jp-ipv4-master.csv exists
data/master/geoip-jp-master.csv does NOT exist
```

**User-Visible Consequence:**  
The `geoip-jp compile` command defaults to loading `data/master/geoip-jp-master.csv` (main.go:290) and will fail with "file not found".

**Root Cause:**  
Same as BLOCKER 1 - reconciliation code is correct (reconcile.go:363 uses `vcfg.Release.RuleSetName`), but full build was not re-run.

**Required Correction:**  
Run full build pipeline which will generate the correctly-named master file. Optionally delete the old file afterward.

---

## ✅ Verified Correct Implementations

### 1. Module Rename
**go.mod:1** - Module correctly renamed from `geoip-japan-ipv4` to `geoip-japan`  
All 24 import statements across `.go` files updated consistently.

### 2. IPv6 Special-Use Ranges
**src/normalization/normalize.go:49-61**
```go
var specialUseIPv6 = mustParsePrefixes([]string{
	"::/128",        // Unspecified
	"::1/128",       // Loopback
	"::ffff:0:0/96", // IPv4-mapped
	"64:ff9b::/96",  // IPv4-IPv6 translation
	"100::/64",      // Discard prefix
	"2001::/32",     // TEREDO
	"2001:10::/28",  // Deprecated ORCHID
	"2001:20::/28",  // ORCHIDv2
	"2001:db8::/32", // Documentation
	"fc00::/7",      // Unique Local (ULA)
	"fe80::/10",     // Link-Local
	"ff00::/8",      // Multicast
})
```
✅ Correctly implements RFC 4291 and RFC 6890 ranges.  
✅ Function `IsSpecialUseIPv6()` properly checks overlap with `Overlaps()`.

### 3. Data Models Updated
**src/models/models.go**
- Line 311: `IPv6PrefixCount int` added to `ReleaseManifest`
- Line 313: `TotalIPv6Addresses string` added (correctly uses string for large numbers)
- Line 322: `IPv6InOutput int` added to `QualityReport`
- Line 173: `MinPrefixLenV6 int` and `MaxPrefixLenV6 int` added to `ReconciliationPolicy`
- Line 175: `ExcludeSpecialUseIPv6 bool` added

✅ All necessary fields added, correctly typed.

### 4. Normalization Logic
**src/normalization/normalize.go:108-154**
```go
isIPv6 := pfx.Addr().Is6()

// Apply special-use filtering
if isIPv6 {
    if policy.ExcludeSpecialUseIPv6 && IsSpecialUseIPv6(pfx) {
        stats.SpecialUseSkipped++
        continue
    }
} else {
    if policy.ExcludeSpecialUseIPv4 && IsSpecialUseIPv4(pfx) {
        stats.SpecialUseSkipped++
        continue
    }
}

// Apply prefix length filtering
if isIPv6 {
    if policy.MinPrefixLenV6 > 0 && pfx.Bits() < policy.MinPrefixLenV6 {
        stats.PrefixLenSkipped++
        continue
    }
    if policy.MaxPrefixLenV6 > 0 && pfx.Bits() > policy.MaxPrefixLenV6 {
        stats.PrefixLenSkipped++
        continue
    }
}
```
✅ Correctly branches on IPv4 vs IPv6 for filtering.  
✅ Stats tracking updated: `IPv6Accepted` counter added.  
✅ Deduplication works for both IP versions.

### 5. Compiler Dual-Stack Support
**src/compiler/compiler.go:69-80**
```go
for _, s := range merged {
    p := netip.MustParsePrefix(s)
    if p.Addr().Is4() {
        ipv4Count++
        totalAddrsV4 += uint64(1) << (32 - p.Bits())
    } else if p.Addr().Is6() {
        ipv6Count++
    }
}
```
✅ Correctly counts IPv4 and IPv6 prefixes separately.  
✅ IPv4 address calculation correct.  
✅ IPv6 represented as prefix count (string) to avoid overflow.  
✅ IP version detection logic (line 85-91) correctly sets "dual-stack", "ipv4", or "ipv6".

### 6. Validation Policy Updated
**config/validation.yaml:55** - `reject_non_ipv4_only_sources: false`  
**config/validation.yaml:76-81** - IPv6 prefix length limits and exclusion flag added

**src/validation/validator.go:112-117**
```go
if vcfg.Validation.RejectNonIPv4OnlySources && insp.HasIPv6 && !insp.HasIPv4 {
    rep.Decision = models.DecisionReview
    rep.QuarantineTarget = vcfg.Paths.QuarantineNeedsReview
    rep.Reasons = append(rep.Reasons, "file contains IPv6 data only; review policy allows dual-stack")
    return rep, nil
}
```
✅ Policy now optional - when `false`, IPv6-only files accepted.  
✅ Validation logic (line 162) updated: `!insp.HasIPv4 && !insp.HasIPv6` checks both.

### 7. Reconciliation Updated
**src/reconciliation/reconcile.go:28-41**
```go
var primaryIPv4, primaryIPv6, primaryTarget int
for _, r := range records {
    if r.Category == models.CategoryGeolocation && r.SourceRole == models.RolePrimary {
        if p, err := netip.ParsePrefix(r.Prefix); err == nil {
            if p.Addr().Is4() {
                primaryIPv4++
            } else if p.Addr().Is6() {
                primaryIPv6++
            }
        }
        // ...
    }
}
if primaryIPv4 == 0 && primaryIPv6 == 0 {
    return fmt.Errorf("primary source(s) %v yielded 0 accepted IPv4/IPv6 records; ...")
}
```
✅ Guard logic correctly requires at least one of IPv4 or IPv6.  
✅ Error messages updated with dual-stack wording.

**Lines 258-300**
```go
var ipv4InOutput, ipv6InOutput int
var totalAddrsV4 uint64
for _, m := range master {
    p := netip.MustParsePrefix(m.Prefix)
    isV6 := p.Addr().Is6()
    
    switch m.EvidenceStatus {
    case models.EvidenceCorroborated:
        // ...
        if isV6 {
            ipv6InOutput++
        } else {
            ipv4InOutput++
            totalAddrsV4 += prefixIPv4Count(p)
        }
    // ... similar for single_source and conflict
    }
}
```
✅ Correctly tracks IPv4 and IPv6 output counts separately.  
✅ Only calculates address totals for IPv4 (avoids uint64 overflow for IPv6).

### 8. Tests Updated
**tests/ipv4_test.go:30-32** - Expects 1 IPv6 accepted, 2 IPv4 accepted  
**tests/ipv4_test.go:51** - IPv6-only file test updated to expect `ACCEPT_PRIMARY` with `RejectNonIPv4OnlySources=false`

✅ Tests correctly validate dual-stack behavior.

### 9. Build & Test Evidence
Commit message reports:
```
Build verification:
- go build ./cmd/geoip-jp: SUCCESS
- go test ./... -short: PASS (all tests)
```
✅ Code compiles and tests pass (no need to re-run per review instructions).

---

## Summary of Blockers

| # | Severity | Issue | Files Affected | Impact |
|---|----------|-------|----------------|--------|
| 1 | 🔴 BLOCKER | Output files not renamed | `output/sing-box/geoip-jp-ipv4.*` | Users cannot find expected `geoip-jp.srs` |
| 2 | 🔴 BLOCKER | Master CSV not renamed | `data/master/geoip-jp-ipv4-master.csv` | `geoip-jp compile` command will fail |

**Total Blockers:** 2  
**Code Quality Issues:** 0  
**Warnings:** 0

---

## Required Actions Before Approval

1. **Run full build pipeline:**
   ```bash
   go run ./cmd/geoip-jp build --release-version v1.0.2
   ```

2. **Verify new files created:**
   - `output/sing-box/geoip-jp.json`
   - `output/sing-box/geoip-jp.srs`
   - `data/master/geoip-jp-master.csv`

3. **Delete obsolete files:**
   - `output/sing-box/geoip-jp-ipv4.json`
   - `output/sing-box/geoip-jp-ipv4.srs`
   - `data/master/geoip-jp-ipv4-master.csv`

4. **Commit the corrected output files**

---

## Conclusion

The code transformation is **architecturally sound and correctly implemented**. All logic for IPv6 support, filtering, validation, and compilation is correct. The blockers are **procedural** - the new code was not executed to regenerate artifacts. Once the build pipeline is re-run and output files are renamed, this change will be production-ready.

**Recommendation:** CHANGES_REQUESTED - Re-run build pipeline and commit corrected output filenames.
