package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/logging"
	"github.com/mimate/mimate/internal/mcp"
	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/query"
	"github.com/mimate/mimate/internal/storage"
)

//go:embed templates/*.html assets/*
var templateFS embed.FS

// AdminStore provides mutable CRUD operations for geofences, TOU tariff plans,
// and manual charging fee overrides behind session + CSRF authentication.
type AdminStore interface {
	ListAccountsSummary(ctx context.Context) ([]storage.AccountHealthRecord, error)
	DeleteAccount(ctx context.Context, id int64) error
	UpdateVehicleSettings(ctx context.Context, vehicleID int64, displayName string, batteryCapacityKWh *float64, enabled bool) error
	ListGeofences(ctx context.Context) ([]storage.GeofenceRecord, error)
	CreateCircleGeofence(ctx context.Context, name string, lat, lon, radiusM float64, tariffPlanID *int64) (int64, error)
	UpdateGeofence(ctx context.Context, id int64, name string, lat, lon, radiusM float64, tariffPlanID *int64) error
	DeleteGeofence(ctx context.Context, id int64) error
	ListTariffPlans(ctx context.Context) ([]storage.TariffPlanRecord, error)
	CreateTariffPlan(ctx context.Context, name, currency, description string) (int64, error)
	SaveTariffPlan(ctx context.Context, plan storage.TariffPlanRecord) (int64, error)
	AddTariffPeriod(ctx context.Context, planID int64, label string, dayMask, startMin, endMin int, pricePerKWh float64) (int64, error)
	DeleteTariffPeriod(ctx context.Context, periodID int64) error
	DeleteTariffPlan(ctx context.Context, id int64) error
	UpdateTariffAnnualBase(ctx context.Context, planID int64, baseKWh float64) error
	AddTariffAnnualTier(ctx context.Context, planID int64, tierIndex int, label string, minKWh float64, maxKWh *float64, priceMode string, rate float64) (int64, error)
	DeleteTariffAnnualTier(ctx context.Context, tierID int64) error
	ListHomeChargersAdmin(ctx context.Context) ([]storage.HomeChargerAdminRecord, error)
	BindHomeChargerTariff(ctx context.Context, chargerID int64, tariffPlanID *int64) error
	UpdateChargeManualCost(ctx context.Context, chargeID int64, manualCost float64, pointsUsed bool) error
	RecalculateEnrichment(ctx context.Context) (storage.EnrichmentReport, error)
}

// AccountOnboarder handles authenticated in-browser Xiaomi account onboarding.
type AccountOnboarder interface {
	StartQRLogin(ctx context.Context, label, loginMode, deviceProfile, deviceID, mobileID string) (provider.QRLoginStatus, error)
	GetQRLoginStatus(id string) (provider.QRLoginStatus, bool)
	StartSMSLogin(ctx context.Context, username, password, label, loginMode, deviceProfile string) (challengeID string, needSMS bool, vehiclesAdded int, err error)
	VerifySMSLogin(ctx context.Context, challengeID, smsCode string) (vehiclesAdded int, err error)
	ImportCredentials(ctx context.Context, label, loginMode, deviceProfile, userID, passToken, deviceID, mobileID, cUserID string) (vehiclesAdded int, err error)
}

// SettingsManager loads redacted runtime settings and persists/hot-applies updates.
type SettingsManager interface {
	LoadSettings(ctx context.Context) (storage.RuntimeSettings, error)
	SaveAndApplySettings(ctx context.Context, upd storage.RuntimeSettingsUpdate) ([]string, error)
}

// ParkingPhotoProvider provides on-demand, memory-only decrypted surround-view parking photos.
type ParkingPhotoProvider interface {
	ListVehicleParkingPhotos(ctx context.Context, vehicleID int64) ([]provider.ParkingPhoto, error)
	FetchDecryptedParkingPhoto(ctx context.Context, vehicleID int64, pictureType string) ([]byte, error)
}

// StationProvider queries public charging stations and normalized TOU rates on demand
// without waking the vehicle.
type StationProvider interface {
	SearchNearbyStations(ctx context.Context, wgs84Lat, wgs84Lon float64, keyword string) ([]provider.ChargingStationSummary, error)
	GetStationDetail(ctx context.Context, stationID string) (provider.ChargingStationDetail, error)
}

var _ AdminStore = (*storage.PGRepo)(nil)

// Config configures the minimal HTMX admin UI and read-only REST API server.
type Config struct {
	AdminUser     string
	AdminPassword string
	APIToken      string
	WakeToken     string
	EnableHTTPMCP bool
	GrafanaURL    string
	Version       string
}

// Server serves the minimal admin UI, read-only /api/v1/* endpoints, wake-hint,
// and optional authenticated /mcp endpoint.
type Server struct {
	cfg          Config
	querier      query.Querier
	scheduler    *engine.SleepSafeScheduler
	admin        AdminStore
	onboarder    AccountOnboarder
	settingsMgr  SettingsManager
	photoProv    ParkingPhotoProvider
	stationProv  StationProvider
	onSync       func(context.Context)
	onBackfill   func(context.Context)
	onTestNotify func(context.Context) error
	hasNotifier  func() bool
	logBuf       *logging.RingBuffer
	assetVer     string
	templates    *template.Template
	mux          *http.ServeMux

	mu           sync.Mutex
	apiTokenVal  string
	wakeTokenVal string
	sessions     map[string]sessionData

	loginMu       sync.Mutex
	loginAttempts map[string]loginAttemptBucket

	historyJobRunning   atomic.Bool
	onlineEnrichRunning atomic.Bool

	tileBaseURL string
	tileClient  *http.Client
	tileCacheMu sync.Mutex
	tileCache   map[string]cachedTile
}

type loginAttemptBucket struct {
	count     int
	windowEnd time.Time
}

const (
	maxLoginFailures = 8
	loginRateWindow  = 5 * time.Minute
	maxActiveSess    = 64
	maxTileCacheSize = 128
	maxRequestBytes  = 1 << 20
)

type cachedTile struct {
	data      []byte
	expiresAt time.Time
}

// SetAdminStore enables authenticated CSRF-protected admin management routes.
func (s *Server) SetAdminStore(admin AdminStore, onSync func(context.Context)) {
	s.admin = admin
	s.onSync = onSync
}

// SetBackfillFunc registers an optional callback for one-click full historical backfill.
func (s *Server) SetBackfillFunc(fn func(context.Context)) {
	s.onBackfill = fn
}

// SetAccountOnboarder enables in-browser CSRF-protected Xiaomi account SMS login & import.
func (s *Server) SetAccountOnboarder(ob AccountOnboarder) {
	s.onboarder = ob
}

// SetSettingsManager enables hot-reloaded CSRF-protected runtime settings in the admin UI.
func (s *Server) SetSettingsManager(sm SettingsManager) {
	s.settingsMgr = sm
}

// SetParkingPhotoProvider attaches an on-demand memory-only parking photo preview provider.
func (s *Server) SetParkingPhotoProvider(p ParkingPhotoProvider) {
	s.photoProv = p
}

// SetStationProvider attaches an on-demand public charging station search & tariff provider.
func (s *Server) SetStationProvider(p StationProvider) {
	s.stationProv = p
}

// SetTestNotifier registers an optional callback for the CSRF-protected test alert button.
func (s *Server) SetTestNotifier(fn func(context.Context) error) {
	s.onTestNotify = fn
}

// SetHasNotifier registers a dynamic check for whether any alert channel is active.
func (s *Server) SetHasNotifier(fn func() bool) {
	s.hasNotifier = fn
}

// SetLogBuffer attaches the bounded sanitized log ring buffer backing the Admin UI log viewer.
func (s *Server) SetLogBuffer(buf *logging.RingBuffer) {
	s.logBuf = buf
}

// SetGrafanaURL updates the Grafana dashboard link thread-safely.
func (s *Server) SetGrafanaURL(u string) {
	u = strings.TrimSpace(u)
	if u == "" {
		return
	}
	s.mu.Lock()
	s.cfg.GrafanaURL = u
	s.mu.Unlock()
}

func (s *Server) grafanaURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.GrafanaURL
}

func (s *Server) notifierActive() bool {
	if s.hasNotifier != nil {
		return s.hasNotifier()
	}
	return s.onTestNotify != nil
}

// SetAPIToken hot-updates the Bearer token accepted by /api/v1/* endpoints.
func (s *Server) SetAPIToken(token string) {
	s.mu.Lock()
	s.apiTokenVal = strings.TrimSpace(token)
	s.mu.Unlock()
}

func (s *Server) apiToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apiTokenVal
}

// SetWakeToken hot-updates the independent Bearer token accepted by POST /api/v1/vehicles/{id}/wake-hint.
func (s *Server) SetWakeToken(token string) {
	s.mu.Lock()
	s.wakeTokenVal = strings.TrimSpace(token)
	s.mu.Unlock()
}

func (s *Server) wakeToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wakeTokenVal
}

func (s *Server) requireTokenFunc(tokenFn func() string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		expectedToken := ""
		if tokenFn != nil {
			expectedToken = strings.TrimSpace(tokenFn())
		}
		if expectedToken == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "API token not configured"})
			return
		}
		got := strings.TrimSpace(r.Header.Get("Authorization"))
		want := "Bearer " + expectedToken
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *Server) requireAPIToken(next http.HandlerFunc) http.HandlerFunc {
	return s.requireTokenFunc(s.apiToken, next)
}

func (s *Server) requireWakeToken(next http.HandlerFunc) http.HandlerFunc {
	return s.requireTokenFunc(s.wakeToken, next)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *Server) isLoginRateLimited(ip string, now time.Time) bool {
	if ip == "" {
		return false
	}
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	b, ok := s.loginAttempts[ip]
	if !ok {
		return false
	}
	if now.After(b.windowEnd) {
		delete(s.loginAttempts, ip)
		return false
	}
	return b.count >= maxLoginFailures
}

func (s *Server) recordLoginFailure(ip string, now time.Time) {
	if ip == "" {
		return
	}
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginAttempts == nil {
		s.loginAttempts = make(map[string]loginAttemptBucket)
	}
	if len(s.loginAttempts) >= 256 {
		for k, v := range s.loginAttempts {
			if now.After(v.windowEnd) {
				delete(s.loginAttempts, k)
			}
		}
		if len(s.loginAttempts) >= 256 {
			for k := range s.loginAttempts {
				delete(s.loginAttempts, k)
				break
			}
		}
	}
	b := s.loginAttempts[ip]
	if b.windowEnd.IsZero() || now.After(b.windowEnd) {
		b = loginAttemptBucket{count: 0, windowEnd: now.Add(loginRateWindow)}
	}
	b.count++
	s.loginAttempts[ip] = b
}

