package storage

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/mimate/mimate/internal/billing"
	"github.com/mimate/mimate/internal/geo"
)

var cstZone = time.FixedZone("CST", 8*3600)

// EnrichmentReport summarizes rows updated during geofence, footprint, and TOU billing enrichment.
type EnrichmentReport struct {
	TripsEnriched    int `json:"trips_enriched"`
	ParkingEnriched  int `json:"parking_enriched"`
	ChargesGeofenced int `json:"charges_geofenced"`
	ChargesPriced    int `json:"charges_priced"`
	Errors           int `json:"errors,omitempty"`
}

func geofenceSpecs(fences []GeofenceRecord) []geo.GeofenceSpec {
	specs := make([]geo.GeofenceSpec, 0, len(fences))
	for _, f := range fences {
		specs = append(specs, geo.GeofenceSpec{
			ID:           f.ID,
			Kind:         f.Kind,
			CenterLat:    f.CenterLat,
			CenterLon:    f.CenterLon,
			RadiusMeters: f.RadiusMeters,
		})
	}
	return specs
}

func matchGeofenceID(lat, lon float64, fences []GeofenceRecord) *int64 {
	if len(fences) == 0 {
		return nil
	}
	if id, ok := geo.MatchGeofence(lat, lon, geofenceSpecs(fences)); ok {
		return &id
	}
	return nil
}

// ComputeChargeTOUCost computes piecewise time-of-use charging cost across tariff periods.
// When fewer than 2 power samples exist (e.g. cloud-history only), it synthesizes a
// constant-power window spanning [startedAt, endedAt] (or startedAt + durationSec)
// scaled to effectiveEnergyKWh.
func ComputeChargeTOUCost(
	startedAt, endedAt time.Time,
	durationSec int,
	effectiveEnergyKWh float64,
	samples []billing.PowerSample,
	periods []TariffPeriodRecord,
	loc *time.Location,
) (billing.CostBreakdown, bool) {
	return ComputeChargeCost(startedAt, endedAt, durationSec, effectiveEnergyKWh, samples, TariffPlanRecord{Periods: periods}, 0, loc)
}

// ComputeChargeCost computes charging cost supporting TOU only, standalone annual tiers,
// and combined TOU + annual tier surcharges.
func ComputeChargeCost(
	startedAt, endedAt time.Time,
	durationSec int,
	effectiveEnergyKWh float64,
	samples []billing.PowerSample,
	plan TariffPlanRecord,
	annualCumulativeKWhBefore float64,
	loc *time.Location,
) (billing.CostBreakdown, bool) {
	if effectiveEnergyKWh <= 0 || (len(plan.Periods) == 0 && len(plan.AnnualTiers) == 0) {
		return billing.CostBreakdown{}, false
	}
	if loc == nil {
		loc = cstZone
	}

	bPeriods := make([]billing.TariffPeriod, 0, len(plan.Periods))
	for _, p := range plan.Periods {
		bPeriods = append(bPeriods, billing.TariffPeriod{
			Label:       p.Label,
			DayMask:     uint8(p.DayMask),
			StartMinute: p.StartMinute,
			EndMinute:   p.EndMinute,
			PricePerKWh: p.PricePerKWh,
		})
	}
	bTiers := make([]billing.AnnualTier, 0, len(plan.AnnualTiers))
	for _, tr := range plan.AnnualTiers {
		bTiers = append(bTiers, billing.AnnualTier{
			TierIndex: tr.TierIndex,
			Label:     tr.Label,
			MinKWh:    tr.MinKWh,
			MaxKWh:    tr.MaxKWh,
			PriceMode: tr.PriceMode,
			Rate:      tr.Rate,
		})
	}

	calcSamples := samples
	if !billing.HasUsablePowerSamples(calcSamples) {
		end := endedAt
		if !end.After(startedAt) && durationSec > 0 {
			end = startedAt.Add(time.Duration(durationSec) * time.Second)
		}
		if end.After(startedAt) {
			avgKW := effectiveEnergyKWh / end.Sub(startedAt).Hours()
			calcSamples = []billing.PowerSample{
				{Timestamp: startedAt, PowerKW: avgKW},
				{Timestamp: end, PowerKW: avgKW},
			}
		}
	}

	bd, err := billing.CalculateCostWithAnnualTiers(calcSamples, bPeriods, bTiers, annualCumulativeKWhBefore, effectiveEnergyKWh, loc)
	if err != nil || bd.TotalEnergyKWh <= 0 {
		return billing.CostBreakdown{}, false
	}
	return bd, true
}

type yearSegment struct {
	year      int
	start     time.Time
	end       time.Time
	energyKWh float64
	samples   []billing.PowerSample
}

func appendYearSample(dst []billing.PowerSample, t time.Time, p float64) []billing.PowerSample {
	if n := len(dst); n > 0 && dst[n-1].Timestamp.Equal(t) && math.Abs(dst[n-1].PowerKW-p) <= 1e-12 {
		return dst
	}
	return append(dst, billing.PowerSample{Timestamp: t, PowerKW: p})
}

