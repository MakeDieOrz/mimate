package web

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mimate/mimate/internal/engine"
	"github.com/mimate/mimate/internal/mcp"
	"github.com/mimate/mimate/internal/query"
)

//go:embed templates/*.html
var templateFS embed.FS

// Config configures the minimal HTMX admin UI and read-only REST API server.
type Config struct {
	AdminUser     string
	AdminPassword string
	APIToken      string
	WakeToken     string
	EnableHTTPMCP bool
	GrafanaURL    string
}

// Server serves the minimal admin UI, read-only /api/v1/* endpoints, wake-hint,
// and optional authenticated /mcp endpoint.
type Server struct {
	cfg       Config
	querier   query.Querier
	scheduler *engine.SleepSafeScheduler
	templates *template.Template
	mux       *http.ServeMux

	mu       sync.Mutex
	sessions map[string]sessionData
}

type sessionData struct {
	Username  string
	CSRFToken string
	ExpiresAt time.Time
}

const sessionCookieName = "mimate_session"

// NewServer constructs the HTTP server.
func NewServer(cfg Config, q query.Querier, sched *engine.SleepSafeScheduler) (*Server, error) {
	if cfg.GrafanaURL == "" {
		cfg.GrafanaURL = "http://127.0.0.1:3000"
	}
	tpl, err := template.ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:       cfg,
		querier:   q,
		scheduler: sched,
		templates: tpl,
		mux:       http.NewServeMux(),
		sessions:  make(map[string]sessionData),
	}
	s.routes()
	return s, nil
}

// Handler returns the root http.Handler with strict security headers applied.
func (s *Server) Handler() http.Handler {
	return securityHeaders(s.mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	s.mux.HandleFunc("GET /login", s.handleLoginGet)
	s.mux.HandleFunc("POST /login", s.handleLoginPost)
	s.mux.HandleFunc("POST /logout", s.handleLogout)
	s.mux.HandleFunc("GET /", s.handleIndex)

	// Read-only Bearer-authenticated API.
	s.mux.HandleFunc("GET /api/v1/vehicles", s.requireBearer(s.cfg.APIToken, s.handleListVehicles))
	s.mux.HandleFunc("GET /api/v1/vehicles/{id}/status", s.requireBearer(s.cfg.APIToken, s.handleVehicleStatus))
	s.mux.HandleFunc("GET /api/v1/trips", s.requireBearer(s.cfg.APIToken, s.handleTrips))
	s.mux.HandleFunc("GET /api/v1/charges", s.requireBearer(s.cfg.APIToken, s.handleCharges))
	s.mux.HandleFunc("GET /api/v1/drain", s.requireBearer(s.cfg.APIToken, s.handleDrain))
	s.mux.HandleFunc("GET /api/v1/health", s.requireBearer(s.cfg.APIToken, s.handleHealth))

	// Sleep-safe wake-hint endpoint (uses dedicated WakeToken or falls back to APIToken only if configured separately).
	wakeTok := s.cfg.WakeToken
	if wakeTok == "" {
		wakeTok = s.cfg.APIToken
	}
	s.mux.HandleFunc("POST /api/v1/vehicles/{id}/wake-hint", s.requireBearer(wakeTok, s.handleWakeHint))

	// Optional Streamable HTTP MCP endpoint.
	if s.cfg.EnableHTTPMCP {
		s.mux.Handle("POST /mcp", mcp.NewServer(s.querier).HTTPHandler(s.cfg.APIToken))
	}
}

func (s *Server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	csrf := s.ensurePreAuthCSRF(w, r)
	_ = s.templates.ExecuteTemplate(w, "login.html", map[string]string{
		"CSRFToken": csrf,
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
			"Error":     "管理员密码未配置，请先设置 MIMATE_ADMIN_PASSWORD 环境变量",
		})
		return
	}

	userOK := subtle.ConstantTimeCompare([]byte(r.FormValue("username")), []byte(s.cfg.AdminUser)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(r.FormValue("password")), []byte(s.cfg.AdminPassword)) == 1
	if !userOK || !passOK {
		w.WriteHeader(http.StatusUnauthorized)
		_ = s.templates.ExecuteTemplate(w, "login.html", map[string]string{
			"CSRFToken": csrfCookie.Value,
			"Error":     "用户名或密码错误",
		})
		return
	}

	sid := randomToken(32)
	csrf := randomToken(24)
	s.mu.Lock()
	s.sessions[sid] = sessionData{
		Username:  s.cfg.AdminUser,
		CSRFToken: csrf,
		ExpiresAt: time.Now().Add(24 * time.Hour),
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
	sess, _, ok := s.currentSession(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	vehicles, _ := s.querier.ListVehicles(r.Context())
	health, _ := s.querier.GetSystemHealth(r.Context())
	_ = s.templates.ExecuteTemplate(w, "index.html", map[string]interface{}{
		"CSRFToken":  sess.CSRFToken,
		"GrafanaURL": s.cfg.GrafanaURL,
		"Vehicles":   vehicles,
		"Health":     health,
	})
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

func (s *Server) handleTrips(w http.ResponseWriter, r *http.Request) {
	vid, _ := strconv.ParseInt(r.URL.Query().Get("vehicle_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	trips, err := s.querier.QueryTrips(r.Context(), query.TripFilter{VehicleID: vid, Limit: limit})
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
	charges, err := s.querier.QueryCharges(r.Context(), query.ChargeFilter{VehicleID: vid, Geofence: geofence, Limit: limit})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, charges)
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