func (s *Server) clearLoginFailures(ip string) {
	if ip == "" {
		return
	}
	s.loginMu.Lock()
	delete(s.loginAttempts, ip)
	s.loginMu.Unlock()
}

type sessionData struct {
	Username               string
	CSRFToken              string
	PendingLoginID         string
	PendingQRID            string
	LastGeneratedAPIToken  string
	LastGeneratedWakeToken string
	ExpiresAt              time.Time
}

const sessionCookieName = "mimate_session"

// NewServer constructs the HTTP server.
func NewServer(cfg Config, q query.Querier, sched *engine.SleepSafeScheduler) (*Server, error) {
	if cfg.GrafanaURL == "" {
		cfg.GrafanaURL = "http://127.0.0.1:3000"
	}
	assetHasher := sha256.New()
	for _, af := range []string{"assets/theme.js", "assets/app.css", "assets/app.js"} {
		if b, rerr := templateFS.ReadFile(af); rerr == nil {
			assetHasher.Write(b)
		}
	}
	assetVer := hex.EncodeToString(assetHasher.Sum(nil))[:10]
	tpl, err := template.New("").Funcs(template.FuncMap{
		"fmtMinute": func(m int) string {
			return fmt.Sprintf("%02d:%02d", m/60, m%60)
		},
		"fmtDayMask": formatDayMaskZH,
		"toJSON": func(v interface{}) string {
			b, err := json.Marshal(v)
			if err != nil {
				return "{}"
			}
			return string(b)
		},
		"fmtFloat": func(p *float64, prec int) string {
			if p == nil {
				return "-"
			}
			return strconv.FormatFloat(*p, 'f', prec, 64)
		},
		"derefInt": func(p *int) int {
			if p == nil {
				return 0
			}
			return *p
		},
		"derefInt64": func(p *int64) int64 {
			if p == nil {
				return 0
			}
			return *p
		},
		"derefStr": func(p *string) string {
			if p == nil || *p == "" {
				return "-"
			}
			return *p
		},
		"zhCollectorState": func(s string) string {
			switch s {
			case "Driving":
				return "行驶中"
			case "Charging":
				return "充电中"
			case "Idle":
				return "静置观察"
			case "SleepPending":
				return "等待休眠"
			case "Suspended":
				return "休眠挂起"
			case "Offline":
				return "离线退避"
			case "AuthExpired":
				return "鉴权失效"
			case "RateLimited":
				return "限流退避"
			default:
				if s == "" {
					return "未知"
				}
				return s
			}
		},
		"zhActivity": func(s string) string {
			switch s {
			case "Driving":
				return "行驶"
			case "Charging":
				return "充电"
			case "Parked":
				return "停放"
			default:
				if s == "" {
					return "未知"
				}
				return s
			}
		},
		"zhOwnership": func(s string) string {
			switch s {
			case "own":
				return "本人"
			case "authorized":
				return "共享授权"
			default:
				return s
			}
		},
		"safeQRDataURI": func(uri string) template.URL {
			const prefix = "data:image/png;base64,"
			if !strings.HasPrefix(uri, prefix) {
				return ""
			}
			b64 := uri[len(prefix):]
			for i := 0; i < len(b64); i++ {
				ch := b64[i]
				if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '+' || ch == '/' || ch == '=') {
					return ""
				}
			}
			return template.URL(uri)
		},
		"zhEnergySource": func(s string) string {
			switch s {
			case "meter":
				return "家充桩电表"
			case "cloud_bill", "bill":
				return "官方超充账单"
			case "vehicle_counter":
				return "车端统计"
			case "power_integral":
				return "功率积分"
			case "soc_delta":
				return "SOC 估算"
			default:
				return s
			}
		},
	}).ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:           cfg,
		apiTokenVal:   strings.TrimSpace(cfg.APIToken),
		wakeTokenVal:  strings.TrimSpace(cfg.WakeToken),
		querier:       q,
		scheduler:     sched,
		assetVer:      assetVer,
		templates:     tpl,
		mux:           http.NewServeMux(),
		sessions:      make(map[string]sessionData),
		loginAttempts: make(map[string]loginAttemptBucket),
		tileBaseURL:   "https://tile.openstreetmap.org",
		tileClient:    &http.Client{Timeout: 10 * time.Second},
		tileCache:     make(map[string]cachedTile),
	}
	s.routes()
	return s, nil
}

// Handler returns the root http.Handler with strict security headers and safe request logging applied.
func (s *Server) Handler() http.Handler {
	return securityHeaders(requestLogger(s.mux))
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/assets/") || p == "/healthz" || (r.Method == http.MethodGet && p == "/admin/logs") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sr, r)
		if r.Method == http.MethodPost || sr.status >= 400 {
			latency := time.Since(start).Milliseconds()
			if sr.status >= 400 {
				slog.Warn("http_request", "module", "web", "method", r.Method, "path", p, "status", sr.status, "latency_ms", latency)
			} else {
				slog.Info("http_request", "module", "web", "method", r.Method, "path", p, "status", sr.status, "latency_ms", latency)
			}
		}
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	var contentType string
	switch file {
	case "app.css":
		contentType = "text/css; charset=utf-8"
	case "theme.js", "app.js":
		contentType = "text/javascript; charset=utf-8"
	default:
		http.NotFound(w, r)
		return
	}
	data, err := templateFS.ReadFile("assets/" + file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"version": s.cfg.Version,
		})
	})
	s.mux.HandleFunc("GET /assets/{file}", s.handleAsset)
	s.mux.HandleFunc("GET /login", s.handleLoginGet)
	s.mux.HandleFunc("POST /login", s.handleLoginPost)
	s.mux.HandleFunc("POST /logout", s.handleLogout)
	s.mux.HandleFunc("GET /", s.handleIndex)

	// Authenticated CSRF-protected admin actions.
	s.mux.HandleFunc("POST /admin/geofences", s.handleAdminCreateGeofence)
	s.mux.HandleFunc("POST /admin/geofences/save", s.handleAdminSaveGeofence)
	s.mux.HandleFunc("POST /admin/geofences/from-station", s.handleAdminCreateGeofenceFromStation)
	s.mux.HandleFunc("POST /admin/geofences/{id}/delete", s.handleAdminDeleteGeofence)
	s.mux.HandleFunc("GET /admin/stations/nearby", s.handleAdminNearbyStations)
	s.mux.HandleFunc("GET /admin/stations/{id}/detail", s.handleAdminStationDetail)
	s.mux.HandleFunc("POST /admin/tariffs", s.handleAdminCreateTariff)
	s.mux.HandleFunc("POST /admin/tariffs/save", s.handleAdminSaveTariff)
	s.mux.HandleFunc("POST /admin/tariffs/{id}/periods", s.handleAdminAddTariffPeriod)
	s.mux.HandleFunc("POST /admin/tariffs/{id}/periods/{periodId}/delete", s.handleAdminDeleteTariffPeriod)
	s.mux.HandleFunc("POST /admin/tariffs/{id}/delete", s.handleAdminDeleteTariff)
	s.mux.HandleFunc("POST /admin/tariffs/{id}/base-kwh", s.handleAdminUpdateTariffBase)
	s.mux.HandleFunc("POST /admin/tariffs/{id}/tiers", s.handleAdminAddTariffTier)
	s.mux.HandleFunc("POST /admin/tariffs/{id}/tiers/{tierId}/delete", s.handleAdminDeleteTariffTier)
	s.mux.HandleFunc("POST /admin/home-chargers/{id}/tariff", s.handleAdminBindWallboxTariff)
	s.mux.HandleFunc("GET /admin/map-tiles/{z}/{x}/{y}", s.handleAdminMapTile)
	s.mux.HandleFunc("POST /admin/charges/{id}/cost", s.handleAdminUpdateChargeCost)
	s.mux.HandleFunc("POST /admin/vehicles/{id}/wake", s.handleAdminWakeVehicle)
	s.mux.HandleFunc("POST /admin/vehicles/{id}/settings", s.handleAdminUpdateVehicle)
	s.mux.HandleFunc("POST /admin/sync", s.handleAdminSync)
	s.mux.HandleFunc("POST /admin/backfill", s.handleAdminBackfill)
	s.mux.HandleFunc("POST /admin/recalculate", s.handleAdminRecalculate)
	s.mux.HandleFunc("POST /admin/notify-test", s.handleAdminNotifyTest)
	s.mux.HandleFunc("POST /admin/accounts/qr-start", s.handleAdminAccountQRStart)
	s.mux.HandleFunc("GET /admin/accounts/qr-status", s.handleAdminAccountQRStatus)
	s.mux.HandleFunc("POST /admin/accounts/login-start", s.handleAdminAccountLoginStart)
	s.mux.HandleFunc("POST /admin/accounts/login-verify", s.handleAdminAccountLoginVerify)
	s.mux.HandleFunc("POST /admin/accounts/import", s.handleAdminAccountImport)
	s.mux.HandleFunc("POST /admin/accounts/{id}/delete", s.handleAdminDeleteAccount)
	s.mux.HandleFunc("POST /admin/settings", s.handleAdminSaveSettings)
	s.mux.HandleFunc("POST /admin/api-token/generate", s.handleAdminGenerateAPIToken)
	s.mux.HandleFunc("POST /admin/wake-token/generate", s.handleAdminGenerateWakeToken)
	s.mux.HandleFunc("GET /admin/logs", s.handleAdminLogs)
	s.mux.HandleFunc("POST /admin/logs/level", s.handleAdminSetLogLevel)
	s.mux.HandleFunc("GET /admin/vehicles/{id}/parking-photos", s.handleAdminParkingPhotosList)
	s.mux.HandleFunc("GET /admin/vehicles/{id}/parking-photos/{type}", s.handleAdminParkingPhotoImage)

	// Read-only Bearer-authenticated API (supports live hot-reloaded API Token).
	s.mux.HandleFunc("GET /api/v1/vehicles", s.requireAPIToken(s.handleListVehicles))
	s.mux.HandleFunc("GET /api/v1/vehicles/{id}/status", s.requireAPIToken(s.handleVehicleStatus))
	s.mux.HandleFunc("GET /api/v1/trips", s.requireAPIToken(s.handleTrips))
	s.mux.HandleFunc("GET /api/v1/charges", s.requireAPIToken(s.handleCharges))
	s.mux.HandleFunc("GET /api/v1/efficiency", s.requireAPIToken(s.handleEfficiency))
	s.mux.HandleFunc("GET /api/v1/drain", s.requireAPIToken(s.handleDrain))
	s.mux.HandleFunc("GET /api/v1/footprint", s.requireAPIToken(s.handleFootprint))
	s.mux.HandleFunc("GET /api/v1/maintenance", s.requireAPIToken(s.handleMaintenance))
	s.mux.HandleFunc("GET /api/v1/home-chargers", s.requireAPIToken(s.handleHomeChargers))
	s.mux.HandleFunc("GET /api/v1/ad-progress", s.requireAPIToken(s.handleADProgress))
	s.mux.HandleFunc("GET /api/v1/daily-ad", s.requireAPIToken(s.handleDailyAD))
	s.mux.HandleFunc("GET /api/v1/care", s.requireAPIToken(s.handleCare))
	s.mux.HandleFunc("GET /api/v1/configs", s.requireAPIToken(s.handleConfigs))
	s.mux.HandleFunc("GET /api/v1/report", s.requireAPIToken(s.handleReport))
	s.mux.HandleFunc("GET /api/v1/events", s.requireAPIToken(s.handleEvents))
	s.mux.HandleFunc("GET /api/v1/health", s.requireAPIToken(s.handleHealth))

	// Sleep-safe wake-hint endpoint (strictly requires independent MIMATE_WAKE_TOKEN; disabled if empty).
	s.mux.HandleFunc("POST /api/v1/vehicles/{id}/wake-hint", s.requireWakeToken(s.handleWakeHint))

	// Optional Streamable HTTP MCP endpoint (supports live hot-reloaded API Token).
	if s.cfg.EnableHTTPMCP {
		s.mux.Handle("POST /mcp", mcp.NewServer(s.querier).HTTPHandlerFunc(s.apiToken))
	}
}

