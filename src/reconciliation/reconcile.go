package reconciliation

import (
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"time"

	"geoip-japan/src/models"

	"go4.org/netipx"
)

// Result menampung seluruh artefak hasil rekonsiliasi lintas sumber.
type Result struct {
	Master    []models.MasterRecord
	Conflicts []models.ConflictRecord
	Report    models.QualityReport
}

// ValidatePrimaryAvailability memastikan build multi-sumber memiliki minimal satu sumber
// primary aktif dengan record IPv4/IPv6 dan target negara (JP) yang valid — mencegah master kosong diam-diam.
func ValidatePrimaryAvailability(sources []models.SourceConfig, records []models.NormalizedRecord, targetCountry string) error {
	var primaryIDs []string
	for _, s := range sources {
		if s.Enabled && s.Category == models.CategoryGeolocation && s.Role == models.RolePrimary {
			primaryIDs = append(primaryIDs, s.ID)
		}
	}
	if len(primaryIDs) == 0 {
		return fmt.Errorf("no enabled geolocation source with role 'primary' in config/sources.yaml")
	}

	var primaryIPv4, primaryIPv6, primaryTarget int
	for _, r := range records {
		if r.Category == models.CategoryGeolocation && r.SourceRole == models.RolePrimary {
			p, err := netip.ParsePrefix(r.Prefix)
			if err == nil {
				if p.Addr().Is4() {
					primaryIPv4++
				} else if p.Addr().Is6() {
					primaryIPv6++
				}
			}
			if r.CountryCode == targetCountry {
				primaryTarget++
			}
		}
	}
	if primaryIPv4 == 0 && primaryIPv6 == 0 {
		return fmt.Errorf("primary source(s) %v yielded 0 accepted IPv4/IPv6 records; check files in data/raw/ and data/staging/extracted/", primaryIDs)
	}
	if primaryTarget == 0 {
		return fmt.Errorf("primary source(s) %v yielded %d IPv4 + %d IPv6 records but 0 records for target_country %q", primaryIDs, primaryIPv4, primaryIPv6, targetCountry)
	}
	return nil
}

