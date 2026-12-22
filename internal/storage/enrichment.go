package storage

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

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
	if len(calcSamples) < 2 {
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
	if err != nil {
		return billing.CostBreakdown{}, false
	}
	return bd, true
}

// resolveAddress looks up a ~110m WGS-84 grid cell in core.addresses first, and
// falls back to the configured rate-limited Nominatim client within budget.
func (r *PGRepo) resolveAddress(ctx context.Context, lat, lon float64, budget *int) (geo.ResolvedAddress, bool) {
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
	if err == nil && cached.ShortName != "" {
		return cached, true
	}

	g := r.getGeocoder()
	if g == nil || budget == nil || *budget <= 0 {
		return geo.ResolvedAddress{}, false
	}
	*budget--
	resolved, rerr := g.Reverse(ctx, lat, lon)
	if rerr != nil {
		slog.Warn("nominatim_reverse_failed", "module", "reconciler", "err", rerr.Error())
		return geo.ResolvedAddress{}, false
	}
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
	slog.Debug("nominatim_reverse_ok", "module", "reconciler", "district", resolved.District)
	return resolved, resolved.ShortName != "" || resolved.District != ""
}

// RecalculateEnrichment tags historical trips, parking sessions, and charging sessions
// with configured geofences, offline China province/city divisions, cached OSM Nominatim
// district/street addresses, and piecewise TOU electricity costs (leaving user/bill manual_cost untouched).
func (r *PGRepo) RecalculateEnrichment(ctx context.Context) (EnrichmentReport, error) {
	_, _ = r.RepairGCJ02CloudHistoryOnce(ctx)
	var rep EnrichmentReport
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

	geocoderBudget := 25
	hasGeocoder := r.getGeocoder() != nil

	// 1. Enrich trips missing geofence, city, district, or (when geocoder enabled) street/district address.
	tRows, err := r.pool.Query(ctx, `
		SELECT id
		FROM core.trips
		WHERE ($1::boolean AND (start_geofence_id IS NULL OR end_geofence_id IS NULL))
		   OR end_city IS NULL OR end_city = ''
		   OR end_district IS NULL OR end_district = ''
		   OR start_district IS NULL OR start_district = ''
		   OR ($2::boolean AND (end_address IS NULL OR end_address = '' OR start_address IS NULL OR start_address = ''))
		ORDER BY started_at DESC`, len(fences) > 0, hasGeocoder)
	if err != nil {
		return rep, err
	}
	var tripIDs []int64
	for tRows.Next() {
		var id int64
		if err := tRows.Scan(&id); err != nil {
			tRows.Close()
			return rep, err
		}
		tripIDs = append(tripIDs, id)
	}
	tRows.Close()

	for _, tid := range tripIDs {
		var sLat, sLon, eLat, eLon float64
		errS := r.pool.QueryRow(ctx, `
			SELECT wgs84_lat, wgs84_lon FROM core.trip_positions
			WHERE trip_id = $1 ORDER BY observed_at ASC, id ASC LIMIT 1`, tid).Scan(&sLat, &sLon)
		errE := r.pool.QueryRow(ctx, `
			SELECT wgs84_lat, wgs84_lon FROM core.trip_positions
			WHERE trip_id = $1 ORDER BY observed_at DESC, id DESC LIMIT 1`, tid).Scan(&eLat, &eLon)
		if errors.Is(errS, pgx.ErrNoRows) && errors.Is(errE, pgx.ErrNoRows) {
			continue
		}
		var sgID, egID *int64
		var sProv, sCity, sCode, sDist, sAddr string
		var eProv, eCity, eCode, eDist, eAddr string
		if errS == nil {
			sgID = matchGeofenceID(sLat, sLon, fences)
			if adm, ok := geo.MatchAdminDivision(sLat, sLon, ""); ok {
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
			if addr, ok := r.resolveAddress(ctx, sLat, sLon, &geocoderBudget); ok {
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
		if errE == nil {
			egID = matchGeofenceID(eLat, eLon, fences)
			if adm, ok := geo.MatchAdminDivision(eLat, eLon, ""); ok {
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
			if addr, ok := r.resolveAddress(ctx, eLat, eLon, &geocoderBudget); ok {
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
		tag, uerr := r.pool.Exec(ctx, `
			UPDATE core.trips
			SET start_geofence_id = COALESCE(start_geofence_id, $2),
			    end_geofence_id   = COALESCE(end_geofence_id, $3),
			    start_province    = COALESCE(NULLIF(start_province, ''), NULLIF($4, '')),
			    start_city        = COALESCE(NULLIF(start_city, ''), NULLIF($5, '')),
			    start_adcode      = COALESCE(NULLIF(start_adcode, ''), NULLIF($6, '')),
			    start_district    = COALESCE(NULLIF(start_district, ''), NULLIF($7, '')),
			    start_address     = COALESCE(NULLIF(start_address, ''), NULLIF($8, '')),
			    end_province      = COALESCE(NULLIF(end_province, ''), NULLIF($9, '')),
			    end_city          = COALESCE(NULLIF(end_city, ''), NULLIF($10, '')),
			    end_adcode        = COALESCE(NULLIF(end_adcode, ''), NULLIF($11, '')),
			    end_district      = COALESCE(NULLIF(end_district, ''), NULLIF($12, '')),
			    end_address       = COALESCE(NULLIF(end_address, ''), NULLIF($13, ''))
			WHERE id = $1
			  AND (
			      (start_geofence_id IS NULL AND $2 IS NOT NULL) OR
			      (end_geofence_id IS NULL AND $3 IS NOT NULL) OR
			      (COALESCE(start_province, '') = '' AND $4 <> '') OR
			      (COALESCE(start_city, '') = '' AND $5 <> '') OR
			      (COALESCE(start_adcode, '') = '' AND $6 <> '') OR
			      (COALESCE(start_district, '') = '' AND $7 <> '') OR
			      (COALESCE(start_address, '') = '' AND $8 <> '') OR
			      (COALESCE(end_province, '') = '' AND $9 <> '') OR
			      (COALESCE(end_city, '') = '' AND $10 <> '') OR
			      (COALESCE(end_adcode, '') = '' AND $11 <> '') OR
			      (COALESCE(end_district, '') = '' AND $12 <> '') OR
			      (COALESCE(end_address, '') = '' AND $13 <> '')
			  )`,
			tid, sgID, egID, sProv, sCity, sCode, sDist, sAddr, eProv, eCity, eCode, eDist, eAddr)
		if uerr == nil && tag.RowsAffected() > 0 {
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
			if _, uerr := r.pool.Exec(ctx, `
				UPDATE core.parking_sessions
				SET geofence_id = $2
				WHERE id = $1 AND geofence_id IS DISTINCT FROM $2`, p.id, *gid); uerr == nil {
				rep.ParkingEnriched++
			}
		}
	}

	// 3. Enrich charging sessions: backfill coords (telemetry -> prior trip end),
	//    match geofence, reverse-geocode missing location_name, and calculate TOU cost.
	type chargeRow struct {
		id              int64
		vehicleID       int64
		startedAt       time.Time
		endedAt         *time.Time
		durSec          int
		energyKWh       float64
		lat             *float64
		lon             *float64
		geofenceID      *int64
		locName         string
		hasManual       bool
		wallboxPlanID   *int64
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

	type planYearKey struct {
		planID int64
		year   int
	}
	cumKWh := make(map[planYearKey]float64)

	for _, c := range charges {
		gid := c.geofenceID
		lat, lon := c.lat, c.lon
		hadCoords := lat != nil && lon != nil
		if !hadCoords {
			winStart := c.startedAt.Add(-30 * time.Minute)
			winEnd := c.startedAt.Add(30 * time.Minute)
			var tLat, tLon float64
			if err := r.pool.QueryRow(ctx, `
				SELECT wgs84_lat, wgs84_lon
				FROM core.telemetry_samples
				WHERE vehicle_id = $1
				  AND wgs84_lat IS NOT NULL AND wgs84_lon IS NOT NULL
				  AND observed_at BETWEEN $2 AND $3
				ORDER BY ABS(EXTRACT(EPOCH FROM (observed_at - $4::timestamptz)))
				LIMIT 1`, c.vehicleID, winStart, winEnd, c.startedAt).Scan(&tLat, &tLon); err == nil {
				lat, lon = &tLat, &tLon
			}
		}
		// Fallback for historical cloud charging sessions: find the last GPS point of
		// the most recent trip ending within [started_at - 2h, started_at + 15m].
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
				if addr, ok := r.resolveAddress(ctx, *lat, *lon, &geocoderBudget); ok && addr.ShortName != "" {
					newLoc = addr.ShortName
				}
			}
			if !hadCoords || matched != nil || newLoc != strings.TrimSpace(c.locName) {
				tag, uerr := r.pool.Exec(ctx, `
					UPDATE core.charging_sessions
					SET geofence_id   = COALESCE($2, geofence_id),
					    wgs84_lat     = COALESCE(wgs84_lat, $3),
					    wgs84_lon     = COALESCE(wgs84_lon, $4),
					    location_name = COALESCE(NULLIF(location_name, ''), NULLIF($5, ''))
					WHERE id = $1
					  AND (
					      (geofence_id IS NULL AND $2 IS NOT NULL) OR
					      (wgs84_lat IS NULL AND $3 IS NOT NULL) OR
					      (COALESCE(location_name, '') = '' AND $5 <> '')
					  )`, c.id, matched, *lat, *lon, newLoc)
				if uerr == nil && tag.RowsAffected() > 0 {
					rep.ChargesGeofenced++
				}
			}
		}

		if c.hasManual || c.energyKWh <= 0 {
			continue
		}
		// Priority: direct wallbox charger tariff binding > matched geofence tariff binding.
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

		// Load live charging power samples if present.
		sRows, serr := r.pool.Query(ctx, `
			SELECT observed_at, power_kw
			FROM core.charging_samples
			WHERE session_id = $1 AND power_kw IS NOT NULL
			ORDER BY observed_at ASC`, c.id)
		var samples []billing.PowerSample
		if serr == nil {
			for sRows.Next() {
				var ps billing.PowerSample
				if err := sRows.Scan(&ps.Timestamp, &ps.PowerKW); err == nil {
					samples = append(samples, ps)
				}
			}
			sRows.Close()
		}

		end := time.Time{}
		if c.endedAt != nil {
			end = *c.endedAt
		}
		pyKey := planYearKey{planID: plan.ID, year: c.startedAt.In(cstZone).Year()}
		beforeKWh, seen := cumKWh[pyKey]
		if !seen {
			beforeKWh = plan.AnnualTierBaseKWh
		}
		bd, priced := ComputeChargeCost(c.startedAt, end, c.durSec, c.energyKWh, samples, plan, beforeKWh, cstZone)
		cumKWh[pyKey] = beforeKWh + c.energyKWh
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
			SET estimated_cost = $2,
			    cost_currency = $3,
			    cost_breakdown = $4
			WHERE id = $1`, c.id, bd.TotalCost, plan.Currency, bdJSON); uerr == nil {
			rep.ChargesPriced++
		}
	}

	r.reconcileParkingSessions(ctx)

	return rep, nil
}

// reconcileParkingSessions splits/closes parking rows that spanned a charging session,
// refreshes sleep_ratio from overlapping SleepPending/Suspended intervals, and fills
// energy_lost_kwh when battery capacity is known and SOC decreased.
func (r *PGRepo) reconcileParkingSessions(ctx context.Context) {
	// 1. Close any parking session that overlapped a charging session starting after it.
	_, _ = r.pool.Exec(ctx, `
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
		WHERE p.id = ch.parking_id`)

	// 2. Compute sleep_ratio from overlapping Suspended/SleepPending state intervals.
	_, _ = r.pool.Exec(ctx, `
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
		WHERE p.id = sl.parking_id`)

	// 3. Estimate energy_lost_kwh when battery capacity is configured and SOC decreased.
	_, _ = r.pool.Exec(ctx, `
		UPDATE core.parking_sessions p
		SET energy_lost_kwh = ROUND((((p.start_soc - p.end_soc) / 100.0) * v.battery_capacity_kwh)::numeric, 2)
		FROM core.vehicles v
		WHERE v.id = p.vehicle_id
		  AND v.battery_capacity_kwh > 0
		  AND p.start_soc IS NOT NULL
		  AND p.end_soc IS NOT NULL
		  AND p.end_soc < p.start_soc`)
}