func (s *Server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	csrf := s.ensurePreAuthCSRF(w, r)
	_ = s.templates.ExecuteTemplate(w, "login.html", map[string]string{
		"CSRFToken": csrf,
		"AssetVer":  s.assetVer,
		"Version":   s.cfg.Version,
	})
}

func (s *Server) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	csrfCookie, err := r.Cookie("mimate_csrf")
	csrfForm := r.FormValue("csrf_token")
	if err != nil || csrfCookie.Value == "" || subtle.ConstantTimeCompare([]byte(csrfCookie.Value), []byte(csrfForm)) != 1 {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	if s.cfg.AdminPassword == "" {
		_ = s.templates.ExecuteTemplate(w, "login.html", map[string]string{
			"CSRFToken": csrfCookie.Value,
			"AssetVer":  s.assetVer,
			"Version":   s.cfg.Version,
			"Error":     "管理员密码未配置，请先设置 MIMATE_ADMIN_PASSWORD 环境变量",
		})
		return
	}

	ip := clientIP(r)
	now := time.Now()
	if s.isLoginRateLimited(ip, now) {
		slog.Warn("admin_login_rate_limited", "module", "web")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = s.templates.ExecuteTemplate(w, "login.html", map[string]string{
			"CSRFToken": csrfCookie.Value,
			"AssetVer":  s.assetVer,
			"Version":   s.cfg.Version,
			"Error":     "登录尝试过于频繁，请 5 分钟后再试",
		})
		return
	}

	userOK := subtle.ConstantTimeCompare([]byte(r.FormValue("username")), []byte(s.cfg.AdminUser)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(r.FormValue("password")), []byte(s.cfg.AdminPassword)) == 1
	if !userOK || !passOK {
		s.recordLoginFailure(ip, now)
		slog.Warn("admin_login_failed", "module", "web", "reason", "invalid_credentials")
		w.WriteHeader(http.StatusUnauthorized)
		_ = s.templates.ExecuteTemplate(w, "login.html", map[string]string{
			"CSRFToken": csrfCookie.Value,
			"AssetVer":  s.assetVer,
			"Version":   s.cfg.Version,
			"Error":     "用户名或密码错误",
		})
		return
	}
	s.clearLoginFailures(ip)
	slog.Info("admin_login_ok", "module", "web")

	sid := randomToken(32)
	csrf := randomToken(24)
	s.mu.Lock()
	for k, v := range s.sessions {
		if now.After(v.ExpiresAt) {
			delete(s.sessions, k)
		}
	}
	if len(s.sessions) >= maxActiveSess {
		oldestKey := ""
		var oldestExp time.Time
		for k, v := range s.sessions {
			if oldestKey == "" || v.ExpiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.ExpiresAt
			}
		}
		if oldestKey != "" {
			delete(s.sessions, oldestKey)
		}
	}
	s.sessions[sid] = sessionData{
		Username:  s.cfg.AdminUser,
		CSRFToken: csrf,
		ExpiresAt: now.Add(24 * time.Hour),
	}
	s.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sid,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	sess, sid, ok := s.currentSession(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil || subtle.ConstantTimeCompare([]byte(r.FormValue("csrf_token")), []byte(sess.CSRFToken)) != 1 {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	delete(s.sessions, sid)
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: "", Path: "/", HttpOnly: true, MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	sess, sid, ok := s.currentSession(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	var generatedAPIToken, generatedWakeToken string
	if sess.LastGeneratedAPIToken != "" || sess.LastGeneratedWakeToken != "" {
		generatedAPIToken = sess.LastGeneratedAPIToken
		generatedWakeToken = sess.LastGeneratedWakeToken
		s.mu.Lock()
		if cur, exists := s.sessions[sid]; exists {
			cur.LastGeneratedAPIToken = ""
			cur.LastGeneratedWakeToken = ""
			s.sessions[sid] = cur
		}
		s.mu.Unlock()
	}
	vehicles, _ := s.querier.ListVehicles(r.Context())
	health, _ := s.querier.GetSystemHealth(r.Context())
	charges, _ := s.querier.QueryCharges(r.Context(), query.ChargeFilter{Limit: 20})
	var accounts []storage.AccountHealthRecord
	var geofences []storage.GeofenceRecord
	var tariffs []storage.TariffPlanRecord
	var homeChargers []storage.HomeChargerAdminRecord
	if s.admin != nil {
		accounts, _ = s.admin.ListAccountsSummary(r.Context())
		geofences, _ = s.admin.ListGeofences(r.Context())
		tariffs, _ = s.admin.ListTariffPlans(r.Context())
		homeChargers, _ = s.admin.ListHomeChargersAdmin(r.Context())
	}
	var settings storage.RuntimeSettings
	hasSettings := false
	if s.settingsMgr != nil {
		hasSettings = true
		loaded, _ := s.settingsMgr.LoadSettings(r.Context())
		settings = loaded.Redacted()
	}
	var pendingQR *provider.QRLoginStatus
	if sess.PendingQRID != "" && s.onboarder != nil {
		if st, ok := s.onboarder.GetQRLoginStatus(sess.PendingQRID); ok && st.Status == "pending" {
			cp := st
			pendingQR = &cp
		} else {
			s.setSessionPendingQR(r, "")
		}
	}
	type mapFence struct {
		ID     int64   `json:"id"`
		Name   string  `json:"name"`
		Lat    float64 `json:"lat"`
		Lon    float64 `json:"lon"`
		Radius float64 `json:"radius"`
	}
	mapInit := struct {
		DefaultLat float64    `json:"defaultLat"`
		DefaultLon float64    `json:"defaultLon"`
		HasVehicle bool       `json:"hasVehicle"`
		VehicleLat float64    `json:"vehicleLat"`
		VehicleLon float64    `json:"vehicleLon"`
		Geofences  []mapFence `json:"geofences"`
	}{
		DefaultLat: 39.9042,
		DefaultLon: 116.4074,
		Geofences:  make([]mapFence, 0, len(geofences)),
	}
	for _, g := range geofences {
		if g.Kind == "circle" && g.RadiusMeters > 0 {
			mapInit.Geofences = append(mapInit.Geofences, mapFence{
				ID:     g.ID,
				Name:   g.Name,
				Lat:    g.CenterLat,
				Lon:    g.CenterLon,
				Radius: g.RadiusMeters,
			})
		}
	}
	for _, v := range vehicles {
		if st, serr := s.querier.GetLatestStatus(r.Context(), v.ID); serr == nil && st.WGS84Lat != nil && st.WGS84Lon != nil {
			mapInit.HasVehicle = true
			mapInit.VehicleLat = *st.WGS84Lat
			mapInit.VehicleLon = *st.WGS84Lon
			mapInit.DefaultLat = *st.WGS84Lat
			mapInit.DefaultLon = *st.WGS84Lon
			break
		}
	}
	if !mapInit.HasVehicle && len(mapInit.Geofences) > 0 {
		mapInit.DefaultLat = mapInit.Geofences[0].Lat
		mapInit.DefaultLon = mapInit.Geofences[0].Lon
	}
	mapInitBytes, _ := json.Marshal(mapInit)

	logLevel := "info"
	if s.logBuf != nil {
		logLevel = s.logBuf.Level()
	}
	care, _ := s.querier.GetVehicleCare(r.Context(), 0)
	configs, _ := s.querier.GetVehicleConfigs(r.Context(), 0)
	reports, _ := s.querier.GetMonthlyReports(r.Context(), 0, 12)
	reportAgg := summarizeReports(reports)
	reportMD := buildReportMarkdown(reports, reportAgg)
	haYAML := buildHALovelaceYAML(vehicles)

	_ = s.templates.ExecuteTemplate(w, "index.html", map[string]interface{}{
		"CSRFToken":          sess.CSRFToken,
		"AssetVer":           s.assetVer,
		"Version":            s.cfg.Version,
		"GrafanaURL":         s.grafanaURL(),
		"Vehicles":           vehicles,
		"Accounts":           accounts,
		"Health":             health,
		"Charges":            charges,
		"Geofences":          geofences,
		"TariffPlans":        tariffs,
		"HomeChargers":       homeChargers,
		"Care":               care,
		"Configs":            configs,
		"Reports":            reports,
		"ReportAgg":          reportAgg,
		"ReportMD":           reportMD,
		"HALovelaceYAML":     haYAML,
		"HasPhotos":          s.photoProv != nil,
		"MapInitJSON":        string(mapInitBytes),
		"HasAdmin":           s.admin != nil,
		"HasBackfill":        s.onBackfill != nil,
		"HasOnboarder":       s.onboarder != nil,
		"HasSettings":        hasSettings,
		"Settings":           settings,
		"PendingLoginID":     sess.PendingLoginID,
		"PendingQR":          pendingQR,
		"HasNotifier":        s.notifierActive(),
		"HasLogBuffer":       s.logBuf != nil,
		"LogLevel":           logLevel,
		"HasAPIToken":        s.apiToken() != "",
		"GeneratedAPIToken":  generatedAPIToken,
		"HasWakeToken":       s.wakeToken() != "",
		"GeneratedWakeToken": generatedWakeToken,
		"Flash":              r.URL.Query().Get("msg"),
	})
}

func (s *Server) requireAdminCSRF(w http.ResponseWriter, r *http.Request) (sessionData, bool) {
	sess, _, ok := s.currentSession(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return sessionData{}, false
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return sessionData{}, false
	}
	csrfForm := r.FormValue("csrf_token")
	if csrfForm == "" || subtle.ConstantTimeCompare([]byte(csrfForm), []byte(sess.CSRFToken)) != 1 {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return sessionData{}, false
	}
	return sess, true
}

func redirectMsg(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

func redirectMsgTab(w http.ResponseWriter, r *http.Request, msg, tab string) {
	http.Redirect(w, r, "/?msg="+url.QueryEscape(msg)+"#"+tab, http.StatusSeeOther)
}

func (s *Server) handleAdminCreateGeofence(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	lat, err1 := strconv.ParseFloat(r.FormValue("center_lat"), 64)
	lon, err2 := strconv.ParseFloat(r.FormValue("center_lon"), 64)
	rad, err3 := strconv.ParseFloat(r.FormValue("radius_meters"), 64)
	if name == "" || err1 != nil || err2 != nil || err3 != nil || rad <= 0 {
		http.Error(w, "invalid geofence input", http.StatusBadRequest)
		return
	}
	var planID *int64
	if rawPlan := strings.TrimSpace(r.FormValue("tariff_plan_id")); rawPlan != "" {
		if id, perr := strconv.ParseInt(rawPlan, 10, 64); perr == nil && id > 0 {
			planID = &id
		}
	}
	if _, err := s.admin.CreateCircleGeofence(r.Context(), name, lat, lon, rad, planID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectMsgTab(w, r, "已添加地理围栏："+name, "tab-energy")
}

func (s *Server) handleAdminSaveGeofence(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	id, _ := strconv.ParseInt(strings.TrimSpace(r.FormValue("id")), 10, 64)
	name := strings.TrimSpace(r.FormValue("name"))
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(r.FormValue("center_lat")), 64)
	lon, err2 := strconv.ParseFloat(strings.TrimSpace(r.FormValue("center_lon")), 64)
	rad, err3 := strconv.ParseFloat(strings.TrimSpace(r.FormValue("radius_meters")), 64)
	if name == "" || err1 != nil || err2 != nil || err3 != nil || rad <= 0 {
		http.Error(w, "invalid geofence input", http.StatusBadRequest)
		return
	}
	var planID *int64
	if rawPlan := strings.TrimSpace(r.FormValue("tariff_plan_id")); rawPlan != "" {
		if pid, perr := strconv.ParseInt(rawPlan, 10, 64); perr == nil && pid > 0 {
			planID = &pid
		}
	}
	if id > 0 {
		if err := s.admin.UpdateGeofence(r.Context(), id, name, lat, lon, rad, planID); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		redirectMsgTab(w, r, "已保存地理围栏："+name, "tab-energy")
		return
	}
	if _, err := s.admin.CreateCircleGeofence(r.Context(), name, lat, lon, rad, planID); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectMsgTab(w, r, "已添加地理围栏："+name, "tab-energy")
}

func (s *Server) handleAdminNearbyStations(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.currentSession(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if s.stationProv == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "超充/充电站查询暂不可用（需先绑定有效车辆账号）"})
		return
	}
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(r.URL.Query().Get("lat")), 64)
	lon, err2 := strconv.ParseFloat(strings.TrimSpace(r.URL.Query().Get("lon")), 64)
	if err1 != nil || err2 != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid coordinates"})
		return
	}
	keyword := strings.TrimSpace(r.URL.Query().Get("keyword"))
	stations, err := s.stationProv.SearchNearbyStations(r.Context(), lat, lon, keyword)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"stations": stations})
}

