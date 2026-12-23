package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/term"

	"github.com/mimate/mimate/internal/collector"
	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/logging"
	"github.com/mimate/mimate/internal/mcp"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/provider/xiaomi"
	"github.com/mimate/mimate/internal/query"
	"github.com/mimate/mimate/internal/storage"
	"github.com/mimate/mimate/internal/vault"
	"github.com/mimate/mimate/internal/web"
)

// Version is set at build time via -ldflags "-X main.Version=...".
var Version = "v0.1.0-dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "version", "-v", "--version":
		fmt.Printf("mimate %s\n", Version)
	case "help", "-h", "--help":
		printUsage()
	case "serve":
		err = cmdServe(ctx, args)
	case "account":
		err = cmdAccount(ctx, args)
	case "vault":
		err = cmdVault(ctx, args)
	case "export":
		err = cmdExport(ctx, args)
	case "import":
		err = cmdImport(ctx, args)
	case "sync":
		err = cmdSync(ctx, args)
	case "probe":
		err = cmdProbe(ctx, args)
	case "mcp":
		err = cmdMCP(ctx, args)
	case "status":
		err = cmdStatus(ctx, args)
	case "trips":
		err = cmdTrips(ctx, args)
	case "charges":
		err = cmdCharges(ctx, args)
	case "drain":
		err = cmdDrain(ctx, args)
	case "maintenance":
		err = cmdMaintenance(ctx, args)
	case "chargers":
		err = cmdChargers(ctx, args)
	case "events":
		err = cmdEvents(ctx, args)
	case "daily-ad":
		err = cmdDailyAD(ctx, args)
	case "care":
		err = cmdCare(ctx, args)
	case "configs":
		err = cmdConfigs(ctx, args)
	case "report":
		err = cmdReport(ctx, args)
	case "health":
		err = cmdHealth(ctx, args)
	default:
		printUsage()
		err = fmt.Errorf("unknown command: %s", cmd)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`MiMate %s — Clean-room, read-only, sleep-safe Xiaomi EV data logger

Usage:
  mimate <command> [flags]

Commands:
  serve        Start daemon, minimal HTMX admin UI, read-only API, and optional /mcp
  account      Manage encrypted Xiaomi accounts in PostgreSQL (import-env)
  vault        Manage encrypted credential vault (rotate)
  export       Export zero-secret JSON bundle of analytics & config (--out, --mock)
  import       Idempotently restore tariff plans & geofences from JSON backup (--in, --dry-run)
  sync         Run cloud history sync, live poll, --backfill, or --recalculate against PostgreSQL
  probe        Read-only protocol & sleep diagnostics (init-env | login | register-device | vehicles | snapshot | charging-iids | charging-diff | sleep-check | trips | charges | home-charger | ad | maintenance | configs | photos | inbox)
  mcp          Start read-only zero-wake MCP server (--stdio, --mock)
  status       Show latest cached vehicle status (--vehicle-id, --json, --mock)
  trips        Query recorded drives (--vehicle-id, --limit, --json, --mock)
  charges      Query charging sessions & TOU costs (--vehicle-id, --geofence, --limit, --json, --mock)
  drain        Show parking vampire drain & sleep ratio (--vehicle-id, --days, --json, --mock)
  maintenance  Show consumable remaining life & warnings (--vehicle-id, --json, --mock)
  chargers     List bound residential wallbox chargers (--json, --mock)
  events       Query vehicle inbox & OTA change events (--vehicle-id, --limit, --json, --mock)
  daily-ad     Show 30-day daily assisted vs manual driving mileage (--vehicle-id, --limit, --json, --mock)
  care         Show service reminders, warranty/equities, and network/sentry status (--vehicle-id, --json, --mock)
  configs      Show cached vehicle hardware configuration dictionary (--vehicle-id, --json, --mock)
  report       Show monthly driving reports with EV-vs-ICE savings estimate (--vehicle-id, --limit, --json, --mock)
  health       Show 24h collector/sync health (--json, --mock)
  version      Print version
`, Version)
}

