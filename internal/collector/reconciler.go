package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/provider/xiaomi"
	"github.com/mimate/mimate/internal/storage"
)

var cstZone = time.FixedZone("CST", 8*3600)

// BackfillReport summarizes a multi-month historical cloud backfill run.
type BackfillReport struct {
	Vehicles        int `json:"vehicles"`
	TripsSynced     int `json:"trips_synced"`
	ChargesSynced   int `json:"charges_synced"`
	WallboxSessions int `json:"wallbox_sessions"`
	PublicOrders    int `json:"public_orders"`
	Reconciled      int `json:"reconciled"`
}

// SyncHistoryOnce performs an idempotent cloud-history & ecosystem sync across
// all active accounts: vehicles, home wallbox chargers, public orders, inbox
// messages (read-only), trips/details/tracks, vehicle charges + 3-source
// reconciliation, hardware configs, maintenance plan, AD snapshot, OTA status,
// and parking photo metadata (no keys/URLs persisted).
func (r *Runner) SyncHistoryOnce(ctx context.Context) error {
	if !r.syncActive.CompareAndSwap(false, true) {
		slog.Debug("history_sync_coalesced", "module", "reconciler")
		return nil
	}
	defer r.syncActive.Store(false)
	accounts, err := r.store.ListActiveAccounts(ctx)
	if err != nil {
		return err
	}
	slog.Info("history_sync_start", "module", "reconciler", "accounts", len(accounts))
	for _, acct := range accounts {
		r.syncAccountHistory(ctx, acct)
	}
	rep, rerr := r.store.RecalculateEnrichment(ctx)
	if rerr != nil {
		slog.Warn("enrichment_recalc_failed", "module", "reconciler", "err", truncateErr(rerr.Error()))
	}
	slog.Info("history_sync_done",
		"module", "reconciler",
		"accounts", len(accounts),
		"trips_enriched", rep.TripsEnriched,
		"parking_enriched", rep.ParkingEnriched,
		"charges_geofenced", rep.ChargesGeofenced,
		"charges_priced", rep.ChargesPriced,
	)
	return nil
}