func (s *Server) handleAdminStationDetail(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.currentSession(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if s.stationProv == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "充电站详情查询暂不可用"})
		return
	}
	sid := strings.TrimSpace(r.PathValue("id"))
	if sid == "" || len(sid) > 64 || strings.ContainsAny(sid, "/\\ ") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid station id"})
		return
	}
	detail, err := s.stationProv.GetStationDetail(r.Context(), sid)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleAdminCreateGeofenceFromStation(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil || s.stationProv == nil {
		http.Error(w, "station provider or admin store not configured", http.StatusServiceUnavailable)
		return
	}
	sid := strings.TrimSpace(r.FormValue("station_id"))
	if sid == "" || len(sid) > 64 || strings.ContainsAny(sid, "/\\ ") {
		http.Error(w, "invalid station id", http.StatusBadRequest)
		return
	}
	rad := 150.0
	if rawRad := strings.TrimSpace(r.FormValue("radius_meters")); rawRad != "" {
		if v, err := strconv.ParseFloat(rawRad, 64); err == nil && v > 0 && v <= 5000 {
			rad = v
		}
	}
	importTariff := true
	if rawImp := strings.ToLower(strings.TrimSpace(r.FormValue("import_tariff"))); rawImp == "false" || rawImp == "0" || rawImp == "off" {
		importTariff = false
	}
	detail, err := s.stationProv.GetStationDetail(r.Context(), sid)
	if err != nil {
		redirectMsgTab(w, r, "获取充电站详情失败："+err.Error(), "tab-energy")
		return
	}
	fenceName := strings.TrimSpace(r.FormValue("name"))
	if fenceName == "" {
		fenceName = detail.StationName
	}
	if fenceName == "" {
		fenceName = "充电站 " + sid
	}
	var planID *int64
	periodsAdded := 0
	if importTariff && len(detail.PricePeriods) > 0 {
		planName := fenceName + " (分时)"
		desc := "自动导入自小米充电站：" + detail.StationID
		if detail.Operator != "" {
			desc += " · " + detail.Operator
		}
		if detail.ParkFee != "" {
			desc += " · " + detail.ParkFee
		}
		if pid, perr := s.admin.CreateTariffPlan(r.Context(), planName, "CNY", desc); perr == nil {
			planID = &pid
			for _, p := range detail.PricePeriods {
				if _, aerr := s.admin.AddTariffPeriod(r.Context(), pid, p.Label, 127, p.StartMinute, p.EndMinute, p.TotalPrice); aerr == nil {
					periodsAdded++
				}
			}
		} else {
			slog.Warn("station_tariff_create_failed", "module", "web", "station_id", sid, "err", perr.Error())
		}
	}
	if _, err := s.admin.CreateCircleGeofence(r.Context(), fenceName, detail.WGS84Lat, detail.WGS84Lon, rad, planID); err != nil {
		redirectMsgTab(w, r, "创建地理围栏失败："+err.Error(), "tab-energy")
		return
	}
	if _, err := s.runEnrichmentFast(r.Context()); err != nil {
		slog.Warn("station_recalculate_failed", "module", "web", "err", err.Error())
	}
	if periodsAdded > 0 {
		redirectMsgTab(w, r, fmt.Sprintf("已创建超充/充电站围栏「%s」并预设 %d 个峰谷时段", fenceName, periodsAdded), "tab-energy")
		return
	}
	redirectMsgTab(w, r, "已创建充电站围栏："+fenceName, "tab-energy")
}

func (s *Server) handleAdminDeleteGeofence(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid geofence id", http.StatusBadRequest)
		return
	}
	if err := s.admin.DeleteGeofence(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectMsgTab(w, r, "已删除地理围栏", "tab-energy")
}

func (s *Server) handleAdminCreateTariff(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	currency := strings.TrimSpace(r.FormValue("currency"))
	desc := strings.TrimSpace(r.FormValue("description"))
	if _, err := s.admin.CreateTariffPlan(r.Context(), name, currency, desc); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectMsgTab(w, r, "已创建电价方案："+name, "tab-energy")
}

func (s *Server) handleAdminAddTariffPeriod(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	planID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || planID <= 0 {
		http.Error(w, "invalid tariff plan id", http.StatusBadRequest)
		return
	}
	label := strings.TrimSpace(r.FormValue("label"))
	dayMask, _ := strconv.Atoi(r.FormValue("day_mask"))
	if dayMask <= 0 || dayMask > 127 {
		dayMask = 127
	}
	startMin, err1 := parseHHMMMinute(r.FormValue("start_time"))
	endMin, err2 := parseHHMMMinute(r.FormValue("end_time"))
	price, err3 := strconv.ParseFloat(r.FormValue("price_per_kwh"), 64)
	if err1 != nil || err2 != nil || err3 != nil || price < 0 {
		http.Error(w, "invalid tariff period input", http.StatusBadRequest)
		return
	}
	if _, err := s.admin.AddTariffPeriod(r.Context(), planID, label, dayMask, startMin, endMin, price); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectMsgTab(w, r, "已添加分时电价时段", "tab-energy")
}

func (s *Server) handleAdminDeleteTariff(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid tariff plan id", http.StatusBadRequest)
		return
	}
	if err := s.admin.DeleteTariffPlan(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectMsgTab(w, r, "已删除电价方案", "tab-energy")
}