func cmdServe(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", envOr("MIMATE_LISTEN_ADDR", ":4000"), "listen address")
	useMock := fs.Bool("mock", false, "run with mock read-only data (no database required)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logBuf := logging.Init(os.Stdout, os.Getenv("MIMATE_LOG_LEVEL"), logging.DefaultCapacity)
	slog.Info("mimate_starting",
		"module", "boot",
		"version", Version,
		"addr", *addr,
		"log_level", logBuf.Level(),
		"mock", *useMock,
	)

	var q query.Querier
	var rwPool *pgxpool.Pool
	if *useMock {
		q = query.NewMockQuerier()
	} else {
		rwDSN := os.Getenv("MIMATE_DATABASE_URL")
		if rwDSN != "" {
			var err error
			rwPool, err = storage.OpenPool(ctx, rwDSN)
			if err != nil {
				return err
			}
			defer rwPool.Close()
			if err := storage.RunMigrations(ctx, rwPool); err != nil {
				return err
			}
			slog.Info("db_migrations_ok", "module", "boot")
			roDSN := envOr("MIMATE_RO_DATABASE_URL", rwDSN)
			if rerr := storage.EnsureReadOnlyRoleFromDSN(ctx, rwPool, rwDSN, roDSN); rerr != nil {
				slog.Warn("ro_role_provision_failed", "module", "boot", "err", rerr.Error())
			}
		}
		roDSN := envOr("MIMATE_RO_DATABASE_URL", rwDSN)
		if roDSN == "" {
			return fmt.Errorf("MIMATE_DATABASE_URL or MIMATE_RO_DATABASE_URL must be set (or pass --mock)")
		}
		roPool, err := storage.OpenPool(ctx, roDSN)
		if err != nil {
			return err
		}
		defer roPool.Close()
		q = query.NewPGQuerier(roPool)
	}

	baseEnv := storage.RuntimeSettingsFromEnv()
	sched := engine.NewSleepSafeScheduler(engine.ConfigFromValues(
		baseEnv.QuietHours,
		baseEnv.SafeFallbackMinutes,
		baseEnv.IdleToSleepMinutes,
		baseEnv.SleepPendingMinutes,
	))
	var adminStore web.AdminStore
	var onboarder web.AccountOnboarder
	var photoProv web.ParkingPhotoProvider
	var stationProv web.StationProvider
	var onSync func(context.Context)
	var onBackfill func(context.Context)
	var rt *runtimeManager
	initialGrafanaURL := baseEnv.GrafanaURL
	initialAPIToken := baseEnv.APIToken
	initialWakeToken := baseEnv.WakeToken
	if !*useMock && rwPool != nil {
		if kr, kerr := vault.LoadKeyRingFromEnv("MIMATE_MASTER_KEY_FILE", "MIMATE_MASTER_KEY"); kerr == nil {
			repo := storage.NewPGRepo(rwPool, kr)
			adminStore = repo
			xClient := xiaomi.NewClient()
			rt = newRuntimeManager(ctx, sched, xClient, repo, baseEnv)
			defer rt.Close()

			effective := baseEnv
			if loaded, lerr := repo.LoadRuntimeSettings(ctx, baseEnv); lerr != nil {
				slog.Warn("settings_load_failed_using_env", "module", "boot", "err", lerr.Error())
			} else {
				effective = loaded
			}
			initialGrafanaURL = effective.GrafanaURL
			initialAPIToken = effective.APIToken
			initialWakeToken = effective.WakeToken
			for _, w := range rt.Apply(effective) {
				slog.Warn("runtime_apply_warning", "module", "boot", "warning", w)
			}

			collectorCfg := collector.DefaultConfig()
			collectorCfg.OnEvent = rt.OnEvent
			collectorCfg.OnTelemetry = rt.OnTelemetry
			collectorCfg.OnCloudExtras = rt.OnCloudExtras
			collectorCfg.OnAuthStatus = rt.OnAuthStatus

			runner := collector.NewRunner(repo, xClient, sched, vault.NewAccountLocker(), collectorCfg)
			rt.SetRunner(runner)
			photoProv = runner
			stationProv = runner
			onboarder = collector.NewOnboarder(xClient, repo, func(bctx context.Context) {
				_, _ = runner.BackfillHistory(bctx)
				_ = runner.PollOnce(bctx)
			})
			if repaired, rerr := repo.RepairGCJ02CloudHistoryOnce(ctx); rerr != nil {
				slog.Warn("gcj02_repair_failed", "module", "boot", "err", rerr.Error())
			} else if repaired > 0 {
				slog.Info("gcj02_repair_done", "module", "boot", "rows", repaired)
			}
			if rep, eerr := repo.RecalculateOfflineEnrichment(ctx); eerr != nil {
				slog.Warn("boot_offline_enrichment_failed", "module", "boot", "err", eerr.Error())
			} else {
				slog.Info("boot_offline_enrichment_done",
					"module", "boot",
					"trips", rep.TripsEnriched,
					"parking", rep.ParkingEnriched,
					"charges_geofenced", rep.ChargesGeofenced,
					"charges_priced", rep.ChargesPriced,
				)
			}

			onSync = func(sctx context.Context) {
				_ = runner.SyncHistoryOnce(sctx)
			}
			onBackfill = func(bctx context.Context) {
				_, _ = runner.BackfillHistory(bctx)
			}
			go runner.Run(ctx)
			slog.Info("collector_started",
				"module", "boot",
				"quiet_hours", effective.QuietHours,
				"safe_fallback_min", effective.SafeFallbackMinutes,
				"idle_to_sleep_min", effective.IdleToSleepMinutes,
				"sleep_pending_min", effective.SleepPendingMinutes,
			)
		} else {
			slog.Info("collector_disabled_missing_master_key", "module", "boot")
		}
	}
	srv, err := web.NewServer(web.Config{
		AdminUser:     envOr("MIMATE_ADMIN_USER", "admin"),
		AdminPassword: os.Getenv("MIMATE_ADMIN_PASSWORD"),
		APIToken:      initialAPIToken,
		WakeToken:     initialWakeToken,
		EnableHTTPMCP: strings.EqualFold(os.Getenv("MIMATE_ENABLE_HTTP_MCP"), "true"),
		GrafanaURL:    initialGrafanaURL,
		Version:       Version,
	}, q, sched)
	if err != nil {
		return err
	}
	srv.SetLogBuffer(logBuf)
	if adminStore != nil {
		srv.SetAdminStore(adminStore, onSync)
	}
	if onBackfill != nil {
		srv.SetBackfillFunc(onBackfill)
	}
	if onboarder != nil {
		srv.SetAccountOnboarder(onboarder)
	}
	if photoProv != nil {
		srv.SetParkingPhotoProvider(photoProv)
	}
	if stationProv != nil {
		srv.SetStationProvider(stationProv)
	}
	if rt != nil {
		rt.SetServer(srv)
		srv.SetSettingsManager(rt)
		srv.SetTestNotifier(rt.TestNotify)
		srv.SetHasNotifier(rt.HasNotifier)
	}

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	slog.Info("mimate_listening",
		"module", "boot",
		"version", Version,
		"addr", *addr,
		"http_mcp", strings.EqualFold(os.Getenv("MIMATE_ENABLE_HTTP_MCP"), "true"),
	)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func cmdMCP(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	stdio := fs.Bool("stdio", true, "serve MCP over stdio")
	useMock := fs.Bool("mock", false, "use built-in mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()

	if !*stdio {
		return fmt.Errorf("use `mimate serve` with MIMATE_ENABLE_HTTP_MCP=true for HTTP mode")
	}
	return mcp.NewServer(q).ServeStdio(ctx, os.Stdin, os.Stdout)
}

func cmdAccount(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "import-env" {
		return fmt.Errorf("usage: mimate account import-env [--env-file .env.probe] [--label \"Xiaomi EV\"] [--mode master|shared]")
	}
	fs := flag.NewFlagSet("account import-env", flag.ContinueOnError)
	envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
	label := fs.String("label", "Xiaomi EV", "account display label")
	mode := fs.String("mode", "shared", "login mode: shared | master")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	dsn := os.Getenv("MIMATE_DATABASE_URL")
	if dsn == "" {
		return fmt.Errorf("MIMATE_DATABASE_URL is required")
	}
	kr, err := vault.LoadKeyRingFromEnv("MIMATE_MASTER_KEY_FILE", "MIMATE_MASTER_KEY")
	if err != nil {
		return fmt.Errorf("load master keyring: %w", err)
	}
	envMap := loadProbeEnv(*envFile)
	creds := provider.AccountCredentials{
		PassToken:       envMap["XIAOMI_PASS_TOKEN"],
		UserID:          envMap["XIAOMI_USER_ID"],
		DeviceID:        envMap["XIAOMI_DEVICE_ID"],
		MobileID:        envMap["XIAOMI_MOBILE_ID"],
		ExpectedCUserID: envMap["XIAOMI_C_USER_ID"],
	}
	if creds.PassToken == "" || creds.UserID == "" || creds.DeviceID == "" {
		return fmt.Errorf("XIAOMI_PASS_TOKEN, XIAOMI_USER_ID, and XIAOMI_DEVICE_ID must be set in %s or env", *envFile)
	}

	client := xiaomi.NewClient()
	sess, err := client.ExchangePassToken(ctx, creds)
	if err != nil {
		return fmt.Errorf("STS verification failed: %w", err)
	}
	cars, err := client.ListVehicles(ctx, sess)
	if err != nil {
		return fmt.Errorf("ListVehicles failed: %w", err)
	}

	pool, err := storage.OpenPool(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := storage.RunMigrations(ctx, pool); err != nil {
		return err
	}
	repo := storage.NewPGRepo(pool, kr)
	acctID, err := repo.UpsertAccountWithCredentials(ctx, storage.AccountRecord{
		Label:     *label,
		LoginMode: *mode,
		DeviceID:  creds.DeviceID,
	}, creds, &sess)
	if err != nil {
		return err
	}
	for _, car := range cars {
		if _, uerr := repo.UpsertVehicle(ctx, acctID, car); uerr != nil {
			return uerr
		}
	}
	fmt.Printf("Imported encrypted account id=%d (%s, mode=%s) with %d vehicle(s).\n", acctID, *label, *mode, len(cars))
	return nil
}

func cmdVault(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "rotate" {
		return fmt.Errorf("usage: mimate vault rotate")
	}
	dsn := os.Getenv("MIMATE_DATABASE_URL")
	if dsn == "" {
		return fmt.Errorf("MIMATE_DATABASE_URL is required")
	}
	kr, err := vault.LoadKeyRingFromEnv("MIMATE_MASTER_KEY_FILE", "MIMATE_MASTER_KEY")
	if err != nil {
		return fmt.Errorf("load master keyring: %w", err)
	}
	pool, err := storage.OpenPool(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	repo := storage.NewPGRepo(pool, kr)
	rep, err := repo.RotateVaultCredentials(ctx)
	if err != nil {
		return err
	}
	return printJSON(rep)
}

func cmdExport(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	outPath := fs.String("out", "", "optional output file path (mode 0600; defaults to stdout)")
	useMock := fs.Bool("mock", false, "export mock dataset without database")
	analyticsOnly := fs.Bool("analytics-only", false, "export read-only analytics summary without geofences/tariffs")
	limit := fs.Int("limit", 200, "max rows per slice (trips/charges/events, 1..10000)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *limit < 1 || *limit > 10000 {
		return fmt.Errorf("--limit must be between 1 and 10000")
	}

	var q query.Querier
	var geofences []storage.GeofenceRecord
	var tariffs []storage.TariffPlanRecord
	opts := storage.ExportOptions{
		TripLimit:   *limit,
		ChargeLimit: *limit,
		ADLimit:     365,
		EventLimit:  *limit,
	}
	if *useMock {
		q = query.NewMockQuerier()
		opts.Mode = "mock"
		opts.ConfigIncluded = false
		opts.ConfigReason = "mock mode"
	} else if *analyticsOnly {
		roDSN := envOr("MIMATE_RO_DATABASE_URL", os.Getenv("MIMATE_DATABASE_URL"))
		if roDSN == "" {
			return fmt.Errorf("MIMATE_RO_DATABASE_URL or MIMATE_DATABASE_URL must be set")
		}
		roPool, err := storage.OpenPool(ctx, roDSN)
		if err != nil {
			return err
		}
		defer roPool.Close()
		q = query.NewPGQuerier(roPool)
		opts.Mode = "analytics_only"
		opts.ConfigIncluded = false
		opts.ConfigReason = "analytics-only mode requested"
	} else {
		dsn := os.Getenv("MIMATE_DATABASE_URL")
		if dsn == "" {
			return fmt.Errorf("MIMATE_DATABASE_URL is required for full backup export (or pass --analytics-only)")
		}
		rwPool, err := storage.OpenPool(ctx, dsn)
		if err != nil {
			return fmt.Errorf("connect RW database for full export: %w", err)
		}
		defer rwPool.Close()
		repo := storage.NewPGRepo(rwPool, nil)
		geofences, err = repo.ListGeofences(ctx)
		if err != nil {
			return fmt.Errorf("export geofences failed (aborting to avoid incomplete backup): %w", err)
		}
		tariffs, err = repo.ListTariffPlans(ctx)
		if err != nil {
			return fmt.Errorf("export tariff plans failed (aborting to avoid incomplete backup): %w", err)
		}
		roDSN := envOr("MIMATE_RO_DATABASE_URL", dsn)
		if roDSN == dsn {
			q = query.NewPGQuerier(rwPool)
		} else {
			roPool, rerr := storage.OpenPool(ctx, roDSN)
			if rerr != nil {
				return fmt.Errorf("connect RO database for analytics export: %w", rerr)
			}
			defer roPool.Close()
			q = query.NewPGQuerier(roPool)
		}
		opts.Mode = "full"
		opts.ConfigIncluded = true
	}

	bundle, err := storage.BuildExportBundleWithOptions(ctx, q, geofences, tariffs, opts)
	if err != nil {
		return err
	}
	if *outPath == "" {
		return printJSON(bundle)
	}
	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := writeFileAtomic0600(*outPath, data); err != nil {
		return err
	}
	fmt.Printf("Exported zero-secret bundle (mode=%s) to %s (mode 0600).\n", opts.Mode, *outPath)
	return nil
}

func cmdImport(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	inPath := fs.String("in", "", "path to ExportBundle JSON file (required)")
	dryRun := fs.Bool("dry-run", false, "validate and simulate import in memory without writing")
	onConflict := fs.String("on-conflict", "skip", "conflict policy for same-name plans/geofences: skip | overwrite | error")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*inPath) == "" {
		return fmt.Errorf("usage: mimate import --in backup.json [--dry-run] [--on-conflict skip|overwrite|error]")
	}
	raw, err := os.ReadFile(*inPath)
	if err != nil {
		return err
	}
	var bundle storage.ExportBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return fmt.Errorf("parse export bundle: %w", err)
	}

	var target storage.ImportTarget
	if *dryRun {
		dsn := os.Getenv("MIMATE_DATABASE_URL")
		if dsn != "" {
			pool, perr := storage.OpenPool(ctx, dsn)
			if perr != nil {
				return fmt.Errorf("connect database for dry-run diff: %w", perr)
			}
			defer pool.Close()
			repo := storage.NewPGRepo(pool, nil)
			existingPlans, err := repo.ListTariffPlans(ctx)
			if err != nil {
				return fmt.Errorf("read existing tariff plans for dry-run: %w", err)
			}
			existingFences, err := repo.ListGeofences(ctx)
			if err != nil {
				return fmt.Errorf("read existing geofences for dry-run: %w", err)
			}
			target = storage.NewMemoryImportTargetSeeded(existingPlans, existingFences)
		} else {
			target = storage.NewMemoryImportTarget()
		}
	} else {
		dsn := os.Getenv("MIMATE_DATABASE_URL")
		if dsn == "" {
			return fmt.Errorf("MIMATE_DATABASE_URL is required (or pass --dry-run)")
		}
		pool, err := storage.OpenPool(ctx, dsn)
		if err != nil {
			return err
		}
		defer pool.Close()
		if err := storage.RunMigrations(ctx, pool); err != nil {
			return err
		}
		target = storage.NewPGRepo(pool, nil)
	}

	rep, err := storage.ImportExportBundleWithOptions(ctx, target, bundle, storage.ImportOptions{
		ConflictPolicy: *onConflict,
		DryRun:         *dryRun,
	})
	if err != nil {
		return err
	}
	return printJSON(rep)
}

func cmdSync(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	once := fs.Bool("once", true, "run a single history sync + live poll pass")
	backfill := fs.Bool("backfill", false, "run deep multi-month historical cloud backfill")
	recalc := fs.Bool("recalculate", false, "recalculate geofences, offline CN divisions, and TOU charging costs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dsn := os.Getenv("MIMATE_DATABASE_URL")
	if dsn == "" {
		return fmt.Errorf("MIMATE_DATABASE_URL is required")
	}
	kr, err := vault.LoadKeyRingFromEnv("MIMATE_MASTER_KEY_FILE", "MIMATE_MASTER_KEY")
	if err != nil {
		return fmt.Errorf("load master keyring: %w", err)
	}
	pool, err := storage.OpenPool(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := storage.RunMigrations(ctx, pool); err != nil {
		return err
	}
	repo := storage.NewPGRepo(pool, kr)
	if *recalc {
		rep, rerr := repo.RecalculateEnrichment(ctx)
		if rerr != nil {
			return rerr
		}
		return printJSON(rep)
	}
	sched := engine.NewSleepSafeScheduler(engine.ConfigFromEnv())
	runner := collector.NewRunner(repo, xiaomi.NewClient(), sched, vault.NewAccountLocker(), collector.DefaultConfig())
	if *backfill {
		rep, berr := runner.BackfillHistory(ctx)
		if berr != nil {
			return berr
		}
		return printJSON(rep)
	}
	if !*once {
		runner.Run(ctx)
		return nil
	}
	if err := runner.SyncHistoryOnce(ctx); err != nil {
		return err
	}
	if err := runner.PollOnce(ctx); err != nil {
		return err
	}
	fmt.Println("Sync complete (cloud history reconciled + live telemetry polled).")
	return nil
}

func cmdProbe(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: mimate probe <init-env|login|register-device|vehicles|snapshot|charging-iids|charging-diff|sleep-check|trips|charges|home-charger|ad|maintenance|configs|photos|inbox> [flags]")
	}
	sub := args[0]
	subArgs := args[1:]

	client := xiaomi.NewClient()
	switch sub {
	case "init-env":
		fs := flag.NewFlagSet("probe init-env", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		force := fs.Bool("force", false, "overwrite existing file")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		if _, err := os.Stat(*envFile); err == nil && !*force {
			return fmt.Errorf("%s already exists (use --force to overwrite)", *envFile)
		}
		tpl := strings.Join([]string{
			"# Local read-only probe credentials (gitignored, chmod 600)",
			"# Fill in from your packet capture (main account) OR run: ./bin/mimate probe login --sms",
			"XIAOMI_PASS_TOKEN=",
			"XIAOMI_USER_ID=",
			"XIAOMI_C_USER_ID=",
			"XIAOMI_DEVICE_ID=",
			"XIAOMI_MOBILE_ID=",
			"XIAOMI_VID=",
			"",
		}, "\n")
		if err := writeFileAtomic0600(*envFile, []byte(tpl)); err != nil {
			return err
		}
		fmt.Printf("Created %s (mode 0600). Edit it locally or run: ./bin/mimate probe login --sms\n", *envFile)
		return nil

	case "login":
		fs := flag.NewFlagSet("probe login", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		useSMS := fs.Bool("sms", false, "interactive terminal SMS login (hidden password, auto virtual device registration)")
		noRegister := fs.Bool("no-register", false, "skip automatic virtual device registration (IcccUserDeviceService/loginDevice)")
		profile := fs.String("profile", "", "virtual device profile: android (default), ios, or ipad")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}

		if *useSMS {
			return probeLoginSMS(ctx, client, *envFile, !*noRegister, *profile)
		}

		envMap := loadProbeEnv(*envFile)
		passToken := envMap["XIAOMI_PASS_TOKEN"]
		userID := envMap["XIAOMI_USER_ID"]
		devID := envMap["XIAOMI_DEVICE_ID"]
		profName := *profile
		if profName == "" {
			profName = envMap["XIAOMI_DEVICE_PROFILE"]
		}
		if devID == "" {
			gen, err := xiaomi.GenerateAppDeviceID()
			if err != nil {
				return err
			}
			devID = gen
			fmt.Printf("Generated deviceId: %s\n", devID)
		}
		if passToken == "" || userID == "" {
			fmt.Printf("No credentials found in OS env or %s.\n", *envFile)
			fmt.Println("Run `./bin/mimate probe login --sms` or `./bin/mimate probe init-env`.")
			return nil
		}
		sess, err := client.ExchangePassToken(ctx, provider.AccountCredentials{
			PassToken: passToken, UserID: userID, DeviceID: devID, MobileID: envMap["XIAOMI_MOBILE_ID"], DeviceProfile: profName, ExpectedCUserID: envMap["XIAOMI_C_USER_ID"],
		})
		if err != nil {
			return err
		}
		fmt.Printf("STS renewal OK (profile=%s, cUserId=%s, serviceToken length=%d)\n", sess.DeviceProfile, sess.CUserID, len(sess.ServiceToken))
		return nil

	case "register-device":
		fs := flag.NewFlagSet("probe register-device", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		newMobileID := fs.Bool("new-mobile-id", false, "generate a brand-new virtual UUID mobileId and register it")
		profile := fs.String("profile", "", "virtual device profile: android (default), ios, or ipad")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		envMap := loadProbeEnv(*envFile)
		passToken := envMap["XIAOMI_PASS_TOKEN"]
		userID := envMap["XIAOMI_USER_ID"]
		deviceID := envMap["XIAOMI_DEVICE_ID"]
		profName := *profile
		if profName == "" {
			profName = envMap["XIAOMI_DEVICE_PROFILE"]
		}
		profName = xiaomi.NormalizeDeviceProfile(profName)
		if passToken == "" || userID == "" {
			return fmt.Errorf("XIAOMI_PASS_TOKEN and XIAOMI_USER_ID are required (in OS env or %s)", *envFile)
		}
		if deviceID == "" {
			gen, err := xiaomi.GenerateAppDeviceID()
			if err != nil {
				return err
			}
			deviceID = gen
		}
		mobileID := envMap["XIAOMI_MOBILE_ID"]
		if *newMobileID || mobileID == "" {
			gen, err := xiaomi.GenerateVirtualMobileID()
			if err != nil {
				return err
			}
			mobileID = gen
			fmt.Printf("Generated virtual mobileId: %s\n", mobileID)
		}

		sess, err := client.ExchangePassToken(ctx, provider.AccountCredentials{
			PassToken: passToken, UserID: userID, DeviceID: deviceID, MobileID: mobileID, DeviceProfile: profName, ExpectedCUserID: envMap["XIAOMI_C_USER_ID"],
		})
		if err != nil {
			return fmt.Errorf("STS exchange failed: %w", err)
		}
		if err := client.RegisterDevice(ctx, sess); err != nil {
			return fmt.Errorf("RegisterDevice failed: %w", err)
		}
		existing := readEnvFileMap(*envFile)
		existing["XIAOMI_PASS_TOKEN"] = passToken
		existing["XIAOMI_USER_ID"] = userID
		if envMap["XIAOMI_C_USER_ID"] != "" {
			existing["XIAOMI_C_USER_ID"] = envMap["XIAOMI_C_USER_ID"]
		} else {
			existing["XIAOMI_C_USER_ID"] = sess.CUserID
		}
		existing["XIAOMI_DEVICE_ID"] = deviceID
		existing["XIAOMI_MOBILE_ID"] = mobileID
		existing["XIAOMI_DEVICE_PROFILE"] = profName
		if err := saveEnvFile0600(*envFile, existing); err != nil {
			return err
		}
		fmt.Printf("Virtual device registered OK & saved to %s (mode 0600, gitignored).\n", *envFile)

		cars, err := client.ListVehicles(ctx, sess)
		if err != nil {
			return fmt.Errorf("ListVehicles verification failed: %w", err)
		}
		fmt.Printf("Vehicles verified (%d):\n", len(cars))
		for _, car := range cars {
			fmt.Printf("  - vid=%s name=%q model=%q plate=%q source=%s\n", car.VID, car.Name, car.Model, car.Plate, car.OwnershipSource)
		}
		return nil

	case "vehicles":
		fs := flag.NewFlagSet("probe vehicles", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, _, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		cars, err := client.ListVehicles(ctx, sess)
		if err != nil {
			return err
		}
		return printJSON(cars)

	case "snapshot":
		fs := flag.NewFlagSet("probe snapshot", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}
		snap, err := client.FetchTelemetry(ctx, sess, targetVID)
		if err != nil {
			return err
		}
		if spot, serr := client.FetchParkingSpot(ctx, sess, targetVID); serr == nil {
			snap.ParkingSpot = spot.Number
		}
		return printJSON(snap)

	case "charging-iids":
		fs := flag.NewFlagSet("probe charging-iids", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		nonZero := fs.Bool("non-zero", false, "omit zero/empty values (0, 0.0, \"00:00\")")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}
		raw, err := client.FetchRawProperties(ctx, sess, targetVID, xiaomi.ChargingCandidateIIDs)
		if err != nil {
			return err
		}
		if !*nonZero {
			return printJSON(raw)
		}
		filtered := make(map[string]interface{}, len(raw))
		for k, v := range raw {
			if isZeroChargingValue(v) {
				continue
			}
			filtered[k] = v
		}
		return printJSON(filtered)

	case "charging-diff":
		if len(subArgs) != 2 {
			return fmt.Errorf("usage: mimate probe charging-diff <before.json> <after.json>")
		}
		beforeRaw, err := os.ReadFile(subArgs[0])
		if err != nil {
			return err
		}
		afterRaw, err := os.ReadFile(subArgs[1])
		if err != nil {
			return err
		}
		var before, after map[string]interface{}
		if err := json.Unmarshal(beforeRaw, &before); err != nil {
			return fmt.Errorf("parse %s: %w", subArgs[0], err)
		}
		if err := json.Unmarshal(afterRaw, &after); err != nil {
			return fmt.Errorf("parse %s: %w", subArgs[1], err)
		}
		diff := make(map[string]map[string]interface{})
		for k, bv := range before {
			av, ok := after[k]
			bJSON, _ := json.Marshal(bv)
			aJSON, _ := json.Marshal(av)
			if !ok || string(bJSON) != string(aJSON) {
				diff[k] = map[string]interface{}{"before": bv, "after": av}
			}
		}
		for k, av := range after {
			if _, ok := before[k]; !ok {
				diff[k] = map[string]interface{}{"before": nil, "after": av}
			}
		}
		return printJSON(diff)

	case "sleep-check":
		fs := flag.NewFlagSet("probe sleep-check", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		mode := fs.String("mode", "subscriptions", "endpoint mode: subscriptions | carlist | parking | all")
		interval := fs.Duration("interval", 10*time.Minute, "interval between probes")
		count := fs.Int("count", 6, "number of probe iterations")
		outPath := fs.String("out", "", "output JSONL path (default probe-logs/sleep-check-<ts>.jsonl)")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		switch *mode {
		case "subscriptions", "carlist", "parking", "all":
		default:
			return fmt.Errorf("invalid --mode %q (expected subscriptions|carlist|parking|all)", *mode)
		}

		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}

		logPath := *outPath
		if logPath == "" {
			logPath = filepath.Join("probe-logs", fmt.Sprintf("sleep-check-%s.jsonl", time.Now().UTC().Format("20060102-150405")))
		}
		if dir := filepath.Dir(logPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
		}
		logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer logFile.Close()
		fmt.Fprintf(os.Stderr, "Logging sleep-check (%s, vid=%s, interval=%s, count=%d) to %s\n", *mode, targetVID, *interval, *count, logPath)

		for i := 1; i <= *count; i++ {
			t0 := time.Now().UTC()
			rec := map[string]interface{}{
				"step": i,
				"time": t0.Format(time.RFC3339),
				"mode": *mode,
			}
			var errs []string

			if *mode == "carlist" || *mode == "all" {
				ts := time.Now()
				cars, cerr := client.ListVehicles(ctx, sess)
				rec["carlist_latency_ms"] = time.Since(ts).Milliseconds()
				if cerr != nil {
					errs = append(errs, "carlist: "+cerr.Error())
				} else {
					rec["carlist_count"] = len(cars)
				}
			}
			if *mode == "subscriptions" || *mode == "all" {
				ts := time.Now()
				snap, serr := client.FetchTelemetry(ctx, sess, targetVID)
				rec["latency_ms"] = time.Since(ts).Milliseconds()
				if serr != nil {
					errs = append(errs, "subscriptions: "+serr.Error())
				} else {
					rec["observed_at"] = snap.ObservedAt.Format(time.RFC3339)
					rec["raw_timestamps"] = snap.RawTimestamps
					rec["soc_percent"] = snap.SOCPercent
					rec["range_km"] = snap.RangeKM
					rec["gear"] = snap.Gear
					rec["locked"] = snap.Locked
				}
			}
			if *mode == "parking" || *mode == "all" {
				ts := time.Now()
				spot, perr := client.FetchParkingSpot(ctx, sess, targetVID)
				rec["parking_latency_ms"] = time.Since(ts).Milliseconds()
				if perr != nil {
					errs = append(errs, "parking: "+perr.Error())
				} else {
					rec["parking_spot"] = spot.Number
				}
			}
			if len(errs) > 0 {
				rec["error"] = strings.Join(errs, "; ")
			}

			lineBytes, _ := json.Marshal(rec)
			_, _ = fmt.Fprintln(logFile, string(lineBytes))
			_ = logFile.Sync()
			_ = printJSON(rec)

			if i < *count {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(*interval):
				}
			}
		}
		return nil

	case "trips":
		fs := flag.NewFlagSet("probe trips", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		begin := fs.String("begin", "", "begin date YYYYMMDD (defaults to today CST)")
		detailID := fs.String("detail", "", "fetch detailed metrics for a specific tripId")
		trackID := fs.String("track", "", "fetch GPS track points for a specific tripId")
		months := fs.Bool("months", false, "list available trip year/month buckets")
		monthStats := fs.String("month-stats", "", "fetch monthly trip summary for YYYYMM")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}
		if *months {
			ms, err := client.FetchTripMonths(ctx, sess, targetVID)
			if err != nil {
				return err
			}
			return printJSON(ms)
		}
		if *monthStats != "" {
			st, err := client.FetchTripMonthStats(ctx, sess, targetVID, *monthStats)
			if err != nil {
				return err
			}
			return printJSON(st)
		}
		if *detailID != "" {
			detail, err := client.GetTripDetail(ctx, sess, targetVID, *detailID)
			if err != nil {
				return err
			}
			return printJSON(detail)
		}
		if *trackID != "" {
			pts, err := client.GetTripTrack(ctx, sess, targetVID, *trackID)
			if err != nil {
				return err
			}
			return printJSON(pts)
		}
		trips, err := client.ListTrips(ctx, sess, targetVID, *begin)
		if err != nil {
			return err
		}
		return printJSON(trips)

	case "charges":
		fs := flag.NewFlagSet("probe charges", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		month := fs.String("month", "", "begin month YYYYMM (defaults to current month CST)")
		includePublic := fs.Bool("public", false, "also fetch public supercharging orders")
		months := fs.Bool("months", false, "fetch earliest/latest charging months range")
		monthStats := fs.String("month-stats", "", "fetch monthly charging summary for YYYYMM")
		yearStats := fs.String("year-stats", "", "fetch yearly charging summary for YYYY")
		price := fs.Bool("price", false, "fetch AC/DC unit electricity price config")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}
		if *months {
			rng, err := client.FetchChargeMonthRange(ctx, sess, targetVID)
			if err != nil {
				return err
			}
			return printJSON(rng)
		}
		if *monthStats != "" {
			ms, err := client.FetchChargeMonthStats(ctx, sess, targetVID, *monthStats)
			if err != nil {
				return err
			}
			return printJSON(ms)
		}
		if *yearStats != "" {
			ys, err := client.FetchChargeYearStats(ctx, sess, targetVID, *yearStats)
			if err != nil {
				return err
			}
			return printJSON(ys)
		}
		if *price {
			pc, err := client.FetchChargePriceConfig(ctx, sess, targetVID)
			if err != nil {
				return err
			}
			return printJSON(pc)
		}
		charges, err := client.ListCharges(ctx, sess, targetVID, *month)
		if err != nil {
			return err
		}
		if !*includePublic {
			return printJSON(charges)
		}
		orders, oerr := client.ListPublicChargeOrders(ctx, sess, 1, 20)
		out := map[string]interface{}{
			"vehicle_charges": charges,
			"public_orders":   orders,
		}
		if oerr != nil {
			out["public_orders_error"] = oerr.Error()
		}
		return printJSON(out)

	case "home-charger":
		fs := flag.NewFlagSet("probe home-charger", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		days := fs.Int("days", 30, "history window in days")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, _, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		piles, err := client.ListHomeChargers(ctx, sess)
		if err != nil {
			return err
		}
		end := time.Now()
		start := end.AddDate(0, 0, -*days)
		results := make([]map[string]interface{}, 0, len(piles))
		for _, p := range piles {
			entry := map[string]interface{}{"charger": p}
			if st, serr := client.GetHomeChargerStats(ctx, sess, p.EquipmentID, end); serr == nil {
				entry["stats"] = st
			} else {
				entry["stats_error"] = serr.Error()
			}
			if hist, herr := client.ListHomeChargerHistory(ctx, sess, p.EquipmentID, start, end); herr == nil {
				entry["history"] = hist
			} else {
				entry["history_error"] = herr.Error()
			}
			if cars, cerr := client.ListHomeChargerVehicles(ctx, sess, p.EquipmentID); cerr == nil {
				entry["bound_vehicles"] = cars
			} else {
				entry["bound_vehicles_error"] = cerr.Error()
			}
			results = append(results, entry)
		}
		return printJSON(results)

	case "ad":
		fs := flag.NewFlagSet("probe ad", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		periods := fs.Bool("periods", false, "also fetch 30-day, 12-week, and 12-month AD series")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}
		summary, err := client.FetchADSummary(ctx, sess, targetVID)
		if err != nil {
			return err
		}
		if !*periods {
			return printJSON(summary)
		}
		pd, perr := client.FetchADPeriodData(ctx, sess, targetVID)
		out := map[string]interface{}{
			"summary": summary,
			"periods": pd,
		}
		if perr != nil {
			out["periods_error"] = perr.Error()
		}
		return printJSON(out)

	case "maintenance":
		fs := flag.NewFlagSet("probe maintenance", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}
		out := map[string]interface{}{"vid": targetVID}
		errs := map[string]string{}
		if items, merr := client.FetchMaintenancePlan(ctx, sess, targetVID); merr == nil {
			out["maintenance_plan"] = items
		} else {
			errs["maintenance_plan"] = merr.Error()
		}
		if quota, qerr := client.FetchTrafficQuota(ctx, sess, targetVID); qerr == nil {
			out["traffic_quota"] = quota
		} else {
			errs["traffic_quota"] = qerr.Error()
		}
		if ota, oerr := client.FetchOTADetails(ctx, sess, targetVID); oerr == nil {
			out["ota_details"] = ota
		} else {
			errs["ota_details"] = oerr.Error()
		}
		if sentry, serr := client.FetchSentryEventTotal(ctx, sess, targetVID); serr == nil {
			out["sentry_events"] = sentry
		} else {
			errs["sentry_events"] = serr.Error()
		}
		if rems, rerr := client.ListServiceReminders(ctx, sess, targetVID); rerr == nil {
			out["service_reminders"] = rems
		} else {
			errs["service_reminders"] = rerr.Error()
		}
		if pkgs, kerr := client.ListEquityPackages(ctx, sess, targetVID); kerr == nil {
			out["equity_packages"] = pkgs
		} else {
			errs["equity_packages"] = kerr.Error()
		}
		if pt, perr := client.FetchParkingTime(ctx, sess, targetVID); perr == nil {
			out["parking_time"] = pt
		} else {
			errs["parking_time"] = perr.Error()
		}
		if len(errs) > 0 {
			out["errors"] = errs
		}
		return printJSON(out)

	case "configs":
		fs := flag.NewFlagSet("probe configs", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}
		items, err := client.FetchVehicleConfigs(ctx, sess, targetVID)
		if err != nil {
			return err
		}
		return printJSON(items)

	case "photos":
		fs := flag.NewFlagSet("probe photos", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		vid := fs.String("vid", "", "vehicle vid (auto-selects if account has 1 vehicle)")
		outDir := fs.String("out-dir", "", "optional directory to save decrypted JPEGs (mode 0600)")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, envMap, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		targetVID, err := resolveProbeVID(ctx, client, sess, firstNonEmpty(*vid, envMap["XIAOMI_VID"]))
		if err != nil {
			return err
		}
		photos, err := client.FetchParkingPhotos(ctx, sess, targetVID)
		if err != nil {
			return err
		}
		if *outDir != "" {
			if err := os.MkdirAll(*outDir, 0o700); err != nil {
				return err
			}
		}
		type photoReport struct {
			PictureType    string    `json:"picture_type"`
			Timestamp      time.Time `json:"timestamp"`
			OriginFileSize int64     `json:"origin_file_size"`
			DecryptedBytes int       `json:"decrypted_bytes"`
			SHA256Verified bool      `json:"sha256_verified"`
			SavedPath      string    `json:"saved_path,omitempty"`
			Error          string    `json:"error,omitempty"`
		}
		reports := make([]photoReport, 0, len(photos))
		for _, p := range photos {
			rep := photoReport{
				PictureType:    p.PictureType,
				Timestamp:      p.Timestamp,
				OriginFileSize: p.OriginFileSize,
			}
			jpegBytes, derr := client.DownloadAndDecryptParkingPhoto(ctx, p)
			if derr != nil {
				rep.Error = derr.Error()
			} else {
				rep.DecryptedBytes = len(jpegBytes)
				rep.SHA256Verified = true
				if *outDir != "" {
					name := strings.ToLower(p.PictureType) + ".jpg"
					dst := filepath.Join(*outDir, name)
					if werr := writeFileAtomic0600(dst, jpegBytes); werr != nil {
						rep.Error = werr.Error()
					} else {
						rep.SavedPath = dst
					}
				}
			}
			reports = append(reports, rep)
		}
		return printJSON(reports)

	case "inbox":
		fs := flag.NewFlagSet("probe inbox", flag.ContinueOnError)
		envFile := fs.String("env-file", ".env.probe", "path to local probe env file")
		tab := fs.String("tab", "car", "inbox tabType filter (e.g. car, remind, empty for all)")
		limit := fs.Int("limit", 10, "max messages to fetch")
		if err := fs.Parse(subArgs); err != nil {
			return err
		}
		sess, _, err := probeSessionFromEnv(ctx, client, *envFile)
		if err != nil {
			return err
		}
		msgs, err := client.ListInboxMessages(ctx, sess, *tab, *limit)
		if err != nil {
			return err
		}
		return printJSON(msgs)

	default:
		return fmt.Errorf("unknown probe subcommand: %s", sub)
	}
}

func probeLoginSMS(ctx context.Context, client *xiaomi.Client, envFile string, autoRegister bool, profile string) error {
	profName := xiaomi.NormalizeDeviceProfile(profile)
	reader := bufio.NewReader(os.Stdin)
	fmt.Printf("Device profile: %s\n", profName)
	fmt.Print("Xiaomi account (phone/email): ")
	username, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("account cannot be empty")
	}

	fmt.Print("Password (hidden): ")
	pwBytes, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return fmt.Errorf("read password: %w", err)
	}
	password := string(pwBytes)
	defer func() {
		for i := range pwBytes {
			pwBytes[i] = 0
		}
	}()

	fmt.Print("deviceId (optional, press Enter to auto-generate): ")
	devID, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	devID = strings.TrimSpace(devID)
	if devID == "" {
		gen, gerr := xiaomi.GenerateAppDeviceID()
		if gerr != nil {
			return gerr
		}
		devID = gen
		fmt.Printf("Auto-generated deviceId: %s\n", devID)
	}

	fmt.Print("mobileId UUID (optional, press Enter to auto-generate virtual device): ")
	mobileID, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	mobileID = strings.TrimSpace(mobileID)
	if mobileID == "" {
		gen, gerr := xiaomi.GenerateVirtualMobileID()
		if gerr != nil {
			return gerr
		}
		mobileID = gen
		fmt.Printf("Auto-generated virtual mobileId: %s\n", mobileID)
	}

	ps, ch, err := client.LoginStartWithProfile(ctx, username, password, devID, profName)
	if err != nil {
		return err
	}

	var creds provider.AccountCredentials
	if !ch.NeedCode {
		if ps.DirectCreds == nil {
			return fmt.Errorf("login succeeded without SMS challenge, but no passToken returned")
		}
		creds = *ps.DirectCreds
		creds.DeviceID = devID
		creds.MobileID = mobileID
		creds.DeviceProfile = profName
	} else {
		fmt.Print("Enter SMS verification code: ")
		code, rerr := reader.ReadString('\n')
		if rerr != nil {
			return rerr
		}
		code = strings.TrimSpace(code)
		creds, err = client.LoginVerifySMS(ctx, ps, code, devID)
		if err != nil {
			return err
		}
		creds.MobileID = mobileID
		creds.DeviceProfile = profName
	}

	existing := readEnvFileMap(envFile)
	existing["XIAOMI_PASS_TOKEN"] = creds.PassToken
	existing["XIAOMI_USER_ID"] = creds.UserID
	existing["XIAOMI_C_USER_ID"] = creds.ExpectedCUserID
	existing["XIAOMI_DEVICE_ID"] = creds.DeviceID
	existing["XIAOMI_MOBILE_ID"] = creds.MobileID
	existing["XIAOMI_DEVICE_PROFILE"] = profName

	if err := saveEnvFile0600(envFile, existing); err != nil {
		return err
	}
	fmt.Printf("Saved credentials to %s (mode 0600, gitignored).\n", envFile)

	sess, err := client.ExchangePassToken(ctx, creds)
	if err != nil {
		return fmt.Errorf("STS verification failed (credentials saved for inspection): %w", err)
	}
	fmt.Printf("STS verification OK (cUserId=%s, serviceToken length=%d)\n", sess.CUserID, len(sess.ServiceToken))

	if autoRegister {
		if err := client.RegisterDevice(ctx, sess); err != nil {
			return fmt.Errorf("virtual device registration failed: %w", err)
		}
		fmt.Println("Virtual device registered OK (IcccUserDeviceService/loginDevice).")
	}

	cars, err := client.ListVehicles(ctx, sess)
	if err != nil {
		return fmt.Errorf("ListVehicles failed: %w", err)
	}
	fmt.Printf("Vehicles found (%d):\n", len(cars))
	for _, car := range cars {
		fmt.Printf("  - vid=%s name=%q model=%q plate=%q source=%s\n", car.VID, car.Name, car.Model, car.Plate, car.OwnershipSource)
	}
	return nil
}

func resolveProbeVID(ctx context.Context, client *xiaomi.Client, sess provider.ServiceSession, requested string) (string, error) {
	if requested != "" {
		return requested, nil
	}
	cars, err := client.ListVehicles(ctx, sess)
	if err != nil {
		return "", err
	}
	if len(cars) == 0 {
		return "", fmt.Errorf("no vehicles found on this Xiaomi account")
	}
	if len(cars) == 1 {
		return cars[0].VID, nil
	}
	var choices []string
	for _, c := range cars {
		choices = append(choices, fmt.Sprintf("  --vid %s (%s / %s / %s)", c.VID, c.Name, c.Model, c.Plate))
	}
	return "", fmt.Errorf("multiple vehicles found; specify one:\n%s", strings.Join(choices, "\n"))
}

func probeSessionFromEnv(ctx context.Context, client *xiaomi.Client, envFile string) (provider.ServiceSession, map[string]string, error) {
	envMap := loadProbeEnv(envFile)
	passToken := envMap["XIAOMI_PASS_TOKEN"]
	userID := envMap["XIAOMI_USER_ID"]
	deviceID := envMap["XIAOMI_DEVICE_ID"]
	if passToken == "" || userID == "" {
		return provider.ServiceSession{}, envMap, fmt.Errorf("XIAOMI_PASS_TOKEN and XIAOMI_USER_ID are required (in OS env or %s)", envFile)
	}
	if deviceID == "" {
		gen, err := xiaomi.GenerateSharedDeviceID()
		if err != nil {
			return provider.ServiceSession{}, envMap, err
		}
		deviceID = gen
	}
	sess, err := client.ExchangePassToken(ctx, provider.AccountCredentials{
		PassToken: passToken, UserID: userID, DeviceID: deviceID, MobileID: envMap["XIAOMI_MOBILE_ID"], DeviceProfile: envMap["XIAOMI_DEVICE_PROFILE"], ExpectedCUserID: envMap["XIAOMI_C_USER_ID"],
	})
	return sess, envMap, err
}

func loadProbeEnv(envFile string) map[string]string {
	m := readEnvFileMap(envFile)
	// Explicitly set OS environment variables always take precedence.
	for _, k := range []string{"XIAOMI_PASS_TOKEN", "XIAOMI_USER_ID", "XIAOMI_C_USER_ID", "XIAOMI_DEVICE_ID", "XIAOMI_MOBILE_ID", "XIAOMI_DEVICE_PROFILE", "XIAOMI_VID"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			m[k] = v
		}
	}
	return m
}

func readEnvFileMap(path string) map[string]string {
	m := make(map[string]string)
	data, err := os.ReadFile(path)
	if err != nil {
		return m
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if k != "" {
			m[k] = v
		}
	}
	return m
}

func saveEnvFile0600(path string, vals map[string]string) error {
	keys := []string{"XIAOMI_PASS_TOKEN", "XIAOMI_USER_ID", "XIAOMI_C_USER_ID", "XIAOMI_DEVICE_ID", "XIAOMI_MOBILE_ID", "XIAOMI_VID"}
	var b strings.Builder
	b.WriteString("# Local read-only probe credentials (gitignored, chmod 600)\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, vals[k])
	}
	return writeFileAtomic0600(path, []byte(b.String()))
}

func writeFileAtomic0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".mimate-env-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func splitCSV(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isZeroChargingValue(v interface{}) bool {
	if v == nil {
		return true
	}
	switch t := v.(type) {
	case float64:
		return t == 0
	case json.Number:
		f, err := t.Float64()
		return err == nil && f == 0
	case string:
		s := strings.TrimSpace(t)
		return s == "" || s == "0" || s == "0.0" || s == "00:00"
	default:
		return false
	}
}

func cmdStatus(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	useJSON := fs.Bool("json", false, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()

	st, err := q.GetLatestStatus(ctx, *vid)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(st)
	}
	fmt.Printf("%s (%s) | state=%s | observed=%s\n", st.DisplayName, st.Plate, st.CollectorState, st.ObservedAt.Format(time.RFC3339))
	if st.SOCPercent != nil {
		fmt.Printf("SOC: %.1f%%\n", *st.SOCPercent)
	}
	if st.RangeKM != nil {
		fmt.Printf("Range: %.1f km\n", *st.RangeKM)
	}
	return nil
}

func cmdTrips(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("trips", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	limit := fs.Int("limit", 20, "limit")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	trips, err := q.QueryTrips(ctx, query.TripFilter{VehicleID: *vid, Limit: *limit})
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(trips)
	}
	fmt.Printf("Trips: %d\n", len(trips))
	return nil
}

func cmdCharges(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("charges", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	geofence := fs.String("geofence", "", "geofence filter")
	limit := fs.Int("limit", 20, "limit")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	charges, err := q.QueryCharges(ctx, query.ChargeFilter{VehicleID: *vid, Geofence: *geofence, Limit: *limit})
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(charges)
	}
	fmt.Printf("Charges: %d\n", len(charges))
	return nil
}

func cmdDrain(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("drain", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	days := fs.Int("days", 30, "lookback days")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	drain, err := q.GetParkingDrain(ctx, *vid, *days)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(drain)
	}
	fmt.Printf("Parking sessions: %d\n", len(drain))
	return nil
}

func cmdMaintenance(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("maintenance", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	items, err := q.GetMaintenance(ctx, *vid)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(items)
	}
	fmt.Printf("Maintenance items: %d\n", len(items))
	return nil
}

func cmdChargers(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("chargers", flag.ContinueOnError)
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	chargers, err := q.ListHomeChargers(ctx)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(chargers)
	}
	fmt.Printf("Home chargers: %d\n", len(chargers))
	return nil
}

func cmdEvents(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("events", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	limit := fs.Int("limit", 20, "limit")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	events, err := q.QueryVehicleEvents(ctx, *vid, *limit)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(events)
	}
	fmt.Printf("Events: %d\n", len(events))
	return nil
}

func cmdDailyAD(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("daily-ad", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	limit := fs.Int("limit", 30, "limit")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	items, err := q.GetDailyADStats(ctx, *vid, *limit)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(items)
	}
	fmt.Printf("Daily AD records: %d\n", len(items))
	return nil
}

func cmdCare(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("care", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	care, err := q.GetVehicleCare(ctx, *vid)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(care)
	}
	fmt.Printf("Reminders: %d, Equities: %d\n", len(care.Reminders), len(care.Equities))
	return nil
}

func cmdConfigs(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("configs", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	cfgs, err := q.GetVehicleConfigs(ctx, *vid)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(cfgs)
	}
	fmt.Printf("Configs: %d\n", len(cfgs))
	return nil
}

func cmdReport(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	vid := fs.Int64("vehicle-id", 0, "vehicle ID")
	limit := fs.Int("limit", 12, "limit")
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	reports, err := q.GetMonthlyReports(ctx, *vid, *limit)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(reports)
	}
	fmt.Printf("Monthly reports: %d\n", len(reports))
	return nil
}

func cmdHealth(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	useJSON := fs.Bool("json", true, "output JSON")
	useMock := fs.Bool("mock", false, "use mock dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q, cleanup, err := openReadOnlyQuerier(ctx, *useMock)
	if err != nil {
		return err
	}
	defer cleanup()
	h, err := q.GetSystemHealth(ctx)
	if err != nil {
		return err
	}
	if *useJSON {
		return printJSON(h)
	}
	fmt.Printf("24h runs=%d errors=%d rate_limited=%d auth_expired=%d avg_latency=%.1fms\n",
		h.TotalRunsLast24h, h.ErrorRunsLast24h, h.RateLimited24h, h.AuthExpired24h, h.AvgLatencyMS)
	return nil
}

func openReadOnlyQuerier(ctx context.Context, useMock bool) (query.Querier, func(), error) {
	if useMock {
		return query.NewMockQuerier(), func() {}, nil
	}
	dsn := envOr("MIMATE_RO_DATABASE_URL", os.Getenv("MIMATE_DATABASE_URL"))
	if dsn != "" {
		pool, err := storage.OpenPool(ctx, dsn)
		if err != nil {
			return nil, nil, err
		}
		return query.NewPGQuerier(pool), pool.Close, nil
	}
	if apiURL := strings.TrimSpace(os.Getenv("MIMATE_URL")); apiURL != "" {
		hq, err := query.NewHTTPQuerier(apiURL, os.Getenv("MIMATE_API_TOKEN"))
		if err != nil {
			return nil, nil, err
		}
		return hq, func() {}, nil
	}
	return nil, nil, fmt.Errorf("set MIMATE_URL + MIMATE_API_TOKEN, or MIMATE_RO_DATABASE_URL / MIMATE_DATABASE_URL (or pass --mock)")
}

func printJSON(v interface{}) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