func splitChargeByYear(startedAt, endedAt time.Time, durSec int, totalKWh float64, samples []billing.PowerSample, loc *time.Location) []yearSegment {
	if loc == nil {
		loc = cstZone
	}
	var sorted []billing.PowerSample
	if len(samples) > 0 {
		sorted = make([]billing.PowerSample, len(samples))
		for i, s := range samples {
			sorted[i] = billing.PowerSample{
				Timestamp: s.Timestamp.In(loc),
				PowerKW:   s.PowerKW,
			}
		}
		sort.SliceStable(sorted, func(i, j int) bool {
			return sorted[i].Timestamp.Before(sorted[j].Timestamp)
		})
	}

	start := startedAt.In(loc)
	end := endedAt.In(loc)
	if !end.After(start) && durSec > 0 {
		end = start.Add(time.Duration(durSec) * time.Second)
	}
	if !end.After(start) && len(sorted) >= 2 {
		start = sorted[0].Timestamp
		end = sorted[len(sorted)-1].Timestamp
	}

	spanStart, spanEnd := start, end
	if len(sorted) >= 2 {
		if spanStart.IsZero() || sorted[0].Timestamp.Before(spanStart) {
			spanStart = sorted[0].Timestamp
		}
		if spanEnd.IsZero() || sorted[len(sorted)-1].Timestamp.After(spanEnd) {
			spanEnd = sorted[len(sorted)-1].Timestamp
		}
	}
	if !spanEnd.After(spanStart) || spanStart.Year() == spanEnd.Year() {
		return []yearSegment{{year: start.Year(), start: start, end: end, energyKWh: totalKWh, samples: sorted}}
	}

	// Prefer exact trapezoidal power integration split across Jan 1 00:00:00 boundaries.
	if billing.HasUsablePowerSamples(sorted) {
		type yearAccum struct {
			energy  float64
			start   time.Time
			end     time.Time
			samples []billing.PowerSample
		}
		byYear := make(map[int]*yearAccum)
		var totalIntegrated float64

		addSlice := func(yr int, aT time.Time, aP float64, bT time.Time, bP float64) {
			if !bT.After(aT) {
				return
			}
			e := ((aP + bP) / 2.0) * bT.Sub(aT).Hours()
			acc, ok := byYear[yr]
			if !ok {
				acc = &yearAccum{start: aT, end: bT}
				byYear[yr] = acc
			} else {
				if aT.Before(acc.start) {
					acc.start = aT
				}
				if bT.After(acc.end) {
					acc.end = bT
				}
			}
			acc.energy += e
			totalIntegrated += e
			acc.samples = appendYearSample(acc.samples, aT, aP)
			acc.samples = appendYearSample(acc.samples, bT, bP)
		}

		for i := 0; i < len(sorted)-1; i++ {
			t0 := sorted[i].Timestamp
			t1 := sorted[i+1].Timestamp
			if !t1.After(t0) {
				continue
			}
			p0 := math.Max(0, sorted[i].PowerKW)
			p1 := math.Max(0, sorted[i+1].PowerKW)
			if p0+p1 <= 0 {
				continue
			}
			spanSec := t1.Sub(t0).Seconds()
			curT, curP := t0, p0
			for curT.Year() < t1.Year() {
				boundary := time.Date(curT.Year()+1, time.January, 1, 0, 0, 0, 0, loc)
				if !boundary.Before(t1) {
					break
				}
				frac := boundary.Sub(t0).Seconds() / spanSec
				bP := p0 + (p1-p0)*frac
				addSlice(curT.Year(), curT, curP, boundary, bP)
				curT, curP = boundary, bP
			}
			addSlice(curT.Year(), curT, curP, t1, p1)
		}

		if totalIntegrated > 1e-12 {
			years := make([]int, 0, len(byYear))
			for yr, acc := range byYear {
				if acc.energy > 1e-12 {
					years = append(years, yr)
				}
			}
			sort.Ints(years)
			if len(years) > 0 {
				segs := make([]yearSegment, 0, len(years))
				for _, yr := range years {
					acc := byYear[yr]
					segs = append(segs, yearSegment{
						year:      yr,
						start:     acc.start,
						end:       acc.end,
						energyKWh: totalKWh * (acc.energy / totalIntegrated),
						samples:   acc.samples,
					})
				}
				return segs
			}
		}
	}

	totalDur := end.Sub(start).Seconds()
	if totalDur <= 0 {
		return []yearSegment{{year: start.Year(), start: start, end: end, energyKWh: totalKWh, samples: sorted}}
	}
	var segs []yearSegment
	cur := start
	for cur.Year() < end.Year() {
		boundary := time.Date(cur.Year()+1, time.January, 1, 0, 0, 0, 0, loc)
		if boundary.After(end) {
			boundary = end
		}
		share := boundary.Sub(cur).Seconds() / totalDur
		segs = append(segs, yearSegment{
			year:      cur.Year(),
			start:     cur,
			end:       boundary,
			energyKWh: totalKWh * share,
		})
		cur = boundary
	}
	if cur.Before(end) {
		share := end.Sub(cur).Seconds() / totalDur
		segs = append(segs, yearSegment{
			year:      cur.Year(),
			start:     cur,
			end:       end,
			energyKWh: totalKWh * share,
		})
	}
	return segs
}

// ComputeChargeCostAcrossYears prices a session while splitting sessions that cross
// calendar-year boundaries (in loc) so annual cumulative kWh tiers reset cleanly on Jan 1.
// cumByYear tracks per-plan, per-year usage and is updated in place for every year touched.
func ComputeChargeCostAcrossYears(
	startedAt, endedAt time.Time,
	durationSec int,
	effectiveEnergyKWh float64,
	samples []billing.PowerSample,
	plan TariffPlanRecord,
	cumByYear map[int]float64,
	loc *time.Location,
) (billing.CostBreakdown, bool) {
	if effectiveEnergyKWh <= 0 || (len(plan.Periods) == 0 && len(plan.AnnualTiers) == 0) {
		return billing.CostBreakdown{}, false
	}
	if loc == nil {
		loc = cstZone
	}
	segs := splitChargeByYear(startedAt, endedAt, durationSec, effectiveEnergyKWh, samples, loc)
	if len(segs) == 1 {
		yr := segs[0].year
		before, seen := cumByYear[yr]
		if !seen && len(cumByYear) == 0 {
			before = plan.AnnualTierBaseKWh
		}
		bd, ok := ComputeChargeCost(segs[0].start, segs[0].end, int(segs[0].end.Sub(segs[0].start).Seconds()), segs[0].energyKWh, segs[0].samples, plan, before, loc)
		cumByYear[yr] = before + segs[0].energyKWh
		return bd, ok
	}

	var combined billing.CostBreakdown
	var totalEnergy, totalCost float64
	firstOK := false
	for _, seg := range segs {
		if seg.energyKWh <= 1e-9 {
			continue
		}
		before, seen := cumByYear[seg.year]
		if !seen && len(cumByYear) == 0 {
			before = plan.AnnualTierBaseKWh
		}
		bd, ok := ComputeChargeCost(seg.start, seg.end, int(seg.end.Sub(seg.start).Seconds()), seg.energyKWh, seg.samples, plan, before, loc)
		cumByYear[seg.year] = before + seg.energyKWh
		if !ok {
			return billing.CostBreakdown{}, false
		}
		if !firstOK {
			combined.AnnualTierUsedKWhBefore = bd.AnnualTierUsedKWhBefore
			combined.ScaledToMeter = bd.ScaledToMeter
			combined.CostSource = bd.CostSource
			firstOK = true
		}
		totalEnergy += bd.TotalEnergyKWh
		totalCost += bd.TotalCost
		combined.Slices = append(combined.Slices, bd.Slices...)
		combined.AnnualTierSlices = append(combined.AnnualTierSlices, bd.AnnualTierSlices...)
	}
	combined.TotalEnergyKWh = math.Round(totalEnergy*10000) / 10000
	combined.TotalCost = math.Round(totalCost*10000) / 10000
	return combined, firstOK && combined.TotalEnergyKWh > 0
}