func (s *Server) handleAdminDeleteTariffPeriod(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	periodID, err := strconv.ParseInt(r.PathValue("periodId"), 10, 64)
	if err != nil || periodID <= 0 {
		http.Error(w, "invalid period id", http.StatusBadRequest)
		return
	}
	if err := s.admin.DeleteTariffPeriod(r.Context(), periodID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectMsgTab(w, r, "已删除分时时段", "tab-energy")
}

type tariffSavePayload struct {
	ID                int64   `json:"id"`
	Name              string  `json:"name"`
	Currency          string  `json:"currency"`
	Description       string  `json:"description"`
	AnnualTierBaseKWh float64 `json:"annual_tier_base_kwh"`
	Periods           []struct {
		Label       string  `json:"label"`
		DayMask     int     `json:"day_mask"`
		StartTime   string  `json:"start_time"`
		EndTime     string  `json:"end_time"`
		PricePerKWh float64 `json:"price_per_kwh"`
	} `json:"periods"`
	AnnualTiers []struct {
		TierIndex int      `json:"tier_index"`
		Label     string   `json:"label"`
		MinKWh    float64  `json:"min_kwh"`
		MaxKWh    *float64 `json:"max_kwh"`
		PriceMode string   `json:"price_mode"`
		Rate      float64  `json:"rate"`
	} `json:"annual_tiers"`
}

func (s *Server) handleAdminSaveTariff(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	raw := strings.TrimSpace(r.FormValue("payload"))
	if raw == "" {
		http.Error(w, "missing tariff payload", http.StatusBadRequest)
		return
	}
	var in tariffSavePayload
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		http.Error(w, "invalid tariff JSON", http.StatusBadRequest)
		return
	}
	rec := storage.TariffPlanRecord{
		ID:                in.ID,
		Name:              strings.TrimSpace(in.Name),
		Currency:          strings.TrimSpace(in.Currency),
		Description:       strings.TrimSpace(in.Description),
		AnnualTierBaseKWh: in.AnnualTierBaseKWh,
	}
	for _, p := range in.Periods {
		sMin, eMin, err := parseTimeWindow(p.StartTime, p.EndTime)
		if err != nil {
			http.Error(w, "invalid period time: "+err.Error(), http.StatusBadRequest)
			return
		}
		mask := p.DayMask
		if mask <= 0 || mask > 127 {
			mask = 127
		}
		rec.Periods = append(rec.Periods, storage.TariffPeriodRecord{
			Label:       strings.TrimSpace(p.Label),
			DayMask:     mask,
			StartMinute: sMin,
			EndMinute:   eMin,
			PricePerKWh: p.PricePerKWh,
		})
	}
	for i, tr := range in.AnnualTiers {
		idx := tr.TierIndex
		if idx <= 0 {
			idx = i + 1
		}
		rec.AnnualTiers = append(rec.AnnualTiers, storage.TariffAnnualTierRecord{
			TierIndex: idx,
			Label:     strings.TrimSpace(tr.Label),
			MinKWh:    tr.MinKWh,
			MaxKWh:    tr.MaxKWh,
			PriceMode: strings.TrimSpace(tr.PriceMode),
			Rate:      tr.Rate,
		})
	}
	if _, err := s.admin.SaveTariffPlan(r.Context(), rec); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	msg := "已创建电价方案：" + rec.Name
	if rec.ID > 0 {
		msg = "已保存电价方案：" + rec.Name
	}
	redirectMsgTab(w, r, msg, "tab-energy")
}

func (s *Server) handleAdminUpdateTariffBase(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	planID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	baseKWh, berr := strconv.ParseFloat(strings.TrimSpace(r.FormValue("annual_tier_base_kwh")), 64)
	if err != nil || planID <= 0 || berr != nil || baseKWh < 0 {
		http.Error(w, "invalid annual tier base kWh", http.StatusBadRequest)
		return
	}
	if err := s.admin.UpdateTariffAnnualBase(r.Context(), planID, baseKWh); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectMsgTab(w, r, "已更新年初基础用电偏移量", "tab-energy")
}

func (s *Server) handleAdminAddTariffTier(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	planID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	tierIdx, ierr := strconv.Atoi(strings.TrimSpace(r.FormValue("tier_index")))
	label := strings.TrimSpace(r.FormValue("label"))
	minKWh, merr := strconv.ParseFloat(strings.TrimSpace(r.FormValue("min_kwh")), 64)
	rate, rerr := strconv.ParseFloat(strings.TrimSpace(r.FormValue("rate")), 64)
	priceMode := strings.ToLower(strings.TrimSpace(r.FormValue("price_mode")))
	if err != nil || planID <= 0 || ierr != nil || tierIdx <= 0 || label == "" || merr != nil || rerr != nil || minKWh < 0 {
		http.Error(w, "invalid annual tier input", http.StatusBadRequest)
		return
	}
	if priceMode != "surcharge" && priceMode != "override" {
		http.Error(w, "invalid price mode", http.StatusBadRequest)
		return
	}
	var maxKWh *float64
	if rawMax := strings.TrimSpace(r.FormValue("max_kwh")); rawMax != "" {
		v, perr := strconv.ParseFloat(rawMax, 64)
		if perr != nil || v <= minKWh {
			http.Error(w, "invalid max_kwh", http.StatusBadRequest)
			return
		}
		maxKWh = &v
	}
	if _, err := s.admin.AddTariffAnnualTier(r.Context(), planID, tierIdx, label, minKWh, maxKWh, priceMode, rate); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectMsgTab(w, r, "已保存按年阶梯电价档位", "tab-energy")
}