// Reconcile membandingkan sumber geolokasi primary terhadap sumber pembanding (secondary),
// mendeteksi overlap dan konflik secara presisi menggunakan go4.org/netipx, lalu memperkaya
// record dengan allocation_country (RIR) dan origin_asn (network/ASN).
func Reconcile(
	records []models.NormalizedRecord,
	sources []models.SourceSummary,
	vcfg *models.ValidationConfig,
	releaseVersion string,
	duplicatesRemoved int,
) (Result, error) {
	targetCC := vcfg.TargetCountry
	if targetCC == "" {
		targetCC = "JP"
	}
	nowDate := time.Now().UTC().Format("2006-01-02")

	var primaryJP []models.NormalizedRecord
	var secondaryJPBuilder netipx.IPSetBuilder
	var secondaryNonJPBuilder netipx.IPSetBuilder
	secondarySourceNames := make(map[string]struct{})

	var secondaryNonJPList []metaEntry
	var secondaryJPList []metaEntry
	var allocList []metaEntry
	var asnList []metaEntry

	for _, r := range records {
		p, err := netip.ParsePrefix(r.Prefix)
		if err != nil {
			continue
		}
		p = p.Masked()

		switch {
		case r.Category == models.CategoryGeolocation && r.SourceRole == models.RolePrimary:
			if r.CountryCode == targetCC {
				primaryJP = append(primaryJP, r)
			}
		case r.Category == models.CategoryGeolocation && r.SourceRole == models.RoleSecondary:
			secondarySourceNames[r.SourceID] = struct{}{}
			if r.CountryCode == targetCC {
				secondaryJPBuilder.AddPrefix(p)
				secondaryJPList = append(secondaryJPList, metaEntry{prefix: p, value: r.CountryCode, source: r.SourceID})
			} else if r.CountryCode != "" {
				secondaryNonJPBuilder.AddPrefix(p)
				secondaryNonJPList = append(secondaryNonJPList, metaEntry{prefix: p, value: r.CountryCode, source: r.SourceID})
			}
		case r.Category == models.CategoryRegistry:
			if r.CountryCode != "" {
				allocList = append(allocList, metaEntry{prefix: p, value: r.CountryCode, source: r.SourceID})
			}
		case r.Category == models.CategoryNetwork:
			if r.ASN != "" {
				asnList = append(asnList, metaEntry{prefix: p, value: r.ASN, source: r.SourceID})
			}
		}
	}

	secJPSet, err := secondaryJPBuilder.IPSet()
	if err != nil {
		return Result{}, fmt.Errorf("build secondary JP IPSet: %w", err)
	}
	secNonJPSet, err := secondaryNonJPBuilder.IPSet()
	if err != nil {
		return Result{}, fmt.Errorf("build secondary non-JP IPSet: %w", err)
	}

	// Gabungkan seluruh prefix primary JP menjadi IPSet kanonik dan catat sumber primer per prefix.
	var primaryBuilder netipx.IPSetBuilder
	primarySourceName := "unknown"
	primaryVersion := nowDate
	primaryLookup := make([]metaEntry, 0, len(primaryJP))
	for _, r := range primaryJP {
		p := netip.MustParsePrefix(r.Prefix).Masked()
		primaryBuilder.AddPrefix(p)
		primaryLookup = append(primaryLookup, metaEntry{prefix: p, value: r.SourceID, source: r.DatasetDate})
		if primarySourceName == "unknown" && r.SourceID != "" {
			primarySourceName = r.SourceID
		}
		if r.DatasetDate != "" {
			primaryVersion = r.DatasetDate
		}
	}
	primarySet, err := primaryBuilder.IPSet()
	if err != nil {
		return Result{}, fmt.Errorf("build primary JP IPSet: %w", err)
	}

	// Pisahkan secara eksak menggunakan operasi himpunan IPSet (tidak ada overlap tersembunyi).
	conflictSet := intersectIPSet(primarySet, secNonJPSet)
	nonConflictPrimary := subtractIPSet(primarySet, conflictSet)
	corroboratedSet := intersectIPSet(nonConflictPrimary, secJPSet)
	singleSourceSet := subtractIPSet(nonConflictPrimary, corroboratedSet)

	primaryIdx := newMetaIndex(primaryLookup)
	secJPIdx := newMetaIndex(secondaryJPList)
	secNonJPIdx := newMetaIndex(secondaryNonJPList)
	allocIdx := newMetaIndex(allocList)
	asnIdx := newMetaIndex(asnList)

	findPrimary := func(p netip.Prefix) (string, string) {
		if e, ok := primaryIdx.findOverlap(p); ok {
			ver := e.source
			if ver == "" {
				ver = primaryVersion
			}
			return e.value, ver
		}
		return primarySourceName, primaryVersion
	}

	var master []models.MasterRecord
	var conflicts []models.ConflictRecord

	addMaster := func(set *netipx.IPSet, status models.EvidenceStatus) {
		for _, p := range set.Prefixes() {
			p = p.Masked()
			pSrc, pVer := findPrimary(p)
			secSrc := ""
			if status == models.EvidenceCorroborated {
				if e, ok := secJPIdx.findOverlap(p); ok {
					secSrc = e.source
				}
			} else if status == models.EvidenceConflict {
				var otherCC, otherSrc string
				if e, ok := secNonJPIdx.findOverlap(p); ok {
					otherCC = e.value
					otherSrc = e.source
				}
				secSrc = otherSrc
				resText := "excluded_from_strict_release"
				if vcfg.Reconciliation.IncludeConflict {
					resText = "included_by_policy"
				}
				conflicts = append(conflicts, models.ConflictRecord{
					Prefix:           p.String(),
					PrimarySource:    pSrc,
					PrimaryCountry:   targetCC,
					SecondarySource:  otherSrc,
					SecondaryCountry: otherCC,
					Resolution:       resText,
				})
			}

			allocCC := ""
			if e, ok := allocIdx.findOverlap(p); ok {
				allocCC = e.value
			}
			asn := ""
			if e, ok := asnIdx.findOverlap(p); ok {
				asn = e.value
			}
			valStatus := "pass"
			if status == models.EvidenceConflict {
				valStatus = "needs_review"
			}

			master = append(master, models.MasterRecord{
				Prefix:            p.String(),
				CountryCode:       targetCC,
				PrimarySource:     pSrc,
				SecondarySource:   secSrc,
				EvidenceStatus:    status,
				AllocationCountry: allocCC,
				OriginASN:         asn,
				FirstSeen:         nowDate,
				LastUpdated:       nowDate,
				ValidationStatus:  valStatus,
				SourceVersion:     pVer,
			})
		}
	}

	addMaster(corroboratedSet, models.EvidenceCorroborated)
	addMaster(singleSourceSet, models.EvidenceSingleSource)
	addMaster(conflictSet, models.EvidenceConflict)

	sort.Slice(master, func(i, j int) bool {
		pi := netip.MustParsePrefix(master[i].Prefix)
		pj := netip.MustParsePrefix(master[j].Prefix)
		if c := pi.Addr().Compare(pj.Addr()); c != 0 {
			return c < 0
		}
		return pi.Bits() < pj.Bits()
	})
	sort.Slice(conflicts, func(i, j int) bool {
		pi := netip.MustParsePrefix(conflicts[i].Prefix)
		pj := netip.MustParsePrefix(conflicts[j].Prefix)
		if c := pi.Addr().Compare(pj.Addr()); c != 0 {
			return c < 0
		}
		return pi.Bits() < pj.Bits()
	})

	// Hitung metrik kualitas untuk IPv4 dan IPv6.
	var corrCount, singleCount, conflictCount, releasedCount int
	var ipv4InOutput, ipv6InOutput int
	var totalAddrsV4 uint64
	for _, m := range master {
		p := netip.MustParsePrefix(m.Prefix)
		isV6 := p.Addr().Is6()

		switch m.EvidenceStatus {
		case models.EvidenceCorroborated:
			corrCount++
			if vcfg.Reconciliation.IncludeCorroborated {
				releasedCount++
				if isV6 {
					ipv6InOutput++
				} else {
					ipv4InOutput++
					totalAddrsV4 += prefixIPv4Count(p)
				}
			}
		case models.EvidenceSingleSource:
			singleCount++
			if vcfg.Reconciliation.IncludeSingleSource {
				releasedCount++
				if isV6 {
					ipv6InOutput++
				} else {
					ipv4InOutput++
					totalAddrsV4 += prefixIPv4Count(p)
				}
			}
		case models.EvidenceConflict:
			conflictCount++
			if vcfg.Reconciliation.IncludeConflict {
				releasedCount++
				if isV6 {
					ipv6InOutput++
				} else {
					ipv4InOutput++
					totalAddrsV4 += prefixIPv4Count(p)
				}
			}
		}
	}

	var agreementPct float64
	if corrCount+conflictCount > 0 {
		agreementPct = float64(corrCount) / float64(corrCount+conflictCount) * 100.0
	}

	notes := []string{
		"source_agreement_pct measures inter-provider agreement only, NOT physical geolocation accuracy.",
	}
	if len(secondarySourceNames) == 0 {
		notes = append(notes, "No secondary geolocation source provided; all primary JP prefixes are marked single_source.")
	}

	sampleConflicts := conflicts
	if len(sampleConflicts) > 100 {
		sampleConflicts = sampleConflicts[:100]
	}

	totalAddrsV6 := "0"
	if ipv6InOutput > 0 {
		totalAddrsV6 = fmt.Sprintf("%d prefixes", ipv6InOutput)
	}

	report := models.QualityReport{
		GeneratedAt:        time.Now().UTC(),
		ReleaseVersion:     releaseVersion,
		TargetCountry:      targetCC,
		TotalMasterPrefix:  len(master),
		CorroboratedCount:  corrCount,
		SingleSourceCount:  singleCount,
		ConflictCount:      conflictCount,
		ReleasedPrefixes:   releasedCount,
		TotalIPv4Addresses: totalAddrsV4,
		TotalIPv6Addresses: totalAddrsV6,
		SourceAgreementPct: agreementPct,
		IPv4InOutput:       ipv4InOutput,
		IPv6InOutput:       ipv6InOutput,
		DuplicatesRemoved:  duplicatesRemoved,
		Sources:            sources,
		ConflictsSample:    sampleConflicts,
		Notes:              notes,
	}

	return Result{
		Master:    master,
		Conflicts: conflicts,
		Report:    report,
	}, nil
}

