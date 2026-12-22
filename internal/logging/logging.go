package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultCapacity is the default bounded ring buffer size.
	DefaultCapacity = 400
	maxValueLen     = 300
)

var cstZone = time.FixedZone("CST", 8*3600)

// Entry represents a single sanitized structured log record exposed to the Admin UI.
type Entry struct {
	Seq     uint64            `json:"seq"`
	Time    string            `json:"time"`   // CST "2006-01-02 15:04:05"
	Level   string            `json:"level"`  // DEBUG / INFO / WARN / ERROR
	Module  string            `json:"module"` // boot / runtime / onboard / xiaomi / xiaomi_auth / xiaomi_qr / collector / reconciler / web
	Message string            `json:"msg"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

// RingBuffer stores recent sanitized log entries in memory and owns the live slog LevelVar.
type RingBuffer struct {
	mu       sync.RWMutex
	entries  []Entry
	cap      int
	next     int
	count    int
	seq      uint64
	levelVar *slog.LevelVar
}

// NewRingBuffer creates a bounded RingBuffer with an initial level.
func NewRingBuffer(capacity int, initial slog.Level) *RingBuffer {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	lv := &slog.LevelVar{}
	lv.Set(initial)
	return &RingBuffer{
		entries:  make([]Entry, capacity),
		cap:      capacity,
		levelVar: lv,
	}
}

// Append adds a sanitized entry to the ring buffer.
func (rb *RingBuffer) Append(e Entry) {
	if rb == nil {
		return
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()
	rb.seq++
	e.Seq = rb.seq
	rb.entries[rb.next] = e
	rb.next = (rb.next + 1) % rb.cap
	if rb.count < rb.cap {
		rb.count++
	}
}

// List returns up to limit entries ordered newest-first, filtered by minLevel.
// Accepted minLevel values: "", "all", "debug", "info", "warn", "error".
func (rb *RingBuffer) List(limit int, minLevel string) []Entry {
	if rb == nil {
		return []Entry{}
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > rb.cap {
		limit = rb.cap
	}
	filterMode := strings.ToLower(strings.TrimSpace(minLevel))
	minVal := slog.LevelDebug
	exactDebug := false
	switch filterMode {
	case "", "all":
		minVal = slog.LevelDebug
	case "debug":
		exactDebug = true
	case "info":
		minVal = slog.LevelInfo
	case "warn", "warning":
		minVal = slog.LevelWarn
	case "error":
		minVal = slog.LevelError
	default:
		minVal = slog.LevelDebug
	}

	rb.mu.RLock()
	defer rb.mu.RUnlock()

	out := make([]Entry, 0, min(limit, rb.count))
	for i := 0; i < rb.count && len(out) < limit; i++ {
		idx := (rb.next - 1 - i + rb.cap) % rb.cap
		e := rb.entries[idx]
		lv := parseLevel(e.Level)
		if exactDebug {
			if lv != slog.LevelDebug {
				continue
			}
		} else if lv < minVal {
			continue
		}
		if e.Attrs != nil {
			cp := make(map[string]string, len(e.Attrs))
			for k, v := range e.Attrs {
				cp[k] = v
			}
			e.Attrs = cp
		}
		out = append(out, e)
	}
	return out
}

// Level returns the active minimum log level in lowercase ("debug", "info", "warn", "error").
func (rb *RingBuffer) Level() string {
	if rb == nil || rb.levelVar == nil {
		return "info"
	}
	return strings.ToLower(levelString(rb.levelVar.Level()))
}

// SetLevel updates the live minimum log level without restarting the server.
func (rb *RingBuffer) SetLevel(raw string) error {
	if rb == nil || rb.levelVar == nil {
		return fmt.Errorf("logging: buffer not initialized")
	}
	lvl, ok := parseStrictLevel(raw)
	if !ok {
		return fmt.Errorf("logging: invalid log level %q", raw)
	}
	rb.levelVar.Set(lvl)
	return nil
}

// Init configures the global default slog.Logger to write human-readable CST
// lines to out and mirror sanitized entries into the returned RingBuffer.
func Init(out io.Writer, levelStr string, capacity int) *RingBuffer {
	lvl := slog.LevelInfo
	if parsed, ok := parseStrictLevel(levelStr); ok {
		lvl = parsed
	}
	rb := NewRingBuffer(capacity, lvl)
	h := newHandler(out, rb)
	slog.SetDefault(slog.New(h))
	return rb
}

func parseStrictLevel(raw string) (slog.Level, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, true
	case "info":
		return slog.LevelInfo, true
	case "warn", "warning":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	default:
		return slog.LevelInfo, false
	}
}

func parseLevel(raw string) slog.Level {
	lvl, _ := parseStrictLevel(raw)
	return lvl
}

func levelString(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "ERROR"
	case l >= slog.LevelWarn:
		return "WARN"
	case l >= slog.LevelInfo:
		return "INFO"
	default:
		return "DEBUG"
	}
}

var sensitiveKeySubstrings = []string{
	"token",
	"pass",
	"secret",
	"cookie",
	"auth",
	"key",
	"phone",
	"vin",
	"plate",
	"lat",
	"lon",
	"sms",
	"otp",
	"ticket",
	"ssecurity",
	"regid",
	"reg_id",
	"csrf",
	"session_id",
	"cuserid",
	"c_user_id",
	"userid",
	"user_id",
	"username",
	"email",
	"bark_url",
	"webhook_url",
	"spot",
	"mobile_id",
	"mobileid",
	"device_id",
	"deviceid",
}

// Preserve safe diagnostic boolean/counter keys that contain sensitive substrings
// (e.g. "mobile_id_provided", "device_id_provided", "will_register_device").
var safeExactKeys = map[string]bool{
	"mobile_id_provided":   true,
	"device_id_provided":   true,
	"will_register_device": true,
	"has_notification_url": true,
	"auth_expired":         true,
	"http_status":          true,
	"latency_ms":           true,
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if safeExactKeys[lower] {
		return false
	}
	for _, sub := range sensitiveKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

var (
	inlineKVRedactRE = regexp.MustCompile(`(?i)\b(passToken|serviceToken|ssecurity|clientSign|pass_token|service_token)=[^&\s;,"']+`)
	inlineHeaderRE   = regexp.MustCompile(`(?i)\b(Cookie|Set-Cookie|Authorization)\s*:\s*[^\r\n]+`)
)

func sanitizeValue(s string) string {
	s = inlineKVRedactRE.ReplaceAllString(s, "$1=[REDACTED]")
	s = inlineHeaderRE.ReplaceAllString(s, "$1: [REDACTED]")
	if len(s) > maxValueLen {
		return s[:maxValueLen] + "..."
	}
	return s
}

type handler struct {
	mu     *sync.Mutex
	out    io.Writer
	rb     *RingBuffer
	attrs  []slog.Attr
	groups []string
}

func newHandler(out io.Writer, rb *RingBuffer) *handler {
	return &handler{
		mu:  &sync.Mutex{},
		out: out,
		rb:  rb,
	}
}

func (h *handler) Enabled(_ context.Context, level slog.Level) bool {
	if h.rb == nil || h.rb.levelVar == nil {
		return level >= slog.LevelInfo
	}
	return level >= h.rb.levelVar.Level()
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cp := make([]slog.Attr, len(h.attrs)+len(attrs))
	copy(cp, h.attrs)
	copy(cp[len(h.attrs):], attrs)
	gcp := make([]string, len(h.groups))
	copy(gcp, h.groups)
	return &handler{
		mu:     h.mu,
		out:    h.out,
		rb:     h.rb,
		attrs:  cp,
		groups: gcp,
	}
}

func (h *handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	cp := make([]slog.Attr, len(h.attrs))
	copy(cp, h.attrs)
	gcp := make([]string, len(h.groups)+1)
	copy(gcp, h.groups)
	gcp[len(h.groups)] = name
	return &handler{
		mu:     h.mu,
		out:    h.out,
		rb:     h.rb,
		attrs:  cp,
		groups: gcp,
	}
}

func (h *handler) collectAttr(dst map[string]string, module *string, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	key := a.Key
	if prefix != "" && key != "" {
		key = prefix + "." + key
	} else if prefix != "" {
		key = prefix
	}
	if a.Value.Kind() == slog.KindGroup {
		if isSensitiveKey(key) {
			dst[key] = "[REDACTED]"
			return
		}
		for _, sub := range a.Value.Group() {
			h.collectAttr(dst, module, key, sub)
		}
		return
	}
	if a.Key == "module" && prefix == "" {
		*module = sanitizeValue(a.Value.String())
		return
	}
	if isSensitiveKey(key) || isSensitiveKey(a.Key) {
		dst[key] = "[REDACTED]"
		return
	}
	dst[key] = sanitizeValue(a.Value.String())
}

func (h *handler) Handle(_ context.Context, r slog.Record) error {
	ts := r.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	tsStr := ts.In(cstZone).Format("2006-01-02 15:04:05")
	lvlStr := levelString(r.Level)
	module := "app"
	attrs := make(map[string]string)

	prefix := strings.Join(h.groups, ".")
	for _, a := range h.attrs {
		h.collectAttr(attrs, &module, prefix, a)
	}
	r.Attrs(func(a slog.Attr) bool {
		h.collectAttr(attrs, &module, prefix, a)
		return true
	})

	msg := sanitizeValue(r.Message)
	entry := Entry{
		Time:    tsStr,
		Level:   lvlStr,
		Module:  module,
		Message: msg,
	}
	if len(attrs) > 0 {
		entry.Attrs = attrs
	}
	if h.rb != nil {
		h.rb.Append(entry)
	}

	if h.out != nil {
		var b strings.Builder
		b.WriteString(tsStr)
		b.WriteByte(' ')
		b.WriteString(lvlStr)
		b.WriteString(" [")
		b.WriteString(module)
		b.WriteString("] ")
		b.WriteString(msg)
		if len(attrs) > 0 {
			keys := make([]string, 0, len(attrs))
			for k := range attrs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				b.WriteByte(' ')
				b.WriteString(k)
				b.WriteByte('=')
				v := attrs[k]
				if strings.ContainsAny(v, " \t\n\r\"") {
					b.WriteString(fmt.Sprintf("%q", v))
				} else {
					b.WriteString(v)
				}
			}
		}
		b.WriteByte('\n')

		h.mu.Lock()
		_, _ = io.WriteString(h.out, b.String())
		h.mu.Unlock()
	}
	return nil
}