func (s *Server) handleAdminDeleteTariffTier(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	tierID, err := strconv.ParseInt(r.PathValue("tierId"), 10, 64)
	if err != nil || tierID <= 0 {
		http.Error(w, "invalid tier id", http.StatusBadRequest)
		return
	}
	if err := s.admin.DeleteTariffAnnualTier(r.Context(), tierID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectMsgTab(w, r, "已删除阶梯档位", "tab-energy")
}

func (s *Server) handleAdminBindWallboxTariff(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	chargerID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || chargerID <= 0 {
		http.Error(w, "invalid charger id", http.StatusBadRequest)
		return
	}
	var planID *int64
	if raw := strings.TrimSpace(r.FormValue("tariff_plan_id")); raw != "" {
		pid, perr := strconv.ParseInt(raw, 10, 64)
		if perr != nil || pid <= 0 {
			http.Error(w, "invalid tariff plan id", http.StatusBadRequest)
			return
		}
		planID = &pid
	}
	if err := s.admin.BindHomeChargerTariff(r.Context(), chargerID, planID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectMsgTab(w, r, "已更新家充桩绑定电价，点击「重算围栏与电费」生效", "tab-energy")
}

// handleAdminMapTile proxies OpenStreetMap raster tiles server-side with an OSM-compliant
// User-Agent and bounded in-memory cache so the browser avoids 403 Blocked responses
// caused by strict Referrer-Policy: no-referrer headers.
func (s *Server) handleAdminMapTile(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.currentSession(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	z, zErr := strconv.Atoi(r.PathValue("z"))
	x, xErr := strconv.Atoi(r.PathValue("x"))
	yRaw := strings.TrimSuffix(r.PathValue("y"), ".png")
	y, yErr := strconv.Atoi(yRaw)
	if zErr != nil || xErr != nil || yErr != nil || z < 3 || z > 18 {
		http.Error(w, "invalid tile coords", http.StatusBadRequest)
		return
	}
	maxTile := 1 << z
	if x < 0 || x >= maxTile || y < 0 || y >= maxTile {
		http.Error(w, "tile out of range", http.StatusBadRequest)
		return
	}

	key := fmt.Sprintf("%d/%d/%d", z, x, y)
	now := time.Now()
	s.tileCacheMu.Lock()
	if entry, ok := s.tileCache[key]; ok && now.Before(entry.expiresAt) {
		data := entry.data
		s.tileCacheMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Tile-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	s.tileCacheMu.Unlock()

	base := strings.TrimRight(s.tileBaseURL, "/")
	reqURL := fmt.Sprintf("%s/%d/%d/%d.png", base, z, x, y)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, reqURL, nil)
	if err != nil {
		http.Error(w, "bad tile request", http.StatusInternalServerError)
		return
	}
	req.Header.Set("User-Agent", "MiMate/0.18.0 (+https://github.com/MakeDieOrz/mimate)")
	req.Header.Set("Accept", "image/png,*/*")

	client := s.tileClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "tile upstream unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, "tile upstream error", http.StatusBadGateway)
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil || len(data) == 0 {
		http.Error(w, "empty tile response", http.StatusBadGateway)
		return
	}

	s.tileCacheMu.Lock()
	if len(s.tileCache) >= maxTileCacheSize {
		// Evict expired entries first; if still full, drop an arbitrary key.
		for k, v := range s.tileCache {
			if now.After(v.expiresAt) {
				delete(s.tileCache, k)
			}
		}
		if len(s.tileCache) >= maxTileCacheSize {
			for k := range s.tileCache {
				delete(s.tileCache, k)
				break
			}
		}
	}
	s.tileCache[key] = cachedTile{data: data, expiresAt: now.Add(7 * 24 * time.Hour)}
	s.tileCacheMu.Unlock()

	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Tile-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleAdminUpdateChargeCost(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cost, cerr := strconv.ParseFloat(r.FormValue("manual_cost"), 64)
	if err != nil || id <= 0 || cerr != nil || cost < 0 {
		http.Error(w, "invalid charge cost input", http.StatusBadRequest)
		return
	}
	pointsRaw := strings.ToLower(strings.TrimSpace(r.FormValue("points_used")))
	pointsUsed := pointsRaw == "on" || pointsRaw == "true" || pointsRaw == "1"
	if err := s.admin.UpdateChargeManualCost(r.Context(), id, cost, pointsUsed); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectMsgTab(w, r, "已更新充电实付金额", "tab-charges")
}

func (s *Server) handleAdminWakeVehicle(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid vehicle id", http.StatusBadRequest)
		return
	}
	if s.scheduler == nil {
		http.Error(w, "scheduler unavailable", http.StatusServiceUnavailable)
		return
	}
	if s.scheduler.WakeHint(id, time.Now().UTC()) {
		redirectMsgTab(w, r, "已发送唤醒提示（恢复轮询）", "tab-overview")
		return
	}
	redirectMsgTab(w, r, "车辆当前未处于休眠挂起态", "tab-overview")
}

func (s *Server) handleAdminUpdateVehicle(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid vehicle id", http.StatusBadRequest)
		return
	}
	displayName := strings.TrimSpace(r.FormValue("display_name"))
	var capPtr *float64
	if rawCap := strings.TrimSpace(r.FormValue("battery_capacity_kwh")); rawCap != "" {
		v, perr := strconv.ParseFloat(rawCap, 64)
		if perr != nil || v <= 0 {
			http.Error(w, "invalid battery_capacity_kwh", http.StatusBadRequest)
			return
		}
		capPtr = &v
	}
	enabledRaw := strings.ToLower(strings.TrimSpace(r.FormValue("enabled")))
	enabled := enabledRaw == "on" || enabledRaw == "true" || enabledRaw == "1"
	if err := s.admin.UpdateVehicleSettings(r.Context(), id, displayName, capPtr, enabled); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	redirectMsgTab(w, r, "已更新车辆设置", "tab-overview")
}

func (s *Server) handleAdminSync(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.onSync == nil {
		redirectMsg(w, r, "后台同步任务未启用")
		return
	}
	if !s.historyJobRunning.CompareAndSwap(false, true) {
		redirectMsg(w, r, "后台同步或历史回补正在进行中，请稍候")
		return
	}
	slog.Info("admin_manual_sync_triggered", "module", "web")
	go func() {
		defer s.historyJobRunning.Store(false)
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		s.onSync(sctx)
	}()
	redirectMsg(w, r, "已触发一次云端历史同步（后台执行）")
}

func (s *Server) handleAdminBackfill(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.onBackfill == nil {
		redirectMsg(w, r, "后台完整回补任务未启用")
		return
	}
	if !s.historyJobRunning.CompareAndSwap(false, true) {
		redirectMsg(w, r, "后台同步或历史回补正在进行中，请稍候")
		return
	}
	slog.Info("admin_manual_backfill_triggered", "module", "web")
	go func() {
		defer s.historyJobRunning.Store(false)
		bctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		s.onBackfill(bctx)
	}()
	redirectMsg(w, r, "已触发完整历史回补（后台执行，可在「运行日志」查看进度）")
}

type fastEnricher interface {
	RecalculateOfflineEnrichment(context.Context) (storage.EnrichmentReport, error)
	EnrichAddressesOnline(context.Context, int) int
}

func (s *Server) runEnrichmentFast(ctx context.Context) (storage.EnrichmentReport, error) {
	if fe, ok := s.admin.(fastEnricher); ok {
		rep, err := fe.RecalculateOfflineEnrichment(ctx)
		if err != nil {
			return rep, err
		}
		if s.onlineEnrichRunning.CompareAndSwap(false, true) {
			go func() {
				defer s.onlineEnrichRunning.Store(false)
				bctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				fe.EnrichAddressesOnline(bctx, 15)
			}()
		}
		return rep, nil
	}
	return s.admin.RecalculateEnrichment(ctx)
}

func (s *Server) handleAdminRecalculate(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	rep, err := s.runEnrichmentFast(r.Context())
	if err != nil {
		slog.Warn("admin_recalculate_failed", "module", "web", "err", err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	slog.Info("admin_recalculate_ok", "module", "web", "trips", rep.TripsEnriched, "parking", rep.ParkingEnriched, "charges_geofenced", rep.ChargesGeofenced, "charges_priced", rep.ChargesPriced)
	redirectMsg(w, r, fmt.Sprintf("重算完成：行程 %d · 停车 %d · 充电围栏 %d · 电费 %d", rep.TripsEnriched, rep.ParkingEnriched, rep.ChargesGeofenced, rep.ChargesPriced))
}

func (s *Server) handleAdminNotifyTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.onTestNotify == nil {
		redirectMsg(w, r, "尚未配置 Bark 或 Webhook 告警通道")
		return
	}
	nctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := s.onTestNotify(nctx); err != nil {
		redirectMsg(w, r, "测试告警发送失败："+err.Error())
		return
	}
	redirectMsg(w, r, "已发送测试告警（请检查 Bark / Webhook）")
}

func (s *Server) setSessionPendingLogin(r *http.Request, challengeID string) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[c.Value]; ok {
		sess.PendingLoginID = challengeID
		s.sessions[c.Value] = sess
	}
}

func (s *Server) setSessionPendingQR(r *http.Request, qid string) {
	ck, err := r.Cookie(sessionCookieName)
	if err != nil {
		return
	}
	s.mu.Lock()
	if sd, ok := s.sessions[ck.Value]; ok {
		sd.PendingQRID = qid
		s.sessions[ck.Value] = sd
	}
	s.mu.Unlock()
}

func (s *Server) handleAdminAccountQRStart(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.onboarder == nil {
		redirectMsgTab(w, r, "在线账号登录功能未启用（请确认主密钥与数据库已配置）", "tab-accounts")
		return
	}
	st, err := s.onboarder.StartQRLogin(
		r.Context(),
		strings.TrimSpace(r.FormValue("label")),
		strings.TrimSpace(r.FormValue("login_mode")),
		strings.TrimSpace(r.FormValue("device_profile")),
		strings.TrimSpace(r.FormValue("device_id")),
		strings.TrimSpace(r.FormValue("mobile_id")),
	)
	if err != nil {
		slog.Warn("admin_qr_start_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "生成二维码失败："+err.Error(), "tab-accounts")
		return
	}
	s.setSessionPendingQR(r, st.ID)
	slog.Info("admin_qr_start_ok", "module", "web")
	redirectMsgTab(w, r, "二维码已生成，请使用小米手机或小米汽车 App 扫码确认", "tab-accounts")
}

func (s *Server) handleAdminAccountQRStatus(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.currentSession(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if s.onboarder == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "failed", "message": "onboarder disabled"})
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	st, ok := s.onboarder.GetQRLoginStatus(id)
	if !ok {
		s.setSessionPendingQR(r, "")
		writeJSON(w, http.StatusOK, map[string]string{"status": "expired", "message": "二维码已过期，请重新生成"})
		return
	}
	if st.Status != "pending" {
		s.setSessionPendingQR(r, "")
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":         st.Status,
		"message":        st.Message,
		"vehicles_added": st.VehiclesAdded,
	})
}

func (s *Server) handleAdminAccountLoginStart(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.onboarder == nil {
		redirectMsgTab(w, r, "在线账号登录功能未启用（请确认主密钥与数据库已配置）", "tab-accounts")
		return
	}
	username := strings.TrimSpace(r.FormValue("username"))
	password := r.FormValue("password")
	label := strings.TrimSpace(r.FormValue("label"))
	loginMode := strings.TrimSpace(r.FormValue("login_mode"))
	deviceProfile := strings.TrimSpace(r.FormValue("device_profile"))
	cid, needSMS, count, err := s.onboarder.StartSMSLogin(r.Context(), username, password, label, loginMode, deviceProfile)
	if err != nil {
		slog.Warn("admin_sms_start_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "发起登录失败："+err.Error(), "tab-accounts")
		return
	}
	if needSMS {
		s.setSessionPendingLogin(r, cid)
		slog.Info("admin_sms_challenge_created", "module", "web")
		redirectMsgTab(w, r, "已发送短信验证码，请在下方输入验证码完成绑定", "tab-accounts")
		return
	}
	s.setSessionPendingLogin(r, "")
	slog.Info("admin_sms_login_direct_ok", "module", "web", "vehicles_added", count)
	redirectMsgTab(w, r, fmt.Sprintf("账号绑定成功，已同步 %d 辆车（后台正在回补历史数据）", count), "tab-accounts")
}

func (s *Server) handleAdminAccountLoginVerify(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireAdminCSRF(w, r)
	if !ok {
		return
	}
	if s.onboarder == nil {
		redirectMsgTab(w, r, "在线账号登录功能未启用", "tab-accounts")
		return
	}
	cid := strings.TrimSpace(r.FormValue("challenge_id"))
	if cid == "" {
		cid = sess.PendingLoginID
	}
	smsCode := strings.TrimSpace(r.FormValue("sms_code"))
	count, err := s.onboarder.VerifySMSLogin(r.Context(), cid, smsCode)
	s.setSessionPendingLogin(r, "")
	if err != nil {
		slog.Warn("admin_sms_verify_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "验证码校验失败："+err.Error(), "tab-accounts")
		return
	}
	slog.Info("admin_sms_verify_ok", "module", "web", "vehicles_added", count)
	redirectMsgTab(w, r, fmt.Sprintf("虚拟设备注册并绑定成功，发现 %d 辆车（后台正在回补历史数据）", count), "tab-accounts")
}

func (s *Server) handleAdminAccountImport(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.onboarder == nil {
		redirectMsgTab(w, r, "在线账号导入功能未启用", "tab-accounts")
		return
	}
	count, err := s.onboarder.ImportCredentials(
		r.Context(),
		r.FormValue("label"),
		r.FormValue("login_mode"),
		r.FormValue("device_profile"),
		r.FormValue("user_id"),
		r.FormValue("pass_token"),
		r.FormValue("device_id"),
		r.FormValue("mobile_id"),
		r.FormValue("c_user_id"),
	)
	if err != nil {
		slog.Warn("admin_account_import_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "凭据导入失败："+err.Error(), "tab-accounts")
		return
	}
	s.setSessionPendingLogin(r, "")
	slog.Info("admin_account_import_ok", "module", "web", "vehicles_added", count)
	redirectMsgTab(w, r, fmt.Sprintf("凭据已加密入库，发现 %d 辆车（后台正在回补历史数据）", count), "tab-accounts")
}

func (s *Server) handleAdminDeleteAccount(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.admin == nil {
		http.Error(w, "admin store not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid account id", http.StatusBadRequest)
		return
	}
	if err := s.admin.DeleteAccount(r.Context(), id); err != nil {
		slog.Warn("admin_account_delete_failed", "module", "web", "account_id", id, "err", err.Error())
		redirectMsgTab(w, r, "删除账号失败："+err.Error(), "tab-accounts")
		return
	}
	slog.Info("admin_account_deleted", "module", "web", "account_id", id)
	redirectMsgTab(w, r, "已删除账号并清除加密凭据（已采集的车辆历史数据已保留）", "tab-accounts")
}

func formBool(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "on" || v == "true" || v == "1" || v == "yes"
}

func (s *Server) handleAdminSaveSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.settingsMgr == nil {
		http.Error(w, "settings manager not configured", http.StatusServiceUnavailable)
		return
	}

	quietHours := strings.TrimSpace(r.FormValue("quiet_hours"))
	if qStart, qEnd := strings.TrimSpace(r.FormValue("quiet_start")), strings.TrimSpace(r.FormValue("quiet_end")); qStart != "" && qEnd != "" {
		quietHours = qStart + "-" + qEnd
	}
	if quietHours != "" {
		if _, _, ok := engine.ParseQuietHours(quietHours); !ok {
			redirectMsgTab(w, r, "保存失败：夜间免打扰时段格式无效（HH:MM-HH:MM）", "tab-settings")
			return
		}
	}

	safeFallback := 0
	if raw := strings.TrimSpace(r.FormValue("safe_fallback_minutes")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			redirectMsgTab(w, r, "保存失败：休眠兜底探测间隔必须为 ≥ 0 的整数分钟", "tab-settings")
			return
		}
		safeFallback = v
	}
	idleToSleep := 5
	if raw := strings.TrimSpace(r.FormValue("idle_to_sleep_minutes")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			redirectMsgTab(w, r, "保存失败：静置进入等待休眠时间必须为 > 0 的整数分钟", "tab-settings")
			return
		}
		idleToSleep = v
	}
	sleepPending := 12
	if raw := strings.TrimSpace(r.FormValue("sleep_pending_minutes")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			redirectMsgTab(w, r, "保存失败：等待休眠保护窗口必须为 > 0 的整数分钟", "tab-settings")
			return
		}
		sleepPending = v
	}

	grafanaURL := strings.TrimSpace(r.FormValue("grafana_url"))
	if grafanaURL == "" {
		grafanaURL = s.grafanaURL()
	}

	upd := storage.RuntimeSettingsUpdate{
		Settings: storage.RuntimeSettings{
			GrafanaURL:            grafanaURL,
			GeocodingEnabled:      formBool(r.FormValue("geocoding_enabled")),
			NominatimURL:          strings.TrimSpace(r.FormValue("nominatim_url")),
			QuietHours:            quietHours,
			SafeFallbackMinutes:   safeFallback,
			IdleToSleepMinutes:    idleToSleep,
			SleepPendingMinutes:   sleepPending,
			BarkURL:               strings.TrimSpace(r.FormValue("bark_url")),
			BarkGroup:             strings.TrimSpace(r.FormValue("bark_group")),
			BarkSound:             strings.TrimSpace(r.FormValue("bark_sound")),
			BarkIcon:              strings.TrimSpace(r.FormValue("bark_icon")),
			BarkTimeSensitive:     strings.TrimSpace(r.FormValue("bark_time_sensitive")),
			BarkAllowedHosts:      strings.TrimSpace(r.FormValue("bark_allowed_hosts")),
			WebhookURL:            strings.TrimSpace(r.FormValue("webhook_url")),
			WebhookSecret:         r.FormValue("webhook_secret"),
			WebhookAllowedHosts:   strings.TrimSpace(r.FormValue("webhook_allowed_hosts")),
			MQTTBroker:            strings.TrimSpace(r.FormValue("mqtt_broker")),
			MQTTUsername:          strings.TrimSpace(r.FormValue("mqtt_username")),
			MQTTPassword:          r.FormValue("mqtt_password"),
			MQTTTLS:               formBool(r.FormValue("mqtt_tls")),
			EnableClimateControl:  formBool(r.FormValue("enable_climate_control")),
			EnableSentryControl:   formBool(r.FormValue("enable_sentry_control")),
			EnableChargingControl: formBool(r.FormValue("enable_charging_control")),
			APIToken:              strings.TrimSpace(r.FormValue("api_token")),
			WakeToken:             strings.TrimSpace(r.FormValue("wake_token")),
		},
		ClearBarkURL:       formBool(r.FormValue("clear_bark_url")),
		ClearWebhookSecret: formBool(r.FormValue("clear_webhook_secret")),
		ClearMQTTPassword:  formBool(r.FormValue("clear_mqtt_password")),
		ClearAPIToken:      formBool(r.FormValue("clear_api_token")),
		ClearWakeToken:     formBool(r.FormValue("clear_wake_token")),
	}

	warnings, err := s.settingsMgr.SaveAndApplySettings(r.Context(), upd)
	if err != nil {
		slog.Warn("admin_settings_save_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "保存系统设置失败："+err.Error(), "tab-settings")
		return
	}
	slog.Info("admin_settings_saved", "module", "web", "warnings_count", len(warnings))
	if len(warnings) > 0 {
		redirectMsgTab(w, r, "系统设置已保存并热生效（提示："+strings.Join(warnings, "；")+"）", "tab-settings")
		return
	}
	redirectMsgTab(w, r, "系统设置已加密保存并即时热生效（无需重启容器）", "tab-settings")
}

func (s *Server) handleAdminGenerateAPIToken(w http.ResponseWriter, r *http.Request) {
	_, ok := s.requireAdminCSRF(w, r)
	if !ok {
		return
	}
	if s.settingsMgr == nil {
		redirectMsgTab(w, r, "系统设置存储未启用，请通过 MIMATE_API_TOKEN 环境变量配置", "tab-ha")
		return
	}
	_, sid, sok := s.currentSession(r)
	if !sok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	cur, err := s.settingsMgr.LoadSettings(r.Context())
	if err != nil {
		slog.Warn("admin_api_token_load_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "读取设置失败："+err.Error(), "tab-ha")
		return
	}
	tok := randomToken(32)
	cur.APIToken = tok
	if _, err := s.settingsMgr.SaveAndApplySettings(r.Context(), storage.RuntimeSettingsUpdate{Settings: cur}); err != nil {
		slog.Warn("admin_api_token_save_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "生成 API Token 失败："+err.Error(), "tab-ha")
		return
	}
	s.SetAPIToken(tok)
	s.mu.Lock()
	if sd, exists := s.sessions[sid]; exists {
		sd.LastGeneratedAPIToken = tok
		s.sessions[sid] = sd
	}
	s.mu.Unlock()
	slog.Info("admin_api_token_generated", "module", "web")
	redirectMsgTab(w, r, "已生成并启用新的 API Token（仅展示一次，请立即复制）", "tab-ha")
}

func (s *Server) handleAdminGenerateWakeToken(w http.ResponseWriter, r *http.Request) {
	_, ok := s.requireAdminCSRF(w, r)
	if !ok {
		return
	}
	if s.settingsMgr == nil {
		redirectMsgTab(w, r, "系统设置存储未启用，请通过 MIMATE_WAKE_TOKEN 环境变量配置", "tab-ha")
		return
	}
	_, sid, sok := s.currentSession(r)
	if !sok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	cur, err := s.settingsMgr.LoadSettings(r.Context())
	if err != nil {
		slog.Warn("admin_wake_token_load_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "读取设置失败："+err.Error(), "tab-ha")
		return
	}
	tok := randomToken(32)
	cur.WakeToken = tok
	if _, err := s.settingsMgr.SaveAndApplySettings(r.Context(), storage.RuntimeSettingsUpdate{Settings: cur}); err != nil {
		slog.Warn("admin_wake_token_save_failed", "module", "web", "err", err.Error())
		redirectMsgTab(w, r, "生成 Wake Token 失败："+err.Error(), "tab-ha")
		return
	}
	s.SetWakeToken(tok)
	s.mu.Lock()
	if sd, exists := s.sessions[sid]; exists {
		sd.LastGeneratedWakeToken = tok
		s.sessions[sid] = sd
	}
	s.mu.Unlock()
	slog.Info("admin_wake_token_generated", "module", "web")
	redirectMsgTab(w, r, "已生成并启用新的 Wake Token（仅展示一次，请立即复制）", "tab-ha")
}

func (s *Server) handleAdminLogs(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.currentSession(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if s.logBuf == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"level":   "info",
			"entries": []logging.Entry{},
		})
		return
	}
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n < 1 {
				n = 1
			} else if n > 400 {
				n = 400
			}
			limit = n
		}
	}
	level := strings.TrimSpace(r.URL.Query().Get("level"))
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"level":   s.logBuf.Level(),
		"entries": s.logBuf.List(limit, level),
	})
}