// WriteArtifacts menyimpan master CSV, conflicts JSON, dan quality report JSON.
func WriteArtifacts(res Result, vcfg *models.ValidationConfig) (masterPath, conflictsPath, reportPath string, err error) {
	if err = os.MkdirAll(vcfg.Paths.MasterDir, 0o755); err != nil {
		return "", "", "", err
	}
	if err = os.MkdirAll(vcfg.Paths.ReconciledDir, 0o755); err != nil {
		return "", "", "", err
	}
	if err = os.MkdirAll(vcfg.Paths.ReportsDir, 0o755); err != nil {
		return "", "", "", err
	}

	masterPath = filepath.Join(vcfg.Paths.MasterDir, fmt.Sprintf("%s-master.csv", vcfg.Release.RuleSetName))
	if err = WriteMasterCSV(masterPath, res.Master); err != nil {
		return "", "", "", err
	}

	conflictsPath = filepath.Join(vcfg.Paths.ReconciledDir, "conflicts.json")
	cdata, err := json.MarshalIndent(res.Conflicts, "", "  ")
	if err != nil {
		return "", "", "", err
	}
	if err = os.WriteFile(conflictsPath, cdata, 0o644); err != nil {
		return "", "", "", err
	}

	reportPath = filepath.Join(vcfg.Paths.ReportsDir, "quality-report.json")
	rdata, err := json.MarshalIndent(res.Report, "", "  ")
	if err != nil {
		return "", "", "", err
	}
	if err = os.WriteFile(reportPath, rdata, 0o644); err != nil {
		return "", "", "", err
	}
	return masterPath, conflictsPath, reportPath, nil
}