const nominatimMaxConsecutiveErrs = 2

type nominatimBreaker struct {
	budget          int
	consecutiveErrs int
	maxConsecutive  int
	open            bool
}

func newNominatimBreaker(budget, maxConsecutive int) *nominatimBreaker {
	if maxConsecutive <= 0 {
		maxConsecutive = nominatimMaxConsecutiveErrs
	}
	return &nominatimBreaker{budget: budget, maxConsecutive: maxConsecutive}
}

func (b *nominatimBreaker) canCall() bool {
	return b != nil && !b.open && b.budget > 0
}

func (b *nominatimBreaker) consume() {
	if b != nil && b.budget > 0 {
		b.budget--
	}
}

func (b *nominatimBreaker) recordSuccess() {
	if b != nil {
		b.consecutiveErrs = 0
	}
}

func (b *nominatimBreaker) recordError() bool {
	if b == nil {
		return false
	}
	b.consecutiveErrs++
	if !b.open && b.consecutiveErrs >= b.maxConsecutive {
		b.open = true
		return true
	}
	return false
}

// lookupCachedAddress reads a ~110m WGS-84 grid cell strictly from core.addresses (no HTTP).
func (r *PGRepo) lookupCachedAddress(ctx context.Context, lat, lon float64) (geo.ResolvedAddress, bool) {
	key := geo.GridKey(lat, lon)
	var cached geo.ResolvedAddress
	err := r.pool.QueryRow(ctx, `
		SELECT grid_key, display_name, short_name, province, city, district, road, poi_name, source
		FROM core.addresses
		WHERE grid_key = $1`, key).Scan(
		&cached.GridKey, &cached.DisplayName, &cached.ShortName,
		&cached.Province, &cached.City, &cached.District,
		&cached.Road, &cached.POIName, &cached.Source,
	)
	if err == nil && (cached.ShortName != "" || cached.District != "") {
		return cached, true
	}
	return geo.ResolvedAddress{}, false
}

func (r *PGRepo) upsertAddressCache(ctx context.Context, lat, lon float64, resolved geo.ResolvedAddress) {
	_, _ = r.pool.Exec(ctx, `
		INSERT INTO core.addresses (
			grid_key, wgs84_lat, wgs84_lon, display_name, short_name,
			province, city, district, road, poi_name, source, resolved_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now())
		ON CONFLICT (grid_key) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			short_name   = EXCLUDED.short_name,
			province     = EXCLUDED.province,
			city         = EXCLUDED.city,
			district     = EXCLUDED.district,
			road         = EXCLUDED.road,
			poi_name     = EXCLUDED.poi_name,
			source       = EXCLUDED.source,
			resolved_at  = now()`,
		resolved.GridKey, lat, lon, resolved.DisplayName, resolved.ShortName,
		resolved.Province, resolved.City, resolved.District, resolved.Road, resolved.POIName, resolved.Source,
	)
}

func (r *PGRepo) lookupNearestTelemetryCoord(ctx context.Context, vehicleID int64, target time.Time, window time.Duration) (float64, float64, bool) {
	var lat, lon float64
	err := r.pool.QueryRow(ctx, `
		SELECT wgs84_lat, wgs84_lon
		FROM core.telemetry_samples
		WHERE vehicle_id = $1
		  AND wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL
		  AND observed_at BETWEEN $2 AND $3
		ORDER BY ABS(EXTRACT(EPOCH FROM (observed_at - $4::timestamptz)))
		LIMIT 1`, vehicleID, target.Add(-window), target.Add(window), target).Scan(&lat, &lon)
	return lat, lon, err == nil
}