func (s *Server) handleAdminSetLogLevel(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminCSRF(w, r); !ok {
		return
	}
	if s.logBuf == nil {
		redirectMsgTab(w, r, "内存日志缓冲未启用", "tab-logs")
		return
	}
	lvl := strings.ToLower(strings.TrimSpace(r.FormValue("level")))
	if lvl != "info" && lvl != "debug" {
		http.Error(w, "invalid log level", http.StatusBadRequest)
		return
	}
	if err := s.logBuf.SetLevel(lvl); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	slog.Info("log_level_changed", "module", "web", "level", lvl)
	redirectMsgTab(w, r, "日志级别已切换为 "+strings.ToUpper(lvl), "tab-logs")
}

func parseHHMMMinute(s string) (int, error) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, ":") {
		parts := strings.SplitN(s, ":", 2)
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || h < 0 || h > 24 || m < 0 || m >= 60 {
			return 0, fmt.Errorf("invalid time %q", s)
		}
		total := h*60 + m
		if total > 1440 {
			return 0, fmt.Errorf("invalid time %q", s)
		}
		return total, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v > 1440 {
		return 0, fmt.Errorf("invalid minute %q", s)
	}
	return v, nil
}

// parseTimeWindow parses HH:MM start/end strings from native <input type="time"> controls.
// "00:00"–"00:00" represents full-day 0..1440, and ending at "00:00" after a non-zero
// start maps to midnight 24:00 (1440). Overnight windows (e.g. 22:00–07:00) stay intact.
func parseTimeWindow(startStr, endStr string) (int, int, error) {
	sMin, err := parseHHMMMinute(startStr)
	if err != nil {
		return 0, 0, err
	}
	eMin, err := parseHHMMMinute(endStr)
	if err != nil {
		return 0, 0, err
	}
	if sMin == 1440 {
		sMin = 0
	}
	if eMin == 0 {
		eMin = 1440
	}
	if sMin == eMin {
		return 0, 0, fmt.Errorf("start and end time cannot match (%s)", startStr)
	}
	return sMin, eMin, nil
}