// BackfillHistory performs a deep idempotent multi-month backfill across all
// active accounts: paginates public supercharging orders, scans historical
// wallbox windows in 90-day chunks, iterates every available trip month and
// charging month range, and reconciles the charging ledger.
func (r *Runner) BackfillHistory(ctx context.Context) (BackfillReport, error) {
	var report BackfillReport
	if !r.syncActive.CompareAndSwap(false, true) {
		slog.Debug("history_backfill_coalesced", "module", "reconciler")
		return report, nil
	}
	defer r.syncActive.Store(false)
	accounts, err := r.store.ListActiveAccounts(ctx)
	if err != nil {
		return report, err
	}
	now := r.now()
	todayCST := now.In(cstZone)
	slog.Info("history_backfill_start", "module", "reconciler", "accounts", len(accounts))

	for _, acct := range accounts {
		// 1. Discover/refresh vehicles.
		var vehicles []provider.Vehicle
		if err := r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
			var lerr error
			vehicles, lerr = r.client.ListVehicles(ctx, sess)
			return lerr
		}); err != nil {
			continue
		}
		for _, v := range vehicles {
			_, _ = r.store.UpsertVehicle(ctx, acct.ID, v)
		}

		// 2. Paginate public supercharging orders (pageSize=20, max 25 pages).
		_ = r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
			for page := 1; page <= 25; page++ {
				orders, oerr := r.client.ListPublicChargeOrders(ctx, sess, page, 20)
				if oerr != nil {
					return oerr
				}
				if len(orders) == 0 {
					break
				}
				for _, o := range orders {
					if uerr := r.store.UpsertPublicChargeOrder(ctx, acct.ID, o); uerr == nil {
						report.PublicOrders++
					}
				}
				if len(orders) < 20 {
					break
				}
			}
			return nil
		})

		// 3. Scan home wallbox history in 90-day windows (up to ~2 years).
		_ = r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
			piles, perr := r.client.ListHomeChargers(ctx, sess)
			if perr != nil {
				return perr
			}
			for _, p := range piles {
				var statsPtr *provider.HomeChargerStats
				if st, serr := r.client.GetHomeChargerStats(ctx, sess, p.EquipmentID, now); serr == nil {
					statsPtr = &st
				}
				boundVID := ""
				if cars, cerr := r.client.ListHomeChargerVehicles(ctx, sess, p.EquipmentID); cerr == nil && len(cars) > 0 {
					boundVID = cars[0].VID
				}
				chargerID, uerr := r.store.UpsertHomeCharger(ctx, acct.ID, p, statsPtr, boundVID)
				if uerr != nil {
					continue
				}
				end := now
				emptyStreak := 0
				for w := 0; w < 8; w++ {
					start := end.AddDate(0, 0, -90)
					hist, herr := r.client.ListHomeChargerHistory(ctx, sess, p.EquipmentID, start, end)
					if herr != nil {
						break
					}
					if len(hist) == 0 {
						emptyStreak++
						if emptyStreak >= 2 {
							break
						}
					} else {
						emptyStreak = 0
						for _, h := range hist {
							if serr := r.store.UpsertHomeChargerSession(ctx, chargerID, h); serr == nil {
								report.WallboxSessions++
							}
						}
					}
					end = start
				}
			}
			return nil
		})

		// 4. Per-vehicle multi-month trip & charge backfill + ledger reconciliation.
		dbVehicles, verr := r.store.ListEnabledVehicles(ctx, acct.ID)
		if verr != nil {
			continue
		}
		for _, v := range dbVehicles {
			started := r.now()
			report.Vehicles++
			vTrips := 0
			vCharges := 0
			vReconciled := 0
			var firstErr error
			recordErr := func(e error) {
				if e != nil && firstErr == nil {
					firstErr = e
				}
			}

			seenTrips := make(map[string]bool)
			recordErr(r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
				yearMonths, merr := r.client.FetchTripMonths(ctx, sess, v.VID)
				if merr != nil {
					slog.Warn("fetch_trip_months_failed", "module", "reconciler", "vehicle_id", v.ID, "err", truncateErr(merr.Error()))
				}
				type ymKey struct{ y, m int }
				seenYM := make(map[ymKey]bool)
				var months []ymKey
				addYM := func(y, m int) {
					if y < 2020 || y > 2100 || m < 1 || m > 12 {
						return
					}
					k := ymKey{y, m}
					if !seenYM[k] {
						seenYM[k] = true
						months = append(months, k)
					}
				}
				// Always include current CST month and previous month: Xiaomi's
				// queryTripMonths omits the current in-progress month (e.g. Dec 1-15 gap).
				addYM(todayCST.Year(), int(todayCST.Month()))
				prevCST := todayCST.AddDate(0, -1, 0)
				addYM(prevCST.Year(), int(prevCST.Month()))
				for _, ym := range yearMonths {
					y, yerr := strconv.Atoi(ym.Year)
					if yerr != nil {
						continue
					}
					for _, ms := range ym.Months {
						if m, mparse := strconv.Atoi(ms); mparse == nil {
							addYM(y, m)
						}
					}
				}
				for _, ym := range months {
					y, m := ym.y, ym.m
					// Paginate backward through the entire month (avoiding 11/29-12/15 gaps).
					firstOfMonth := time.Date(y, time.Month(m), 1, 0, 0, 0, 0, cstZone)
					eom := time.Date(y, time.Month(m+1), 0, 23, 59, 59, 0, cstZone)
					if eom.After(todayCST) {
						eom = todayCST
					}
					cursor := eom
					for page := 0; page < 15 && !cursor.Before(firstOfMonth); page++ {
						trips, terr := r.client.ListTrips(ctx, sess, v.VID, cursor.Format("20060102"))
						if terr != nil {
							recordErr(terr)
							break
						}
						if len(trips) == 0 {
							break
						}
						newInBatch := 0
						var earliestCST time.Time
						for _, t := range trips {
							tCST := t.StartedAt.In(cstZone)
							if t.StartedAt.IsZero() && len(t.DayStr) == 8 {
								if parsed, perr := time.ParseInLocation("20060102", t.DayStr, cstZone); perr == nil {
									tCST = parsed
								}
							}
							if !tCST.IsZero() && (earliestCST.IsZero() || tCST.Before(earliestCST)) {
								earliestCST = tCST
							}
							if t.ExternalID != "" && seenTrips[t.ExternalID] {
								continue
							}
							if t.ExternalID != "" {
								seenTrips[t.ExternalID] = true
							}
							newInBatch++
							tripID, needsDetail, uerr := r.store.UpsertTrip(ctx, v.ID, t, nil)
							if uerr != nil {
								continue
							}
							vTrips++
							if needsDetail {
								if detail, derr := r.client.GetTripDetail(ctx, sess, v.VID, t.ExternalID); derr == nil {
									tripID, _, _ = r.store.UpsertTrip(ctx, v.ID, t, &detail)
								}
								if pts, perr := r.client.GetTripTrack(ctx, sess, v.VID, t.ExternalID); perr == nil && len(pts) > 0 {
									_ = r.store.ReplaceTripPositions(ctx, tripID, v.ID, pts)
								}
							}
						}
						if newInBatch == 0 || earliestCST.IsZero() || earliestCST.Before(firstOfMonth) {
							break
						}
						nextCursor := time.Date(earliestCST.Year(), earliestCST.Month(), earliestCST.Day(), 23, 59, 59, 0, cstZone).AddDate(0, 0, -1)
						if !nextCursor.Before(cursor) {
							nextCursor = cursor.AddDate(0, 0, -1)
						}
						cursor = nextCursor
					}
				}
				adToday, adMonth := r.syncMonthlyVehicleStats(ctx, sess, v.ID, v.VID, todayCST, true)
				_, _ = adToday, adMonth
				return nil
			}))

			seenCharges := make(map[string]bool)
			recordErr(r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
				rng, rerr := r.client.FetchChargeMonthRange(ctx, sess, v.VID)
				if rerr != nil {
					return rerr
				}
				if rng.BeginYear <= 0 || rng.BeginMonth <= 0 || rng.EndYear <= 0 || rng.EndMonth <= 0 {
					return nil
				}
				y, m := rng.BeginYear, rng.BeginMonth
				for i := 0; i < 120; i++ {
					if y > rng.EndYear || (y == rng.EndYear && m > rng.EndMonth) {
						break
					}
					monthStr := fmt.Sprintf("%04d%02d", y, m)
					charges, cerr := r.client.ListCharges(ctx, sess, v.VID, monthStr)
					if cerr != nil {
						recordErr(cerr)
					} else {
						for _, ch := range charges {
							if ch.ExternalID != "" && seenCharges[ch.ExternalID] {
								continue
							}
							if ch.ExternalID != "" {
								seenCharges[ch.ExternalID] = true
							}
							if _, uerr := r.store.UpsertChargeSession(ctx, v.ID, ch); uerr == nil {
								vCharges++
							}
						}
					}
					m++
					if m > 12 {
						m = 1
						y++
					}
				}
				return nil
			}))

			if recCnt, rerr := r.store.ReconcileChargingLedger(ctx, v.ID, acct.ID); rerr == nil {
				vReconciled = recCnt
			} else {
				recordErr(rerr)
			}

			report.TripsSynced += vTrips
			report.ChargesSynced += vCharges
			report.Reconciled += vReconciled

			finished := r.now()
			status := syncStatusForError(firstErr)
			httpCode := extractHTTPStatus(firstErr)
			errMsg := ""
			totalItems := vTrips + vCharges + vReconciled
			if firstErr != nil {
				errMsg = truncateErr(firstErr.Error())
			}
			vidCopy := v.ID
			_ = r.store.RecordSyncRun(ctx, storage.SyncRunRecord{
				VehicleID:    &vidCopy,
				Stream:       "history_backfill",
				Status:       status,
				HTTPStatus:   httpCode,
				LatencyMS:    int(finished.Sub(started).Milliseconds()),
				ItemsSynced:  totalItems,
				ErrorMessage: errMsg,
				StartedAt:    started,
				FinishedAt:   finished,
			})
			if firstErr != nil {
				slog.Warn("history_backfill_vehicle_done",
					"module", "reconciler",
					"vehicle_id", v.ID,
					"trips", vTrips,
					"charges", vCharges,
					"reconciled", vReconciled,
					"status", status,
					"latency_ms", int(finished.Sub(started).Milliseconds()),
					"err", errMsg,
				)
			} else {
				slog.Info("history_backfill_vehicle_done",
					"module", "reconciler",
					"vehicle_id", v.ID,
					"trips", vTrips,
					"charges", vCharges,
					"reconciled", vReconciled,
					"status", status,
					"latency_ms", int(finished.Sub(started).Milliseconds()),
				)
			}
		}
	}
	rep, rerr := r.store.RecalculateEnrichment(ctx)
	if rerr != nil {
		slog.Warn("enrichment_recalc_failed", "module", "reconciler", "err", truncateErr(rerr.Error()))
	}
	slog.Info("history_backfill_done",
		"module", "reconciler",
		"vehicles", report.Vehicles,
		"trips", report.TripsSynced,
		"charges", report.ChargesSynced,
		"wallbox_sessions", report.WallboxSessions,
		"public_orders", report.PublicOrders,
		"reconciled", report.Reconciled,
		"trips_enriched", rep.TripsEnriched,
		"charges_priced", rep.ChargesPriced,
	)
	return report, nil
}