// WriteMasterCSV menulis dataset master sesuai skema tabel docx.md Bagian 2.
func WriteMasterCSV(path string, records []models.MasterRecord) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	w := csv.NewWriter(f)
	header := []string{
		"prefix",
		"country_code",
		"primary_source",
		"secondary_source",
		"evidence_status",
		"allocation_country",
		"origin_asn",
		"first_seen",
		"last_updated",
		"validation_status",
		"source_version",
	}
	if err := w.Write(header); err != nil {
		return err
	}
	for _, m := range records {
		row := []string{
			m.Prefix,
			m.CountryCode,
			m.PrimarySource,
			m.SecondarySource,
			string(m.EvidenceStatus),
			m.AllocationCountry,
			m.OriginASN,
			m.FirstSeen,
			m.LastUpdated,
			m.ValidationStatus,
			m.SourceVersion,
		}
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func intersectIPSet(a, b *netipx.IPSet) *netipx.IPSet {
	var builder netipx.IPSetBuilder
	builder.AddSet(a)
	builder.Intersect(b)
	s, _ := builder.IPSet()
	return s
}

func subtractIPSet(a, b *netipx.IPSet) *netipx.IPSet {
	var builder netipx.IPSetBuilder
	builder.AddSet(a)
	builder.RemoveSet(b)
	s, _ := builder.IPSet()
	return s
}

func prefixIPv4Count(p netip.Prefix) uint64 {
	if !p.Addr().Is4() {
		return 0
	}
	hostBits := 32 - p.Bits()
	return uint64(1) << hostBits
}

type metaEntry struct {
	prefix netip.Prefix
	value  string
	source string
}

type intervalEntry struct {
	start  uint32
	end    uint32
	value  string
	source string
}

type metaIndex struct {
	entries []intervalEntry
	maxEnd  []uint32
}

func prefixBoundsIPv4(p netip.Prefix) (uint32, uint32, bool) {
	p = p.Masked()
	if !p.Addr().Is4() {
		return 0, 0, false
	}
	b := p.Addr().As4()
	start := binary.BigEndian.Uint32(b[:])
	hostBits := 32 - p.Bits()
	mask := uint32(0xffffffff)
	if hostBits < 32 {
		mask = (uint32(1) << hostBits) - 1
	}
	return start, start | mask, true
}

func newMetaIndex(list []metaEntry) metaIndex {
	entries := make([]intervalEntry, 0, len(list))
	for _, e := range list {
		s, end, ok := prefixBoundsIPv4(e.prefix)
		if !ok {
			continue
		}
		entries = append(entries, intervalEntry{start: s, end: end, value: e.value, source: e.source})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].start != entries[j].start {
			return entries[i].start < entries[j].start
		}
		return entries[i].end < entries[j].end
	})
	maxEnd := make([]uint32, len(entries))
	var cur uint32
	for i := range entries {
		if i == 0 || entries[i].end > cur {
			cur = entries[i].end
		}
		maxEnd[i] = cur
	}
	return metaIndex{entries: entries, maxEnd: maxEnd}
}

func (idx metaIndex) findOverlap(p netip.Prefix) (intervalEntry, bool) {
	if len(idx.entries) == 0 {
		return intervalEntry{}, false
	}
	qStart, qEnd, ok := prefixBoundsIPv4(p)
	if !ok {
		return intervalEntry{}, false
	}
	hi := sort.Search(len(idx.entries), func(i int) bool {
		return idx.entries[i].start > qEnd
	}) - 1
	for i := hi; i >= 0 && idx.maxEnd[i] >= qStart; i-- {
		if idx.entries[i].end >= qStart {
			return idx.entries[i], true
		}
	}
	return intervalEntry{}, false
}