func formatDayMaskZH(mask int) string {
	if mask <= 0 || mask == 127 {
		return "每天"
	}
	if mask == 31 {
		return "工作日"
	}
	if mask == 96 {
		return "周末"
	}
	names := []string{"一", "二", "三", "四", "五", "六", "日"}
	var picked []string
	for i, n := range names {
		if mask&(1<<uint(i)) != 0 {
			picked = append(picked, n)
		}
	}
	if len(picked) == 0 {
		return "每天"
	}
	return "周" + strings.Join(picked, "、")
}

func (s *Server) handleListVehicles(w http.ResponseWriter, r *http.Request) {
	v, err := s.querier.ListVehicles(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleVehicleStatus(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid vehicle id"})
		return
	}
	st, err := s.querier.GetLatestStatus(r.Context(), id)
	if errors.Is(err, query.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "vehicle status not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func parseOptionalRFC3339(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return &t
	}
	return nil
}

func (s *Server) handleTrips(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	trips, err := s.querier.QueryTrips(r.Context(), query.TripFilter{
		VehicleID: vid,
		From:      parseOptionalRFC3339(r.URL.Query().Get("from")),
		To:        parseOptionalRFC3339(r.URL.Query().Get("to")),
		Limit:     limit,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, trips)
}

func (s *Server) handleCharges(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	geofence := r.URL.Query().Get("geofence")
	charges, err := s.querier.QueryCharges(r.Context(), query.ChargeFilter{
		VehicleID: vid,
		Geofence:  geofence,
		From:      parseOptionalRFC3339(r.URL.Query().Get("from")),
		To:        parseOptionalRFC3339(r.URL.Query().Get("to")),
		Limit:     limit,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, charges)
}

func (s *Server) handleEfficiency(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	stats, err := s.querier.GetEfficiencyStats(r.Context(), vid, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleFootprint(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	entries, err := s.querier.GetFootprintSummary(r.Context(), vid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handleDrain(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	drain, err := s.querier.GetParkingDrain(r.Context(), vid, days)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, drain)
}

func (s *Server) handleMaintenance(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	items, err := s.querier.GetMaintenance(r.Context(), vid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleHomeChargers(w http.ResponseWriter, r *http.Request) {
	chargers, err := s.querier.ListHomeChargers(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, chargers)
}

func (s *Server) handleADProgress(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, err := s.querier.GetADProgress(r.Context(), vid, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handleDailyAD(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.querier.GetDailyADStats(r.Context(), vid, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCare(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	care, err := s.querier.GetVehicleCare(r.Context(), vid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, care)
}

func (s *Server) handleConfigs(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	cfgs, err := s.querier.GetVehicleConfigs(r.Context(), vid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, cfgs)
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	reports, err := s.querier.GetMonthlyReports(r.Context(), vid, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, reports)
}

func (s *Server) handleAdminParkingPhotosList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.currentSession(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if s.photoProv == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "parking photos unavailable"})
		return
	}
	vid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || vid <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid vehicle id"})
		return
	}
	photos, perr := s.photoProv.ListVehicleParkingPhotos(r.Context(), vid)
	if perr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": perr.Error()})
		return
	}
	type photoMeta struct {
		PictureType    string    `json:"picture_type"`
		CapturedAt     time.Time `json:"captured_at"`
		OriginFileSize int64     `json:"origin_file_size"`
	}
	out := make([]photoMeta, 0, len(photos))
	for _, p := range photos {
		out = append(out, photoMeta{
			PictureType:    p.PictureType,
			CapturedAt:     p.Timestamp,
			OriginFileSize: p.OriginFileSize,
		})
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminParkingPhotoImage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.currentSession(r); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if s.photoProv == nil {
		http.Error(w, "parking photos unavailable", http.StatusServiceUnavailable)
		return
	}
	vid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || vid <= 0 {
		http.Error(w, "invalid vehicle id", http.StatusBadRequest)
		return
	}
	picType := strings.ToUpper(strings.TrimSpace(r.PathValue("type")))
	switch picType {
	case "OVERHEAD", "FRONT", "BACK", "LEFT", "RIGHT":
	default:
		http.Error(w, "invalid picture type", http.StatusBadRequest)
		return
	}
	jpegBytes, derr := s.photoProv.FetchDecryptedParkingPhoto(r.Context(), vid, picType)
	if derr != nil || len(jpegBytes) == 0 {
		http.Error(w, "photo unavailable", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(jpegBytes)
}

type reportAggregate struct {
	Months          int
	TotalDistanceKM float64
	TotalAssistedKM float64
	ADRatioPct      float64
	TotalChargeKWh  float64
	TotalChargeCost float64
	TotalSavingsRMB float64
}

func summarizeReports(reports []query.MonthlyReportEntry) reportAggregate {
	var agg reportAggregate
	agg.Months = len(reports)
	for _, r := range reports {
		agg.TotalDistanceKM += r.TotalDistanceKM
		agg.TotalAssistedKM += r.TotalAssistedKM
		agg.TotalChargeKWh += r.TotalChargeKWh
		agg.TotalChargeCost += r.TotalChargeCost
		agg.TotalSavingsRMB += r.EstimatedSavingsRMB
	}
	if agg.TotalDistanceKM > 0 {
		agg.ADRatioPct = (agg.TotalAssistedKM / agg.TotalDistanceKM) * 100.0
	}
	return agg
}

func buildReportMarkdown(reports []query.MonthlyReportEntry, agg reportAggregate) string {
	var b strings.Builder
	b.WriteString("# MiMate 用车报告\n\n")
	fmt.Fprintf(&b, "- 统计月数：%d 个月\n", agg.Months)
	fmt.Fprintf(&b, "- 总里程：%.1f km（智驾 %.1f km · 占比 %.1f%%）\n", agg.TotalDistanceKM, agg.TotalAssistedKM, agg.ADRatioPct)
	fmt.Fprintf(&b, "- 总充电：%.1f kWh · 费用 ¥%.2f\n", agg.TotalChargeKWh, agg.TotalChargeCost)
	fmt.Fprintf(&b, "- 对比燃油车（按 8.5L/100km · ¥7.8/L）：预计节省 ¥%.2f\n\n", agg.TotalSavingsRMB)
	if len(reports) > 0 {
		b.WriteString("| 月份 | 行程数 | 总里程(km) | 智驾(km / %) | 电耗(kWh/100km) | 充电量/费用 | 预计省钱 | 常去地点 |\n")
		b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |\n")
		for _, r := range reports {
			cons := "-"
			if r.AvgKWhPer100KM != nil {
				cons = fmt.Sprintf("%.1f", *r.AvgKWhPer100KM)
			}
			dest := r.TopDestination
			if dest == "" {
				dest = "-"
			}
			fmt.Fprintf(&b, "| %s | %d | %.1f | %.1f (%.1f%%) | %s | %.1f kWh / ¥%.2f | ¥%.2f | %s |\n",
				r.MonthLabel, r.TripCount, r.TotalDistanceKM, r.TotalAssistedKM, r.ADRatioPct,
				cons, r.TotalChargeKWh, r.TotalChargeCost, r.EstimatedSavingsRMB, dest)
		}
	}
	return b.String()
}

func buildHALovelaceYAML(vehicles []query.VehicleSummary) string {
	vid := int64(1)
	name := "我的小米汽车"
	if len(vehicles) > 0 {
		vid = vehicles[0].ID
		if strings.TrimSpace(vehicles[0].DisplayName) != "" {
			name = vehicles[0].DisplayName
		}
	}
	return fmt.Sprintf(`title: %s
views:
  - title: 车况总览
    path: mimate
    icon: mdi:car-electric
    cards:
      - type: gauge
        entity: sensor.mimate_%d_battery_level
        name: 动力电池电量
        min: 0
        max: 100
        severity:
          green: 50
          yellow: 20
          red: 0
      - type: entities
        title: 核心状态
        entities:
          - entity: sensor.mimate_%d_range_km
          - entity: sensor.mimate_%d_standard_range_km
          - entity: sensor.mimate_%d_odometer_km
          - entity: sensor.mimate_%d_charging_state
          - entity: sensor.mimate_%d_charging_power_kw
          - entity: sensor.mimate_%d_parking_spot
          - entity: sensor.mimate_%d_ad_today_km
          - entity: sensor.mimate_%d_ad_month_km
          - entity: sensor.mimate_%d_next_reminder_days
          - entity: sensor.mimate_%d_traffic_surplus_days
          - entity: sensor.mimate_%d_sentry_events_today
          - entity: sensor.mimate_%d_state
      - type: entities
        title: 胎压与温度
        entities:
          - entity: sensor.mimate_%d_tire_fl_bar
          - entity: sensor.mimate_%d_tire_fr_bar
          - entity: sensor.mimate_%d_tire_rl_bar
          - entity: sensor.mimate_%d_tire_rr_bar
          - entity: sensor.mimate_%d_inside_temp
          - entity: sensor.mimate_%d_outside_temp
      - type: map
        entities:
          - entity: device_tracker.mimate_%d_location
        default_zoom: 15
      - type: picture-entity
        entity: image.mimate_%d_parking_overhead
        name: 最新泊车俯视图
`, name, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid, vid)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := s.querier.QueryVehicleEvents(r.Context(), vid, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	h, err := s.querier.GetSystemHealth(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) handleWakeHint(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid vehicle id"})
		return
	}
	if s.scheduler == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scheduler unavailable"})
		return
	}
	woken := s.scheduler.WakeHint(id, time.Now().UTC())
	state, activity := s.scheduler.Snapshot(id, time.Now().UTC())
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"vehicle_id":       id,
		"woken":            woken,
		"collector_state":  state,
		"vehicle_activity": activity,
	})
}

func (s *Server) requireBearer(expectedToken string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if expectedToken == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "API token not configured"})
			return
		}
		got := strings.TrimSpace(r.Header.Get("Authorization"))
		want := "Bearer " + expectedToken
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *Server) currentSession(r *http.Request) (sessionData, string, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return sessionData{}, "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[c.Value]
	if !ok || time.Now().After(sess.ExpiresAt) {
		delete(s.sessions, c.Value)
		return sessionData{}, "", false
	}
	return sess, c.Value, true
}

func (s *Server) ensurePreAuthCSRF(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie("mimate_csrf"); err == nil && c.Value != "" {
		return c.Value
	}
	tok := randomToken(24)
	http.SetCookie(w, &http.Cookie{
		Name:     "mimate_csrf",
		Value:    tok,
		Path:     "/login",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   3600,
	})
	return tok
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