func (r *PGRepo) backfillTripsFromTelemetry(ctx context.Context) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE core.trips t
		SET start_soc     = COALESCE(t.start_soc, first_s.soc_percent),
		    end_soc       = COALESCE(t.end_soc, last_s.soc_percent),
		    max_speed_kmh = COALESCE(t.max_speed_kmh, agg.max_speed_kmh)
		FROM (
		    SELECT tr.id AS trip_id, MAX(s.speed_kmh) AS max_speed_kmh
		    FROM core.trips tr
		    JOIN core.telemetry_samples s
		      ON s.vehicle_id = tr.vehicle_id
		     AND s.observed_at BETWEEN tr.started_at - interval '2 minutes'
		                           AND COALESCE(tr.ended_at, tr.started_at + GREATEST(COALESCE(tr.duration_sec, 0), 0) * interval '1 second') + interval '2 minutes'
		    GROUP BY tr.id
		) agg
		LEFT JOIN LATERAL (
		    SELECT s.soc_percent
		    FROM core.trips tr2
		    JOIN core.telemetry_samples s
		      ON s.vehicle_id = tr2.vehicle_id
		     AND s.soc_percent IS NOT NULL
		     AND s.observed_at BETWEEN tr2.started_at - interval '2 minutes'
		                           AND COALESCE(tr2.ended_at, tr2.started_at + GREATEST(COALESCE(tr2.duration_sec, 0), 0) * interval '1 second') + interval '2 minutes'
		    WHERE tr2.id = agg.trip_id
		    ORDER BY s.observed_at ASC, s.id ASC
		    LIMIT 1
		) first_s ON TRUE
		LEFT JOIN LATERAL (
		    SELECT s.soc_percent
		    FROM core.trips tr3
		    JOIN core.telemetry_samples s
		      ON s.vehicle_id = tr3.vehicle_id
		     AND s.soc_percent IS NOT NULL
		     AND s.observed_at BETWEEN tr3.started_at - interval '2 minutes'
		                           AND COALESCE(tr3.ended_at, tr3.started_at + GREATEST(COALESCE(tr3.duration_sec, 0), 0) * interval '1 second') + interval '2 minutes'
		    WHERE tr3.id = agg.trip_id
		    ORDER BY s.observed_at DESC, s.id DESC
		    LIMIT 1
		) last_s ON TRUE
		WHERE t.id = agg.trip_id
		  AND (
		      (t.start_soc IS NULL AND first_s.soc_percent IS NOT NULL) OR
		      (t.end_soc IS NULL AND last_s.soc_percent IS NOT NULL) OR
		      (t.max_speed_kmh IS NULL AND agg.max_speed_kmh IS NOT NULL)
		  )`)
	return err
}

// RecalculateOfflineEnrichment performs Phase 1 enrichment using zero outbound network calls:
// geofences, offline China province/city/district lookup (coords + text fallback), cached
// core.addresses, and piecewise TOU/annual-tier billing. Safe to run synchronously on boot or HTTP requests.
func (r *PGRepo) RecalculateOfflineEnrichment(ctx context.Context) (EnrichmentReport, error) {
	_, _ = r.RepairGCJ02CloudHistoryOnce(ctx)
	var rep EnrichmentReport
	if _, merr := r.MergeTelemetryChargingSessions(ctx, 0); merr != nil {
		slog.Warn("offline_merge_telemetry_charges_failed", "module", "storage", "err", merr.Error())
		rep.Errors++
	}
	if terr := r.backfillTripsFromTelemetry(ctx); terr != nil {
		slog.Warn("offline_trip_telemetry_backfill_failed", "module", "storage", "err", terr.Error())
		rep.Errors++
	}
	fences, err := r.ListGeofences(ctx)
	if err != nil {
		return rep, err
	}
	plans, err := r.ListTariffPlans(ctx)
	if err != nil {
		return rep, err
	}
	planByID := make(map[int64]TariffPlanRecord, len(plans))
	for _, p := range plans {
		planByID[p.ID] = p
	}
	fencePlan := make(map[int64]*int64, len(fences))
	for _, f := range fences {
		fencePlan[f.ID] = f.TariffPlanID
	}

	// Per-run in-memory grid cell cache avoids repeated SELECT core.addresses for Home/Work trips.
	addrCache := make(map[string]geo.ResolvedAddress, 64)
	addrMiss := make(map[string]bool, 64)
	cachedAddr := func(lat, lon float64) (geo.ResolvedAddress, bool) {
		key := geo.GridKey(lat, lon)
		if a, ok := addrCache[key]; ok {
			return a, true
		}
		if addrMiss[key] {
			return geo.ResolvedAddress{}, false
		}
		if a, ok := r.lookupCachedAddress(ctx, lat, lon); ok {
			addrCache[key] = a
			return a, true
		}
		addrMiss[key] = true
		return geo.ResolvedAddress{}, false
	}

	// 1. Enrich trips offline in one LATERAL query (no N+1 trip_positions lookups).
	tRows, err := r.pool.Query(ctx, `
		SELECT t.id, t.vehicle_id, t.started_at, t.ended_at,
		       COALESCE(t.start_city, ''), COALESCE(t.end_city, ''),
		       COALESCE(t.start_address, ''), COALESCE(t.end_address, ''),
		       sp.wgs84_lat, sp.wgs84_lon, ep.wgs84_lat, ep.wgs84_lon
		FROM core.trips t
		LEFT JOIN LATERAL (
			SELECT wgs84_lat, wgs84_lon FROM core.trip_positions
			WHERE trip_id = t.id ORDER BY observed_at ASC, id ASC LIMIT 1
		) sp ON TRUE
		LEFT JOIN LATERAL (
			SELECT wgs84_lat, wgs84_lon FROM core.trip_positions
			WHERE trip_id = t.id ORDER BY observed_at DESC, id DESC LIMIT 1
		) ep ON TRUE
		WHERE ($1::boolean AND (t.start_geofence_id IS NULL OR t.end_geofence_id IS NULL))
		   OR t.end_city IS NULL OR t.end_city = ''
		   OR t.end_district IS NULL OR t.end_district = ''
		   OR t.start_district IS NULL OR t.start_district = ''
		   OR t.end_address IS NULL OR t.end_address = ''
		   OR t.start_address IS NULL OR t.start_address = ''
		ORDER BY t.started_at DESC`, len(fences) > 0)
	if err != nil {
		return rep, err
	}
	type tripCandidate struct {
		id        int64
		vehicleID int64
		startedAt time.Time
		endedAt   *time.Time
		startCity string
		endCity   string
		startAddr string
		endAddr   string
		sLat      *float64
		sLon      *float64
		eLat      *float64
		eLon      *float64
	}
	var trips []tripCandidate
	for tRows.Next() {
		var tc tripCandidate
		if err := tRows.Scan(
			&tc.id, &tc.vehicleID, &tc.startedAt, &tc.endedAt,
			&tc.startCity, &tc.endCity, &tc.startAddr, &tc.endAddr,
			&tc.sLat, &tc.sLon, &tc.eLat, &tc.eLon,
		); err != nil {
			tRows.Close()
			return rep, err
		}
		trips = append(trips, tc)
	}
	tRows.Close()

	var rowErrs []error
	recordRowErr := func(op string, id int64, err error) {
		if err == nil {
			return
		}
		rep.Errors++
		slog.Warn(op+"_failed", "module", "reconciler", "id", id, "err", err.Error())
		rowErrs = append(rowErrs, err)
	}

	for _, tc := range trips {
		var sLat, sLon, eLat, eLon float64
		hasStart := tc.sLat != nil && tc.sLon != nil
		if hasStart {
			sLat, sLon = *tc.sLat, *tc.sLon
		} else {
			sLat, sLon, hasStart = r.lookupNearestTelemetryCoord(ctx, tc.vehicleID, tc.startedAt, 15*time.Minute)
		}

		hasEnd := tc.eLat != nil && tc.eLon != nil
		if hasEnd {
			eLat, eLon = *tc.eLat, *tc.eLon
		} else {
			endRef := tc.startedAt
			if tc.endedAt != nil && !tc.endedAt.IsZero() {
				endRef = *tc.endedAt
			}
			eLat, eLon, hasEnd = r.lookupNearestTelemetryCoord(ctx, tc.vehicleID, endRef, 15*time.Minute)
		}

		var sgID, egID *int64
		var sProv, sCity, sCode, sDist, sAddr string
		var eProv, eCity, eCode, eDist, eAddr string
		if hasStart {
			sgID = matchGeofenceID(sLat, sLon, fences)
			if adm, ok := geo.MatchAdminDivision(sLat, sLon, tc.startAddr); ok {
				sProv, sCity, sCode = adm.Province, adm.City, adm.Adcode
			}
			if dist, ok := geo.MatchAdminDistrict(sLat, sLon, sCity); ok {
				if sProv == "" {
					sProv = dist.Province
				}
				if sCity == "" {
					sCity = dist.City
				}
				sDist = dist.District
				if dist.Adcode != "" {
					sCode = dist.Adcode
				}
			}
			if addr, ok := cachedAddr(sLat, sLon); ok {
				if addr.Province != "" {
					sProv = addr.Province
				}
				if addr.City != "" {
					sCity = addr.City
				}
				if addr.District != "" {
					sDist = addr.District
				}
				if addr.ShortName != "" {
					sAddr = addr.ShortName
				}
			}
		}
		if sDist == "" {
			cityHint := sCity
			if cityHint == "" {
				cityHint = tc.startCity
			}
			if dist, ok := geo.MatchAdminDistrictByText(tc.startAddr, cityHint); ok {
				sDist = dist.District
				if sProv == "" {
					sProv = dist.Province
				}
				if sCity == "" {
					sCity = dist.City
				}
				if sCode == "" && dist.Adcode != "" {
					sCode = dist.Adcode
				}
			}
		}

		if hasEnd {
			egID = matchGeofenceID(eLat, eLon, fences)
			if adm, ok := geo.MatchAdminDivision(eLat, eLon, tc.endAddr); ok {
				eProv, eCity, eCode = adm.Province, adm.City, adm.Adcode
			}
			if dist, ok := geo.MatchAdminDistrict(eLat, eLon, eCity); ok {
				if eProv == "" {
					eProv = dist.Province
				}
				if eCity == "" {
					eCity = dist.City
				}
				eDist = dist.District
				if dist.Adcode != "" {
					eCode = dist.Adcode
				}
			}
			if addr, ok := cachedAddr(eLat, eLon); ok {
				if addr.Province != "" {
					eProv = addr.Province
				}
				if addr.City != "" {
					eCity = addr.City
				}
				if addr.District != "" {
					eDist = addr.District
				}
				if addr.ShortName != "" {
					eAddr = addr.ShortName
				}
			}
		}
		if eDist == "" {
			cityHint := eCity
			if cityHint == "" {
				cityHint = tc.endCity
			}
			if dist, ok := geo.MatchAdminDistrictByText(tc.endAddr, cityHint); ok {
				eDist = dist.District
				if eProv == "" {
					eProv = dist.Province
				}
				if eCity == "" {
					eCity = dist.City
				}
				if eCode == "" && dist.Adcode != "" {
					eCode = dist.Adcode
				}
			}
		}

		if sgID == nil && egID == nil &&
			sProv == "" && sCity == "" && sCode == "" && sDist == "" && sAddr == "" &&
			eProv == "" && eCity == "" && eCode == "" && eDist == "" && eAddr == "" {
			continue
		}

		tag, uerr := r.pool.Exec(ctx, `
			UPDATE core.trips
			SET start_geofence_id = COALESCE(start_geofence_id, $2::bigint),
			    end_geofence_id   = COALESCE(end_geofence_id, $3::bigint),
			    start_province    = COALESCE(NULLIF(start_province, ''), NULLIF($4::text, '')),
			    start_city        = COALESCE(NULLIF(start_city, ''), NULLIF($5::text, '')),
			    start_adcode      = COALESCE(NULLIF(start_adcode, ''), NULLIF($6::text, '')),
			    start_district    = COALESCE(NULLIF(start_district, ''), NULLIF($7::text, '')),
			    start_address     = COALESCE(NULLIF(start_address, ''), NULLIF($8::text, '')),
			    end_province      = COALESCE(NULLIF(end_province, ''), NULLIF($9::text, '')),
			    end_city          = COALESCE(NULLIF(end_city, ''), NULLIF($10::text, '')),
			    end_adcode        = COALESCE(NULLIF(end_adcode, ''), NULLIF($11::text, '')),
			    end_district      = COALESCE(NULLIF(end_district, ''), NULLIF($12::text, '')),
			    end_address       = COALESCE(NULLIF(end_address, ''), NULLIF($13::text, ''))
			WHERE id = $1
			  AND (
			      (start_geofence_id IS NULL AND $2::bigint IS NOT NULL) OR
			      (end_geofence_id IS NULL AND $3::bigint IS NOT NULL) OR
			      (COALESCE(start_province, '') = '' AND $4::text <> '') OR
			      (COALESCE(start_city, '') = '' AND $5::text <> '') OR
			      (COALESCE(start_adcode, '') = '' AND $6::text <> '') OR
			      (COALESCE(start_district, '') = '' AND $7::text <> '') OR
			      (COALESCE(start_address, '') = '' AND $8::text <> '') OR
			      (COALESCE(end_province, '') = '' AND $9::text <> '') OR
			      (COALESCE(end_city, '') = '' AND $10::text <> '') OR
			      (COALESCE(end_adcode, '') = '' AND $11::text <> '') OR
			      (COALESCE(end_district, '') = '' AND $12::text <> '') OR
			      (COALESCE(end_address, '') = '' AND $13::text <> '')
			  )`,
			tc.id, sgID, egID, sProv, sCity, sCode, sDist, sAddr, eProv, eCity, eCode, eDist, eAddr)
		if uerr != nil {
			recordRowErr("trip_enrichment_update", tc.id, uerr)
		} else if tag.RowsAffected() > 0 {
			rep.TripsEnriched++
		}
	}

	// 2. Enrich parking sessions with matched geofence_id.
	if len(fences) > 0 {
		pRows, err := r.pool.Query(ctx, `
			SELECT id, wgs84_lat, wgs84_lon
			FROM core.parking_sessions
			WHERE wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL`)
		if err != nil {
			return rep, err
		}
		type parkCoord struct {
			id       int64
			lat, lon float64
		}
		var parks []parkCoord
		for pRows.Next() {
			var p parkCoord
			if err := pRows.Scan(&p.id, &p.lat, &p.lon); err != nil {
				pRows.Close()
				return rep, err
			}
			parks = append(parks, p)
		}
		pRows.Close()

		for _, p := range parks {
			gid := matchGeofenceID(p.lat, p.lon, fences)
			if gid == nil {
				continue
			}
			tag, uerr := r.pool.Exec(ctx, `
				UPDATE core.parking_sessions
				SET geofence_id = $2::bigint
				WHERE id = $1 AND geofence_id IS DISTINCT FROM $2::bigint`, p.id, *gid)
			if uerr != nil {
				recordRowErr("parking_geofence_update", p.id, uerr)
			} else if tag.RowsAffected() > 0 {
				rep.ParkingEnriched++
			}
		}
	}

	// 3. Enrich charging sessions offline: backfill coords (telemetry -> prior trip end),
	//    match geofence, lookup cached location_name, and calculate TOU/annual-tier cost.
	type chargeRow struct {
		id            int64
		vehicleID     int64
		startedAt     time.Time
		endedAt       *time.Time
		durSec        int
		energyKWh     float64
		lat           *float64
		lon           *float64
		geofenceID    *int64
		locName       string
		hasManual     bool
		wallboxPlanID *int64
	}
	cRows, err := r.pool.Query(ctx, `
		SELECT c.id, c.vehicle_id, c.started_at, c.ended_at, COALESCE(c.duration_sec, 0),
		       COALESCE(c.energy_meter_kwh, c.energy_added_kwh, 0),
		       c.wgs84_lat, c.wgs84_lon, c.geofence_id, COALESCE(c.location_name, ''),
		       (c.manual_cost IS NOT NULL), hc.tariff_plan_id
		FROM core.charging_sessions c
		LEFT JOIN LATERAL (
			SELECT h.tariff_plan_id
			FROM core.home_charger_sessions hcs
			JOIN core.home_chargers h ON h.id = hcs.charger_id
			WHERE hcs.reconciled_charge_id = c.id
			LIMIT 1
		) hc ON TRUE
		ORDER BY c.started_at ASC, c.id ASC`)
	if err != nil {
		return rep, err
	}
	var charges []chargeRow
	for cRows.Next() {
		var c chargeRow
		if err := cRows.Scan(&c.id, &c.vehicleID, &c.startedAt, &c.endedAt, &c.durSec,
			&c.energyKWh, &c.lat, &c.lon, &c.geofenceID, &c.locName, &c.hasManual, &c.wallboxPlanID); err != nil {
			cRows.Close()
			return rep, err
		}
		charges = append(charges, c)
	}
	cRows.Close()

	// Batch load charging power samples once (eliminates per-session N+1 queries).
	samplesBySession := make(map[int64][]billing.PowerSample)
	if len(charges) > 0 {
		ids := make([]int64, 0, len(charges))
		for _, c := range charges {
			if c.energyKWh > 0 {
				ids = append(ids, c.id)
			}
		}
		if len(ids) > 0 {
			sRows, serr := r.pool.Query(ctx, `
				SELECT session_id, observed_at, power_kw
				FROM core.charging_samples
				WHERE session_id = ANY($1::bigint[]) AND power_kw IS NOT NULL
				ORDER BY session_id ASC, observed_at ASC`, ids)
			if serr != nil {
				recordRowErr("charging_samples_batch_load", 0, serr)
			} else {
				for sRows.Next() {
					var sid int64
					var ps billing.PowerSample
					if err := sRows.Scan(&sid, &ps.Timestamp, &ps.PowerKW); err == nil {
						samplesBySession[sid] = append(samplesBySession[sid], ps)
					}
				}
				if err := sRows.Err(); err != nil {
					recordRowErr("charging_samples_batch_scan", 0, err)
				}
				sRows.Close()
			}
		}
	}

	cumByPlan := make(map[int64]map[int]float64)

	for _, c := range charges {
		gid := c.geofenceID
		lat, lon := c.lat, c.lon
		hadCoords := lat != nil && lon != nil
		if !hadCoords {
			if tLat, tLon, ok := r.lookupNearestTelemetryCoord(ctx, c.vehicleID, c.startedAt, 30*time.Minute); ok {
				lat, lon = &tLat, &tLon
			}
		}
		if lat == nil || lon == nil {
			tripWinStart := c.startedAt.Add(-2 * time.Hour)
			tripWinEnd := c.startedAt.Add(15 * time.Minute)
			var pLat, pLon float64
			if err := r.pool.QueryRow(ctx, `
				SELECT tp.wgs84_lat, tp.wgs84_lon
				FROM core.trips tr
				JOIN LATERAL (
					SELECT wgs84_lat, wgs84_lon
					FROM core.trip_positions
					WHERE trip_id = tr.id
					ORDER BY observed_at DESC, id DESC
					LIMIT 1
				) tp ON TRUE
				WHERE tr.vehicle_id = $1
				  AND COALESCE(tr.ended_at, tr.started_at) BETWEEN $2 AND $3
				ORDER BY COALESCE(tr.ended_at, tr.started_at) DESC
				LIMIT 1`, c.vehicleID, tripWinStart, tripWinEnd).Scan(&pLat, &pLon); err == nil {
				lat, lon = &pLat, &pLon
			}
		}
		if lat != nil && lon != nil {
			var matched *int64
			if len(fences) > 0 {
				matched = matchGeofenceID(*lat, *lon, fences)
				if matched != nil {
					gid = matched
				}
			}
			newLoc := strings.TrimSpace(c.locName)
			if newLoc == "" {
				if addr, ok := cachedAddr(*lat, *lon); ok && addr.ShortName != "" {
					newLoc = addr.ShortName
				}
			}
			if !hadCoords || matched != nil || newLoc != strings.TrimSpace(c.locName) {
				tag, uerr := r.pool.Exec(ctx, `
					UPDATE core.charging_sessions
					SET geofence_id   = COALESCE($2::bigint, geofence_id),
					    wgs84_lat     = COALESCE(wgs84_lat, $3::double precision),
					    wgs84_lon     = COALESCE(wgs84_lon, $4::double precision),
					    location_name = COALESCE(NULLIF(location_name, ''), NULLIF($5::text, ''))
					WHERE id = $1
					  AND (
					      (geofence_id IS NULL AND $2::bigint IS NOT NULL) OR
					      (wgs84_lat IS NULL AND $3::double precision IS NOT NULL) OR
					      (COALESCE(location_name, '') = '' AND $5::text <> '')
					  )`, c.id, matched, *lat, *lon, newLoc)
				if uerr != nil {
					recordRowErr("charge_geofence_update", c.id, uerr)
				} else if tag.RowsAffected() > 0 {
					rep.ChargesGeofenced++
				}
			}
		}

		if c.energyKWh <= 0 {
			continue
		}
		planIDPtr := c.wallboxPlanID
		if planIDPtr == nil && gid != nil {
			planIDPtr = fencePlan[*gid]
		}
		if planIDPtr == nil {
			continue
		}
		plan, ok := planByID[*planIDPtr]
		if !ok || (len(plan.Periods) == 0 && len(plan.AnnualTiers) == 0) {
			continue
		}

		yearMap := cumByPlan[plan.ID]
		if yearMap == nil {
			yearMap = make(map[int]float64)
			cumByPlan[plan.ID] = yearMap
		}

		end := time.Time{}
		if c.endedAt != nil {
			end = *c.endedAt
		}
		// Manual-cost sessions still count toward annual cumulative kWh brackets
		// so subsequent auto-priced sessions enter the right tier without altering manual_cost.
		if c.hasManual {
			for _, seg := range splitChargeByYear(c.startedAt, end, c.durSec, c.energyKWh, samplesBySession[c.id], cstZone) {
				before, seen := yearMap[seg.year]
				if !seen && len(yearMap) == 0 {
					before = plan.AnnualTierBaseKWh
				}
				yearMap[seg.year] = before + seg.energyKWh
			}
			continue
		}

		bd, priced := ComputeChargeCostAcrossYears(c.startedAt, end, c.durSec, c.energyKWh, samplesBySession[c.id], plan, yearMap, cstZone)
		if !priced {
			continue
		}
		var bdJSON []byte
		if len(bd.AnnualTierSlices) > 0 {
			bdJSON, _ = json.Marshal(bd)
		} else {
			bdJSON, _ = json.Marshal(bd.Slices)
		}
		if _, uerr := r.pool.Exec(ctx, `
			UPDATE core.charging_sessions
			SET estimated_cost = $2::double precision,
			    cost_currency = $3::text,
			    cost_breakdown = $4::jsonb
			WHERE id = $1`, c.id, bd.TotalCost, plan.Currency, bdJSON); uerr != nil {
			recordRowErr("charge_cost_update", c.id, uerr)
		} else {
			rep.ChargesPriced++
		}
	}

	if perr := r.reconcileParkingSessions(ctx); perr != nil {
		recordRowErr("parking_reconcile", 0, perr)
	}

	return rep, errors.Join(rowErrs...)
}

// EnrichAddressesOnline performs Phase 2 bounded reverse-geocoding via Nominatim
// with a consecutive-failure circuit breaker so unreachable endpoints abort quickly.
func (r *PGRepo) EnrichAddressesOnline(ctx context.Context, maxRequests int) int {
	g := r.getGeocoder()
	if g == nil || maxRequests <= 0 {
		return 0
	}
	br := newNominatimBreaker(maxRequests, nominatimMaxConsecutiveErrs)
	updated := 0

	fetchOnline := func(lat, lon float64) (geo.ResolvedAddress, bool) {
		if cached, ok := r.lookupCachedAddress(ctx, lat, lon); ok {
			return cached, true
		}
		if !br.canCall() || ctx.Err() != nil {
			return geo.ResolvedAddress{}, false
		}
		br.consume()
		resolved, rerr := g.Reverse(ctx, lat, lon)
		if rerr != nil {
			slog.Warn("nominatim_reverse_failed", "module", "reconciler", "err", rerr.Error())
			if br.recordError() {
				slog.Warn("nominatim_circuit_open", "module", "reconciler", "consecutive_errors", br.consecutiveErrs)
			}
			return geo.ResolvedAddress{}, false
		}
		br.recordSuccess()
		r.upsertAddressCache(ctx, lat, lon, resolved)
		slog.Debug("nominatim_reverse_ok", "module", "reconciler", "district", resolved.District)
		return resolved, resolved.ShortName != "" || resolved.District != ""
	}

	tRows, err := r.pool.Query(ctx, `
		SELECT id
		FROM core.trips
		WHERE (end_address IS NULL OR end_address = '' OR start_address IS NULL OR start_address = '')
		  AND EXISTS (SELECT 1 FROM core.trip_positions tp WHERE tp.trip_id = core.trips.id)
		ORDER BY started_at DESC
		LIMIT $1`, maxRequests)
	if err == nil {
		var tripIDs []int64
		for tRows.Next() {
			var id int64
			if tRows.Scan(&id) == nil {
				tripIDs = append(tripIDs, id)
			}
		}
		tRows.Close()

		for _, tid := range tripIDs {
			if !br.canCall() || ctx.Err() != nil {
				break
			}
			var sLat, sLon, eLat, eLon float64
			errS := r.pool.QueryRow(ctx, `
				SELECT wgs84_lat, wgs84_lon FROM core.trip_positions
				WHERE trip_id = $1 ORDER BY observed_at ASC, id ASC LIMIT 1`, tid).Scan(&sLat, &sLon)
			errE := r.pool.QueryRow(ctx, `
				SELECT wgs84_lat, wgs84_lon FROM core.trip_positions
				WHERE trip_id = $1 ORDER BY observed_at DESC, id DESC LIMIT 1`, tid).Scan(&eLat, &eLon)
			var sProv, sCity, sDist, sAddr string
			var eProv, eCity, eDist, eAddr string
			if errS == nil && br.canCall() {
				if addr, ok := fetchOnline(sLat, sLon); ok {
					sProv, sCity, sDist, sAddr = addr.Province, addr.City, addr.District, addr.ShortName
				}
			}
			if errE == nil && br.canCall() {
				if addr, ok := fetchOnline(eLat, eLon); ok {
					eProv, eCity, eDist, eAddr = addr.Province, addr.City, addr.District, addr.ShortName
				}
			}
			if sProv == "" && sCity == "" && sDist == "" && sAddr == "" &&
				eProv == "" && eCity == "" && eDist == "" && eAddr == "" {
				continue
			}
			tag, uerr := r.pool.Exec(ctx, `
				UPDATE core.trips
				SET start_province = COALESCE(NULLIF(start_province, ''), NULLIF($2::text, '')),
				    start_city     = COALESCE(NULLIF(start_city, ''), NULLIF($3::text, '')),
				    start_district = COALESCE(NULLIF(start_district, ''), NULLIF($4::text, '')),
				    start_address  = COALESCE(NULLIF(start_address, ''), NULLIF($5::text, '')),
				    end_province   = COALESCE(NULLIF(end_province, ''), NULLIF($6::text, '')),
				    end_city       = COALESCE(NULLIF(end_city, ''), NULLIF($7::text, '')),
				    end_district   = COALESCE(NULLIF(end_district, ''), NULLIF($8::text, '')),
				    end_address    = COALESCE(NULLIF(end_address, ''), NULLIF($9::text, ''))
				WHERE id = $1`, tid, sProv, sCity, sDist, sAddr, eProv, eCity, eDist, eAddr)
			if uerr == nil && tag.RowsAffected() > 0 {
				updated++
			}
		}
	}

	if br.canCall() && ctx.Err() == nil {
		cRows, cerr := r.pool.Query(ctx, `
			SELECT id, wgs84_lat, wgs84_lon
			FROM core.charging_sessions
			WHERE wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL
			  AND (location_name IS NULL OR location_name = '')
			ORDER BY started_at DESC
			LIMIT 5`)
		if cerr == nil {
			type cCoord struct {
				id       int64
				lat, lon float64
			}
			var cList []cCoord
			for cRows.Next() {
				var c cCoord
				if cRows.Scan(&c.id, &c.lat, &c.lon) == nil {
					cList = append(cList, c)
				}
			}
			cRows.Close()
			for _, c := range cList {
				if !br.canCall() || ctx.Err() != nil {
					break
				}
				if addr, ok := fetchOnline(c.lat, c.lon); ok && addr.ShortName != "" {
					tag, uerr := r.pool.Exec(ctx, `
						UPDATE core.charging_sessions
						SET location_name = COALESCE(NULLIF(location_name, ''), NULLIF($2::text, ''))
						WHERE id = $1`, c.id, addr.ShortName)
					if uerr == nil && tag.RowsAffected() > 0 {
						updated++
					}
				}
			}
		}
	}
	return updated
}

// RecalculateEnrichment runs offline-first enrichment immediately followed by
// bounded Nominatim reverse-geocoding with a consecutive-failure circuit breaker.
func (r *PGRepo) RecalculateEnrichment(ctx context.Context) (EnrichmentReport, error) {
	rep, err := r.RecalculateOfflineEnrichment(ctx)
	if err != nil {
		return rep, err
	}
	r.EnrichAddressesOnline(ctx, 15)
	return rep, nil
}

// reconcileParkingSessions splits/closes parking rows that spanned a charging session,
// refreshes sleep_ratio from overlapping SleepPending/Suspended intervals, and fills
// energy_lost_kwh when battery capacity is known and SOC decreased.
func (r *PGRepo) reconcileParkingSessions(ctx context.Context) error {
	var errs []error
	// 1. Close any parking session that overlapped a charging session starting after it.
	if _, err := r.pool.Exec(ctx, `
		UPDATE core.parking_sessions p
		SET ended_at = ch.first_charge_at,
		    duration_sec = GREATEST(EXTRACT(EPOCH FROM (ch.first_charge_at - p.started_at))::int, 0),
		    end_soc = COALESCE(
		        (SELECT s.soc_percent FROM core.telemetry_samples s
		         WHERE s.vehicle_id = p.vehicle_id AND s.observed_at BETWEEN p.started_at AND ch.first_charge_at AND s.soc_percent IS NOT NULL
		         ORDER BY s.observed_at DESC LIMIT 1),
		        p.start_soc
		    ),
		    end_range_km = COALESCE(
		        (SELECT s.range_km FROM core.telemetry_samples s
		         WHERE s.vehicle_id = p.vehicle_id AND s.observed_at BETWEEN p.started_at AND ch.first_charge_at AND s.range_km IS NOT NULL
		         ORDER BY s.observed_at DESC LIMIT 1),
		        p.start_range_km
		    )
		FROM (
		    SELECT p2.id AS parking_id, MIN(c.started_at) AS first_charge_at
		    FROM core.parking_sessions p2
		    JOIN core.charging_sessions c
		      ON c.vehicle_id = p2.vehicle_id
		     AND c.started_at > p2.started_at
		     AND (p2.ended_at IS NULL OR c.started_at < p2.ended_at)
		    GROUP BY p2.id
		) ch
		WHERE p.id = ch.parking_id`); err != nil {
		errs = append(errs, err)
	}

	// 2. Compute sleep_ratio from overlapping Suspended/SleepPending state intervals.
	if _, err := r.pool.Exec(ctx, `
		UPDATE core.parking_sessions p
		SET sleep_ratio = LEAST(GREATEST(
		    COALESCE(sl.sleep_sec, 0)::double precision / NULLIF(GREATEST(COALESCE(p.duration_sec, EXTRACT(EPOCH FROM (COALESCE(p.ended_at, now()) - p.started_at))::int), 1), 0),
		    0.0
		), 1.0)
		FROM (
		    SELECT p2.id AS parking_id,
		           SUM(GREATEST(EXTRACT(EPOCH FROM (
		               LEAST(COALESCE(i.ended_at, now()), COALESCE(p2.ended_at, now())) -
		               GREATEST(i.started_at, p2.started_at)
		           )), 0)) AS sleep_sec
		    FROM core.parking_sessions p2
		    JOIN core.vehicle_state_intervals i
		      ON i.vehicle_id = p2.vehicle_id
		     AND i.collector_state IN ('Suspended', 'SleepPending')
		     AND i.started_at < COALESCE(p2.ended_at, now())
		     AND COALESCE(i.ended_at, now()) > p2.started_at
		    GROUP BY p2.id
		) sl
		WHERE p.id = sl.parking_id`); err != nil {
		errs = append(errs, err)
	}

	// 3. Estimate energy_lost_kwh when battery capacity is configured and SOC decreased.
	if _, err := r.pool.Exec(ctx, `
		UPDATE core.parking_sessions p
		SET energy_lost_kwh = ROUND((((p.start_soc - p.end_soc) / 100.0) * v.battery_capacity_kwh)::numeric, 2)
		FROM core.vehicles v
		WHERE v.id = p.vehicle_id
		  AND v.battery_capacity_kwh > 0
		  AND p.start_soc IS NOT NULL
		  AND p.end_soc IS NOT NULL
		  AND p.end_soc < p.start_soc`); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
