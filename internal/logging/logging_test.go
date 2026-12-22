package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

func TestRedactionAndSafeKeys(t *testing.T) {
	var buf bytes.Buffer
	rb := NewRingBuffer(50, slog.LevelDebug)
	logger := slog.New(newHandler(&buf, rb))

	logger.Info("onboard_qr_start",
		"module", "onboard",
		"account_id", 7,
		"vehicle_id", 42,
		"profile", "android",
		"http_status", 200,
		"code", 0,
		"latency_ms", 123,
		"mobile_id_provided", false,
		"device_id_provided", false,
		"will_register_device", true,
		"pass_token", "SECRET_PASS_TOKEN",
		"service_token", "SECRET_SERVICE_TOKEN",
		"password", "SUPER_SECRET_PW",
		"cookie", "cUserId=abc; serviceToken=xyz",
		"authorization", "Bearer SECRET_BEARER",
		"vin", "HXML2A04XSA000000",
		"plate", "京A00000",
		"lat", 39.9042,
		"lon", 116.4074,
		"phone", "13800000000",
		"sms_code", "123456",
		"ssecurity", "SSEC_VAL",
		"device_id", "DEV1234567890123",
		"mobile_id", "11111111-2222-3333-4444-555555555555",
		"user_id", "999999999",
		"c_user_id", "CUSER_VAL",
		"err", "upstream failed: passToken=LEAK1&clientSign=LEAK2; Cookie: passToken=LEAK3",
	)

	out := buf.String()
	forbidden := []string{
		"SECRET_PASS_TOKEN",
		"SECRET_SERVICE_TOKEN",
		"SUPER_SECRET_PW",
		"cUserId=abc",
		"SECRET_BEARER",
		"HXML2A04XSA000000",
		"京A00000",
		"39.9042",
		"116.4074",
		"13800000000",
		"123456",
		"SSEC_VAL",
		"DEV1234567890123",
		"11111111-2222-3333-4444-555555555555",
		"999999999",
		"CUSER_VAL",
		"LEAK1",
		"LEAK2",
		"LEAK3",
	}
	for _, s := range forbidden {
		if strings.Contains(out, s) {
			t.Errorf("sensitive value %q leaked in stdout log:\n%s", s, out)
		}
	}

	entries := rb.List(10, "all")
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if e.Module != "onboard" {
		t.Errorf("expected module=onboard, got %q", e.Module)
	}
	for _, k := range []string{"account_id", "vehicle_id", "profile", "http_status", "code", "latency_ms", "mobile_id_provided", "device_id_provided", "will_register_device"} {
		v := e.Attrs[k]
		if v == "" || v == "[REDACTED]" {
			t.Errorf("safe key %q should be preserved, got %q", k, v)
		}
	}
	for _, k := range []string{"pass_token", "service_token", "password", "cookie", "authorization", "vin", "plate", "lat", "lon", "phone", "sms_code", "ssecurity", "device_id", "mobile_id", "user_id", "c_user_id"} {
		if e.Attrs[k] != "[REDACTED]" {
			t.Errorf("sensitive key %q should be [REDACTED], got %q", k, e.Attrs[k])
		}
	}
	if strings.Contains(e.Attrs["err"], "LEAK") {
		t.Errorf("inline secrets in err were not scrubbed: %q", e.Attrs["err"])
	}
	if !strings.Contains(e.Attrs["err"], "passToken=[REDACTED]") || !strings.Contains(e.Attrs["err"], "clientSign=[REDACTED]") {
		t.Errorf("expected inline secret markers in err, got %q", e.Attrs["err"])
	}
}

func TestRingBufferOrderFilterAndConcurrency(t *testing.T) {
	var buf bytes.Buffer
	rb := NewRingBuffer(5, slog.LevelInfo)
	logger := slog.New(newHandler(&buf, rb))

	// Debug ignored while level is info
	logger.Debug("hidden_debug", "module", "xiaomi")
	if got := len(rb.List(10, "all")); got != 0 {
		t.Fatalf("expected 0 entries before SetLevel(debug), got %d", got)
	}

	if err := rb.SetLevel("debug"); err != nil {
		t.Fatalf("SetLevel(debug) failed: %v", err)
	}
	if rb.Level() != "debug" {
		t.Fatalf("expected level=debug, got %q", rb.Level())
	}
	if err := rb.SetLevel("invalid"); err == nil {
		t.Fatalf("expected error on invalid level")
	}

	logger.Debug("m1", "module", "a")
	logger.Info("m2", "module", "b")
	logger.Warn("m3", "module", "c")
	logger.Error("m4", "module", "d")
	logger.Info("m5", "module", "e")
	logger.Warn("m6", "module", "f") // wraps buffer (drops m1)

	all := rb.List(10, "all")
	if len(all) != 5 {
		t.Fatalf("expected 5 entries after wrap, got %d", len(all))
	}
	if all[0].Message != "m6" || all[4].Message != "m2" {
		t.Errorf("expected newest-first m6..m2, got %s..%s", all[0].Message, all[4].Message)
	}
	warns := rb.List(10, "warn")
	if len(warns) != 3 {
		t.Fatalf("expected 3 warn/error entries (m6, m4, m3), got %d", len(warns))
	}

	// Concurrent writes under -race
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				logger.Info("concurrent", "module", "test", "goroutine", id, "iter", i)
				_ = rb.List(5, "info")
			}
		}(g)
	}
	wg.Wait()
}
