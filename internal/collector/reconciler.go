package collector

import (
	"context"
	"fmt"
	"time"

	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/storage"
)

// SyncHistoryOnce performs an idempotent cloud-history & ecosystem sync across
// all active accounts: vehicles, home wallbox chargers, public orders, inbox
// messages (read-only), trips/details/tracks, vehicle charges + 3-source
// reconciliation, hardware configs, maintenance plan, AD snapshot, OTA status,
// and parking photo metadata (no keys/URLs persisted).
func (r *Runner) SyncHistoryOnce(ctx context.Context) error {
	accounts, err := r.store.ListActiveAccounts(ctx)
	if err != nil {
		return err
	}
	for _, acct := range accounts {
		r.syncAccountHistory(ctx, acct)
	}
	return nil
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
		_ = r.store.RecordSyncRun(ctx, storage.SyncRunRecord{
			Stream:       "vehicles_discovery",
			Status:       "error",
			ErrorMessage: truncateErr(err.Error()),
			StartedAt:    now,
			FinishedAt:   r.now(),
		})
		return
	}
	for _, v := range vehicles {
		_, _ = r.store.UpsertVehicle(ctx, acct.ID, v)
	}

	// 2. Account-level home wallbox chargers & history.
	_ = r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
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
	})

	// 3. Account-level public supercharging orders.
	_ = r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
		orders, err := r.client.ListPublicChargeOrders(ctx, sess, 1, 20)
		if err != nil {
			return err
		}
		for _, o := range orders {
			_ = r.store.UpsertPublicChargeOrder(ctx, acct.ID, o)
		}
		return nil
	})

	// 4. Read-only car inbox messages (NEVER calls readMessage).
	_ = r.withSessionRetry(ctx, acct.ID, func(sess provider.ServiceSession) error {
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
	})

	// 5. Per-vehicle cloud history & reconciliation.
	dbVehicles, err := r.store.ListEnabledVehicles(ctx, acct.ID)
	if err != nil {
		return
	}
	for _, v := range dbVehicles {
		if !r.scheduler.ShouldAllow(v.ID, engine.JobHistorySync, r.now()) {
			continue
		}
		r.syncVehicleHistory(ctx, acct.ID, v)
	}
}

func (r *Runner) syncVehicleHistory(ctx context.Context, accountID int64, v storage.VehicleRecord) {
	started := r.now()
	vidPtr := &v.ID
	synced := 0
	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// Hardware configuration dictionary (sync once).
	if cur, err := r.store.GetSyncCursor(ctx, v.ID, "vehicle_configs_synced"); err == nil && cur == "" {
		recordErr(r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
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

	// Recent trips + details + tracks (idempotent).
	recordErr(r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		trips, terr := r.client.ListTrips(ctx, sess, v.VID, "")
		if terr != nil {
			return terr
		}
		for _, t := range trips {
			tripID, needsDetail, uerr := r.store.UpsertTrip(ctx, v.ID, t, nil)
			if uerr != nil {
				continue
			}
			synced++
			if needsDetail {
				if detail, derr := r.client.GetTripDetail(ctx, sess, v.VID, t.ExternalID); derr == nil {
					tripID, _, _ = r.store.UpsertTrip(ctx, v.ID, t, &detail)
				}
				if pts, perr := r.client.GetTripTrack(ctx, sess, v.VID, t.ExternalID); perr == nil && len(pts) > 0 {
					_ = r.store.ReplaceTripPositions(ctx, tripID, v.ID, pts)
				}
			}
		}
		return nil
	}))

	// Official vehicle charging sessions + 3-source reconciliation.
	recordErr(r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		charges, cerr := r.client.ListCharges(ctx, sess, v.VID, "")
		if cerr != nil {
			return cerr
		}
		for _, ch := range charges {
			if _, uerr := r.store.UpsertChargeSession(ctx, v.ID, ch); uerr == nil {
				synced++
			}
		}
		return nil
	}))
	if recCnt, rerr := r.store.ReconcileChargingLedger(ctx, v.ID, accountID); rerr == nil {
		synced += recCnt
	} else {
		recordErr(rerr)
	}

	// Maintenance plan consumables.
	recordErr(r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		items, merr := r.client.FetchMaintenancePlan(ctx, sess, v.VID)
		if merr != nil {
			return merr
		}
		synced += len(items)
		return r.store.UpsertMaintenanceItems(ctx, v.ID, items)
	}))

	// Assisted-driving summary snapshot.
	recordErr(r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		ad, aerr := r.client.FetchADSummary(ctx, sess, v.VID)
		if aerr != nil {
			return aerr
		}
		synced++
		return r.store.UpsertADSummary(ctx, v.ID, ad)
	}))

	// OTA version & change event logging.
	recordErr(r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		ota, oerr := r.client.FetchOTADetails(ctx, sess, v.VID)
		if oerr != nil {
			return oerr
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
			synced++
		}
		return nil
	}))

	// Cloud-cached parking photo metadata only (secretKey & signed URL never saved).
	recordErr(r.withSessionRetry(ctx, accountID, func(sess provider.ServiceSession) error {
		photos, perr := r.client.FetchParkingPhotos(ctx, sess, v.VID)
		if perr != nil {
			return perr
		}
		cnt, uerr := r.store.UpsertParkingPhotoMeta(ctx, v.ID, photos)
		synced += cnt
		return uerr
	}))

	finished := r.now()
	status := "ok"
	errMsg := ""
	if firstErr != nil && synced == 0 {
		status = "error"
		errMsg = truncateErr(firstErr.Error())
	} else if firstErr != nil {
		errMsg = truncateErr(firstErr.Error())
	}
	_ = r.store.RecordSyncRun(ctx, storage.SyncRunRecord{
		VehicleID:    vidPtr,
		Stream:       "history_sync",
		Status:       status,
		LatencyMS:    int(finished.Sub(started).Milliseconds()),
		ItemsSynced:  synced,
		ErrorMessage: errMsg,
		StartedAt:    started,
		FinishedAt:   finished,
	})
}

// Helper kept for compile-time reference to time.
var _ = time.Second