func (r *Runner) syncAccountHistory(ctx context.Context, acct storage.AccountRecord) {
	now := r.now()

	// 1. Discover/refresh vehicles.
	var vehicles []provider.Vehicle
	if err := r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
		var lerr error
		vehicles, lerr = r.client.ListVehicles(ctx, sess)
		return lerr
	}); err != nil {
		if errors.Is(err, xiaomi.ErrUnauthorized) {
			_ = r.store.MarkAccountStatus(ctx, acct.ID, "auth_expired", truncateErr(err.Error()))
			r.notifyAuthStatus(ctx, acct.ID, false)
		}
		_ = r.store.RecordSyncRun(ctx, storage.SyncRunRecord{
			Stream:       "vehicles_discovery",
			Status:       syncStatusForError(err),
			HTTPStatus:   extractHTTPStatus(err),
			ErrorMessage: truncateErr(err.Error()),
			StartedAt:    now,
			FinishedAt:   r.now(),
		})
		slog.Warn("vehicles_discovery_failed", "module", "reconciler", "account_id", acct.ID, "http_status", extractHTTPStatus(err), "err", truncateErr(err.Error()))
		return
	}
	slog.Info("vehicles_discovery_ok", "module", "reconciler", "account_id", acct.ID, "vehicles", len(vehicles))
	_ = r.store.MarkAccountStatus(ctx, acct.ID, "active", "")
	for _, v := range vehicles {
		_, _ = r.store.UpsertVehicle(ctx, acct.ID, v)
	}

	// 2. Account-level home wallbox chargers & history.
	wallboxMonthKWh := make(map[string]float64)
	if werr := r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
		piles, err := r.client.ListHomeChargers(ctx, sess)
		if err != nil {
			return err
		}
		end := now
		start := end.AddDate(0, 0, -45)
		for _, p := range piles {
			var statsPtr *provider.HomeChargerStats
			if st, serr := r.client.GetHomeChargerStats(ctx, sess, p.EquipmentID, end); serr == nil {
				statsPtr = &st
			}
			boundVID := ""
			if cars, cerr := r.client.ListHomeChargerVehicles(ctx, sess, p.EquipmentID); cerr == nil && len(cars) > 0 {
				boundVID = cars[0].VID
			}
			if statsPtr != nil {
				wallboxMonthKWh[boundVID] = statsPtr.MonthKWh
			}
			chargerID, uerr := r.store.UpsertHomeCharger(ctx, acct.ID, p, statsPtr, boundVID)
			if uerr != nil {
				continue
			}
			if hist, herr := r.client.ListHomeChargerHistory(ctx, sess, p.EquipmentID, start, end); herr == nil {
				for _, h := range hist {
					_ = r.store.UpsertHomeChargerSession(ctx, chargerID, h)
				}
			}
		}
		return nil
	}); werr != nil {
		slog.Warn("account_history_substep_failed", "module", "reconciler", "account_id", acct.ID, "substep", "wallbox", "err", truncateErr(werr.Error()))
	}

	// 3. Account-level public supercharging orders.
	if oerr := r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
		orders, err := r.client.ListPublicChargeOrders(ctx, sess, 1, 20)
		if err != nil {
			return err
		}
		for _, o := range orders {
			_ = r.store.UpsertPublicChargeOrder(ctx, acct.ID, o)
		}
		return nil
	}); oerr != nil {
		slog.Warn("account_history_substep_failed", "module", "reconciler", "account_id", acct.ID, "substep", "public_orders", "err", truncateErr(oerr.Error()))
	}

	// 4. Read-only car inbox messages (NEVER calls readMessage).
	if ierr := r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
		msgs, err := r.client.ListInboxMessages(ctx, sess, "car", 20)
		if err != nil {
			return err
		}
		events := make([]storage.VehicleEventRecord, 0, len(msgs))
		for _, m := range msgs {
			events = append(events, storage.VehicleEventRecord{
				ExternalID: m.MsgID,
				Category:   m.GroupType,
				Title:      m.Title,
				Content:    m.Content,
				OccurredAt: m.Timestamp,
			})
		}
		_, err = r.store.UpsertVehicleEvents(ctx, nil, "inbox", events)
		return err
	}); ierr != nil {
		slog.Warn("account_history_substep_failed", "module", "reconciler", "account_id", acct.ID, "substep", "inbox", "err", truncateErr(ierr.Error()))
	}

	// 5. Per-vehicle cloud history & reconciliation.
	dbVehicles, err := r.store.ListEnabledVehicles(ctx, acct.ID)
	if err != nil {
		return
	}
	for _, v := range dbVehicles {
		if !r.scheduler.ShouldAllow(v.ID, engine.JobHistorySync, r.now()) {
			continue
		}
		var wbKWh *float64
		if val, ok := wallboxMonthKWh[v.VID]; ok {
			cp := val
			wbKWh = &cp
		} else if val, ok := wallboxMonthKWh[""]; ok {
			cp := val
			wbKWh = &cp
		}
		r.syncVehicleHistory(ctx, acct.ID, v, wbKWh)
	}
}

func (r *Runner) syncVehicleHistory(ctx context.Context, accountID int64, v storage.VehicleRecord, homeChargerMonthKWh *float64) {
	started := r.now()
	vidPtr := &v.ID
	synced := 0
	var firstErr error
	recordErr := func(substep string, err error) {
		if err != nil {
			slog.Warn("history_substep_failed", "module", "reconciler", "vehicle_id", v.ID, "substep", substep, "err", truncateErr(err.Error()))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	extras := CloudExtras{
		HomeChargerMonthKWh: homeChargerMonthKWh,
	}
	hasExtras := homeChargerMonthKWh != nil

	// Hardware configuration dictionary (sync once).
	if cur, err := r.store.GetSyncCursor(ctx, v.ID, "vehicle_configs_synced"); err == nil && cur == "" {
		recordErr("configs", r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
			cfgs, cerr := r.client.FetchVehicleConfigs(ctx, sess, v.VID)
			if cerr != nil {
				return cerr
			}
			if uerr := r.store.UpsertVehicleConfigs(ctx, v.ID, cfgs); uerr != nil {
				return uerr
			}
			synced += len(cfgs)
			return r.store.SetSyncCursor(ctx, v.ID, "vehicle_configs_synced", "1")
		}))
	}

	// Recent trips + details + tracks (paginate backward up to 5 pages to prevent gaps).
	recordErr("trips", r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		cursor := r.now().In(cstZone)
		seen := make(map[string]bool)
		for page := 0; page < 5; page++ {
			trips, terr := r.client.ListTrips(ctx, sess, v.VID, cursor.Format("20060102"))
			if terr != nil {
				return terr
			}
			if len(trips) == 0 {
				break
			}
			anyNew := false
			var earliestCST time.Time
			for _, t := range trips {
				tCST := t.StartedAt.In(cstZone)
				if t.StartedAt.IsZero() && len(t.DayStr) == 8 {
					if parsed, perr := time.ParseInLocation("20060102", t.DayStr, cstZone); perr == nil {
						tCST = parsed
					}
				}
				if !tCST.IsZero() && (earliestCST.IsZero() || tCST.Before(earliestCST)) {
					earliestCST = tCST
				}
				if t.ExternalID != "" && seen[t.ExternalID] {
					continue
				}
				if t.ExternalID != "" {
					seen[t.ExternalID] = true
				}
				tripID, needsDetail, uerr := r.store.UpsertTrip(ctx, v.ID, t, nil)
				if uerr != nil {
					continue
				}
				synced++
				nowUTC := r.now()
				if needsDetail && !t.EndedAt.IsZero() && nowUTC.Sub(t.EndedAt) <= 10*time.Minute {
					r.scheduler.WakeHint(v.ID, nowUTC)
				}
				if needsDetail {
					anyNew = true
					if detail, derr := r.client.GetTripDetail(ctx, sess, v.VID, t.ExternalID); derr == nil {
						tripID, _, _ = r.store.UpsertTrip(ctx, v.ID, t, &detail)
					}
					if pts, perr := r.client.GetTripTrack(ctx, sess, v.VID, t.ExternalID); perr == nil && len(pts) > 0 {
						_ = r.store.ReplaceTripPositions(ctx, tripID, v.ID, pts)
					}
				}
			}
			if !anyNew || earliestCST.IsZero() {
				break
			}
			nextCursor := time.Date(earliestCST.Year(), earliestCST.Month(), earliestCST.Day(), 23, 59, 59, 0, cstZone).AddDate(0, 0, -1)
			if !nextCursor.Before(cursor) {
				nextCursor = cursor.AddDate(0, 0, -1)
			}
			cursor = nextCursor
		}
		if adToday, adMonth := r.syncMonthlyVehicleStats(ctx, sess, v.ID, v.VID, r.now().In(cstZone), false); adToday != nil || adMonth != nil {
			extras.ADTodayKM = adToday
			extras.ADMonthKM = adMonth
			hasExtras = true
		}
		return nil
	}))

	// Official vehicle charging sessions + 3-source reconciliation.
	recordErr("charges", r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		charges, cerr := r.client.ListCharges(ctx, sess, v.VID, "")
		if cerr != nil {
			return cerr
		}
		for _, ch := range charges {
			if _, uerr := r.store.UpsertChargeSession(ctx, v.ID, ch); uerr == nil {
				synced++
				nowUTC := r.now()
				chEnd := ch.StartedAt.Add(time.Duration(ch.DurationSec) * time.Second)
				if nowUTC.Sub(ch.StartedAt) <= 15*time.Minute || nowUTC.Sub(chEnd) <= 15*time.Minute {
					r.scheduler.WakeHint(v.ID, nowUTC)
				}
			}
		}
		return nil
	}))
	if recCnt, rerr := r.store.ReconcileChargingLedger(ctx, v.ID, accountID); rerr == nil {
		synced += recCnt
	} else {
		recordErr("reconcile_ledger", rerr)
	}

	// Maintenance plan consumables.
	recordErr("maintenance", r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		items, merr := r.client.FetchMaintenancePlan(ctx, sess, v.VID)
		if merr != nil {
			return merr
		}
		synced += len(items)
		if len(items) > 0 {
			extras.Maintenance = items
			hasExtras = true
			for _, it := range items {
				if it.NeedMaintenance || it.RemainingPct < 5.0 {
					curKey := "maint_alert_" + it.Code
					if prev, _ := r.store.GetSyncCursor(ctx, v.ID, curKey); prev != "1" {
						r.emitEvent("maintenance_due", v.ID, map[string]interface{}{
							"code":          it.Code,
							"name":          it.Name,
							"remaining_pct": it.RemainingPct,
						})
						_ = r.store.SetSyncCursor(ctx, v.ID, curKey, "1")
					}
				}
			}
		}
		return r.store.UpsertMaintenanceItems(ctx, v.ID, items)
	}))

	// Assisted-driving summary snapshot.
	recordErr("ad", r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		ad, aerr := r.client.FetchADSummary(ctx, sess, v.VID)
		if aerr != nil {
			return aerr
		}
		synced++
		return r.store.UpsertADSummary(ctx, v.ID, ad)
	}))

	// Best-effort vehicle cellular traffic quota & sentry event totals for DB + MQTT extras.
	_ = r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		todayCST := r.now().In(cstZone)
		statDate := time.Date(todayCST.Year(), todayCST.Month(), todayCST.Day(), 0, 0, 0, 0, time.UTC)
		dailyRec := storage.VehicleDailyMetricsRecord{StatDate: statDate}
		hasDaily := false
		if quota, qerr := r.client.FetchTrafficQuota(ctx, sess, v.VID); qerr == nil {
			qcp := quota
			extras.Traffic = &qcp
			hasExtras = true
			surplus := qcp.Surplus
			total := qcp.Total
			dailyRec.TrafficPackage = qcp.PackageName
			dailyRec.TrafficSurplus = &surplus
			dailyRec.TrafficTotal = &total
			dailyRec.TrafficUnit = qcp.Unit
			hasDaily = true
		}
		if sentry, serr := r.client.FetchSentryEventTotal(ctx, sess, v.VID); serr == nil {
			scp := sentry
			extras.SentryEvents = &scp
			hasExtras = true
			dc := scp.DayCount
			tc := scp.TotalCount
			dailyRec.SentryDayCount = &dc
			dailyRec.SentryTotalCount = &tc
			hasDaily = true
			if scp.DayCount > 0 {
				today := todayCST.Format("2006-01-02")
				prev, _ := r.store.GetSyncCursor(ctx, v.ID, "sentry_day_count")
				prevCount := 0
				if pDate, pVal, ok := strings.Cut(prev, ":"); ok && pDate == today {
					prevCount, _ = strconv.Atoi(pVal)
				}
				if scp.DayCount > prevCount {
					r.emitEvent("sentry_event", v.ID, map[string]interface{}{
						"day_count":   scp.DayCount,
						"total_count": scp.TotalCount,
					})
					_ = r.store.SetSyncCursor(ctx, v.ID, "sentry_day_count", fmt.Sprintf("%s:%d", today, scp.DayCount))
				}
			}
		}
		if hasDaily {
			_ = r.store.UpsertVehicleDailyMetrics(ctx, v.ID, dailyRec)
		}
		return nil
	})

	// Zero-wake service reminders & equity/warranty packages (read-only storage; no extra push alerts).
	_ = r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		todayCST := r.now().In(cstZone)
		todayDate := time.Date(todayCST.Year(), todayCST.Month(), todayCST.Day(), 0, 0, 0, 0, time.UTC)
		if rems, rerr := r.client.ListServiceReminders(ctx, sess, v.VID); rerr == nil && len(rems) > 0 {
			_ = r.store.UpsertServiceReminders(ctx, v.ID, rems)
			synced += len(rems)
			var minDays *int
			for _, rem := range rems {
				if rem.DueAt.IsZero() {
					continue
				}
				dueCST := rem.DueAt.In(cstZone)
				dueDate := time.Date(dueCST.Year(), dueCST.Month(), dueCST.Day(), 0, 0, 0, 0, time.UTC)
				days := int(dueDate.Sub(todayDate).Hours() / 24)
				if days >= 0 && (minDays == nil || days < *minDays) {
					d := days
					minDays = &d
				}
			}
			if minDays != nil {
				extras.NextReminderDays = minDays
				hasExtras = true
			}
		}
		if eqs, eerr := r.client.ListEquityPackages(ctx, sess, v.VID); eerr == nil && len(eqs) > 0 {
			_ = r.store.UpsertEquityPackages(ctx, v.ID, eqs)
			synced += len(eqs)
		}
		return nil
	})

	// OTA version & change event logging.
	recordErr("ota", r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		ota, oerr := r.client.FetchOTADetails(ctx, sess, v.VID)
		if oerr != nil {
			return oerr
		}
		if ota.DisplayVersion != "" {
			ocp := ota
			extras.OTA = &ocp
			hasExtras = true
			_ = r.store.UpsertSoftwareUpdate(ctx, v.ID, ota.DisplayVersion, ota.ShortDescription, r.now())
		}
		prevVer, _ := r.store.GetSyncCursor(ctx, v.ID, "ota_version")
		if ota.DisplayVersion != "" && ota.DisplayVersion != prevVer {
			ev := storage.VehicleEventRecord{
				ExternalID: fmt.Sprintf("ota:%d:%s", v.ID, ota.DisplayVersion),
				Category:   "ota_update",
				Title:      "OTA " + ota.DisplayVersion,
				Content:    ota.ShortDescription,
				OccurredAt: r.now(),
			}
			_, _ = r.store.UpsertVehicleEvents(ctx, vidPtr, "ota", []storage.VehicleEventRecord{ev})
			_ = r.store.SetSyncCursor(ctx, v.ID, "ota_version", ota.DisplayVersion)
			r.emitEvent("ota_update", v.ID, map[string]interface{}{
				"version": ota.DisplayVersion,
				"summary": ota.ShortDescription,
			})
			synced++
		}
		return nil
	}))

	// Cloud-cached parking photo metadata only (secretKey & signed URL never saved).
	// If an OnCloudExtras hook is configured and a new OVERHEAD photo appears,
	// decrypt it once in-memory and push the JPEG bytes downstream.
	recordErr("photos", r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		photos, perr := r.client.FetchParkingPhotos(ctx, sess, v.VID)
		if perr != nil {
			return perr
		}
		cnt, uerr := r.store.UpsertParkingPhotoMeta(ctx, v.ID, photos)
		synced += cnt
		if r.cfg.OnCloudExtras != nil {
			lastObj, _ := r.store.GetSyncCursor(ctx, v.ID, "last_overhead_photo")
			for _, p := range photos {
				if p.PictureType != "OVERHEAD" || p.ObjectName == "" || p.ObjectName == lastObj {
					continue
				}
				if jpegBytes, derr := r.client.DownloadAndDecryptParkingPhoto(ctx, p); derr == nil && len(jpegBytes) > 0 {
					extras.OverheadPhotoJPEG = jpegBytes
					hasExtras = true
					_ = r.store.SetSyncCursor(ctx, v.ID, "last_overhead_photo", p.ObjectName)
				}
				break
			}
		}
		return uerr
	}))

	if r.cfg.OnCloudExtras != nil && hasExtras {
		r.cfg.OnCloudExtras(v, extras)
	}

	finished := r.now()
	status := syncStatusForError(firstErr)
	httpCode := extractHTTPStatus(firstErr)
	errMsg := ""
	if firstErr != nil {
		errMsg = truncateErr(firstErr.Error())
	}
	_ = r.store.RecordSyncRun(ctx, storage.SyncRunRecord{
		VehicleID:    vidPtr,
		Stream:       "history_sync",
		Status:       status,
		HTTPStatus:   httpCode,
		LatencyMS:    int(finished.Sub(started).Milliseconds()),
		ItemsSynced:  synced,
		ErrorMessage: errMsg,
		StartedAt:    started,
		FinishedAt:   finished,
	})
	if firstErr != nil {
		slog.Warn("vehicle_history_sync_done",
			"module", "reconciler",
			"vehicle_id", v.ID,
			"items_synced", synced,
			"status", status,
			"latency_ms", int(finished.Sub(started).Milliseconds()),
			"err", errMsg,
		)
	} else {
		slog.Info("vehicle_history_sync_done",
			"module", "reconciler",
			"vehicle_id", v.ID,
			"items_synced", synced,
			"status", status,
			"latency_ms", int(finished.Sub(started).Milliseconds()),
		)
	}
}

// parseADDayDate parses Xiaomi AD period daily labels ("12.02", "12-02", "2026.12.02",
// or "2026-12-02") into a UTC calendar date, handling Dec->Jan year boundaries relative to todayCST.
func parseADDayDate(raw string, todayCST time.Time) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	s = strings.ReplaceAll(s, "-", ".")
	parts := strings.Split(s, ".")
	switch len(parts) {
	case 3:
		y, yErr := strconv.Atoi(parts[0])
		m, mErr := strconv.Atoi(parts[1])
		d, dErr := strconv.Atoi(parts[2])
		if yErr != nil || mErr != nil || dErr != nil || y < 2020 || y > 2100 || m < 1 || m > 12 || d < 1 || d > 31 {
			return time.Time{}, false
		}
		cand := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if cand.Month() != time.Month(m) || cand.Day() != d {
			return time.Time{}, false
		}
		return cand, true
	case 2:
		m, mErr := strconv.Atoi(parts[0])
		d, dErr := strconv.Atoi(parts[1])
		if mErr != nil || dErr != nil || m < 1 || m > 12 || d < 1 || d > 31 {
			return time.Time{}, false
		}
		todayDate := time.Date(todayCST.Year(), todayCST.Month(), todayCST.Day(), 0, 0, 0, 0, time.UTC)
		cand := time.Date(todayCST.Year(), time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if cand.After(todayDate.AddDate(0, 0, 7)) {
			cand = time.Date(todayCST.Year()-1, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		}
		if cand.Month() != time.Month(m) || cand.Day() != d {
			return time.Time{}, false
		}
		return cand, true
	default:
		return time.Time{}, false
	}
}

// syncMonthlyVehicleStats pulls authoritative monthly mileage, assisted-driving
// totals, monthly energy breakdown, and 30-day daily AD mileage into storage.
// It returns today's AD km and the current CST month's AD km when available.
func (r *Runner) syncMonthlyVehicleStats(ctx context.Context, sess provider.ServiceSession, vehicleID int64, vid string, todayCST time.Time, fullYear bool) (*float64, *float64) {
	monthsBack := 2
	if fullYear {
		monthsBack = 12
	}
	for i := 0; i < monthsBack; i++ {
		target := time.Date(todayCST.Year(), todayCST.Month(), 1, 0, 0, 0, 0, cstZone).AddDate(0, -i, 0)
		mQuery := target.Format("200601")
		mLabel := target.Format("2006-01")
		ms, err := r.client.FetchTripMonthStats(ctx, sess, vid, mQuery)
		if err != nil {
			continue
		}
		hasBreakdown := ms.DrivingEnergyPct > 0 || ms.TempCtrlEnergyPct > 0 || ms.DeviceEnergyPct > 0 || ms.OtherEnergyPct > 0
		if ms.TotalMileageKM > 0 || ms.ADMileageKM > 0 || ms.TotalEnergyKWh > 0 || hasBreakdown {
			mDist := ms.TotalMileageKM
			mAD := ms.ADMileageKM
			mHNOA := ms.HNOAMileageKM
			mCNOA := ms.CNOAMileageKM
			mEng := ms.TotalEnergyKWh
			mAvg := ms.AvgEnergyPer100KM
			rec := storage.MonthlyVehicleStatsRecord{
				MonthStart:        target.UTC(),
				MonthLabel:        mLabel,
				OfficialMileageKM: &mDist,
				OfficialADKM:      &mAD,
				HNOAKM:            &mHNOA,
				CNOAKM:            &mCNOA,
				TotalEnergyKWh:    &mEng,
				AvgConsumption:    &mAvg,
			}
			if hasBreakdown {
				dp, tp, dvp, op := ms.DrivingEnergyPct, ms.TempCtrlEnergyPct, ms.DeviceEnergyPct, ms.OtherEnergyPct
				rec.DrivingEnergyPct = &dp
				rec.TempCtrlEnergyPct = &tp
				rec.DeviceEnergyPct = &dvp
				rec.OtherEnergyPct = &op
			}
			_ = r.store.UpsertMonthlyVehicleStats(ctx, vehicleID, rec)
		}
	}

	adp, err := r.client.FetchADPeriodData(ctx, sess, vid)
	if err != nil {
		return nil, nil
	}
	for _, it := range adp.MonthData {
		parts := strings.Split(strings.TrimSpace(it.Date), ".")
		if len(parts) != 2 {
			continue
		}
		y, yErr := strconv.Atoi(parts[0])
		m, mErr := strconv.Atoi(parts[1])
		if yErr != nil || mErr != nil || y < 2020 || m < 1 || m > 12 {
			continue
		}
		msStart := time.Date(y, time.Month(m), 1, 0, 0, 0, 0, cstZone)
		mLabel := fmt.Sprintf("%04d-%02d", y, m)
		tot := it.TotalMileageKM
		ad := it.ADMileageKM
		if tot > 0 || ad > 0 {
			_ = r.store.UpsertMonthlyVehicleStats(ctx, vehicleID, storage.MonthlyVehicleStatsRecord{
				MonthStart:        msStart.UTC(),
				MonthLabel:        mLabel,
				OfficialMileageKM: &tot,
				OfficialADKM:      &ad,
			})
		}
	}

	var daily []storage.DailyADRecord
	var curTot, curAD float64
	var todayADPtr, monthADPtr *float64
	todayKey := todayCST.Format("2006-01-02")
	for _, d := range adp.DayData {
		statDate, ok := parseADDayDate(d.Date, todayCST)
		if !ok {
			continue
		}
		total := d.TotalMileageKM
		if total == 0 && (d.HumanMileageKM > 0 || d.ADMileageKM > 0) {
			total = d.HumanMileageKM + d.ADMileageKM
		}
		daily = append(daily, storage.DailyADRecord{
			StatDate:       statDate,
			HumanMileageKM: d.HumanMileageKM,
			ADMileageKM:    d.ADMileageKM,
			TotalMileageKM: total,
			ADMileagePct:   d.ADMileagePct,
		})
		if statDate.Format("2006-01-02") == todayKey {
			v := d.ADMileageKM
			todayADPtr = &v
		}
		if statDate.Year() == todayCST.Year() && statDate.Month() == todayCST.Month() {
			curTot += total
			curAD += d.ADMileageKM
		}
	}
	if len(daily) > 0 {
		_ = r.store.UpsertDailyADStats(ctx, vehicleID, daily)
	}
	if curTot > 0 || curAD > 0 {
		msStart := time.Date(todayCST.Year(), todayCST.Month(), 1, 0, 0, 0, 0, cstZone)
		mLabel := todayCST.Format("2006-01")
		_ = r.store.UpsertMonthlyVehicleStats(ctx, vehicleID, storage.MonthlyVehicleStatsRecord{
			MonthStart:        msStart.UTC(),
			MonthLabel:        mLabel,
			OfficialMileageKM: &curTot,
			OfficialADKM:      &curAD,
		})
		v := curAD
		monthADPtr = &v
	}
	return todayADPtr, monthADPtr
}

// Helper kept for compile-time reference to time.
var _ = time.Second
