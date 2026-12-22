package publisher

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/provider"
)

func TestWebhookHMACAndAllowlist(t *testing.T) {
	var gotSig string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-MiMate-Signature-256")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	// Blocked when allowlist does not include server host.
	if _, err := NewWebhookPublisher(WebhookConfig{
		URL:          srv.URL,
		AllowedHosts: []string{"allowed.example.com"},
	}); err != ErrWebhookNotAllowed {
		t.Fatalf("expected ErrWebhookNotAllowed, got %v", err)
	}

	p, err := NewWebhookPublisher(WebhookConfig{URL: srv.URL, Secret: "whsec_test"})
	if err != nil {
		t.Fatalf("NewWebhookPublisher: %v", err)
	}
	if err := p.Publish(context.Background(), Event{
		Type:      "auth_expired",
		VehicleID: 1,
		Payload:   map[string]interface{}{"reason": "token expired"},
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	wantSig := "sha256=" + SignPayload("whsec_test", gotBody)
	if gotSig != wantSig {
		t.Fatalf("signature mismatch: got %q want %q", gotSig, wantSig)
	}
}

func TestMQTTBuildDiscoveryConfigsReadOnly(t *testing.T) {
	msgs := BuildDiscoveryConfigs(VehicleMeta{ID: 1, Name: "YU7 Max", Model: "Xiaomi YU7 Max"})
	if len(msgs) < 25 {
		t.Fatalf("expected expanded Tier 0 read-only entities, got %d", len(msgs))
	}
	for _, m := range msgs {
		if strings.HasPrefix(m.Topic, "homeassistant/lock/") || strings.HasPrefix(m.Topic, "homeassistant/cover/") || strings.HasPrefix(m.Topic, "homeassistant/climate/") || strings.HasPrefix(m.Topic, "homeassistant/switch/") || strings.HasPrefix(m.Topic, "homeassistant/number/") {
			t.Fatalf("Tier 0 read-only discovery must never include control entity: %s", m.Topic)
		}
		for _, badKey := range []string{"command_topic", "mode_command_topic", "temperature_command_topic"} {
			if _, ok := m.Payload[badKey]; ok {
				t.Fatalf("Tier 0 discovery must never include %s: %+v", badKey, m.Payload)
			}
		}
	}
}

func TestMQTTBuildDiscoveryConfigsTier1OptIn(t *testing.T) {
	msgs := BuildDiscoveryConfigsWithOptions(
		VehicleMeta{ID: 2, Name: "YU7 Max", Model: "Xiaomi YU7 Max"},
		DiscoveryOptions{EnableClimateControl: true, EnableSentryControl: true},
	)
	var hasClimate, hasDefrost, hasSentry bool
	for _, m := range msgs {
		if strings.HasPrefix(m.Topic, "homeassistant/lock/") || strings.HasPrefix(m.Topic, "homeassistant/cover/") {
			t.Fatalf("physical security entity must never exist: %s", m.Topic)
		}
		switch m.Topic {
		case "homeassistant/climate/mimate_2_climate/config":
			hasClimate = true
			if m.Payload["min_temp"] != 16 || m.Payload["max_temp"] != 32 {
				t.Fatalf("unexpected climate temp bounds: %+v", m.Payload)
			}
		case "homeassistant/switch/mimate_2_defrost/config":
			hasDefrost = true
		case "homeassistant/switch/mimate_2_sentry_switch/config":
			hasSentry = true
		}
	}
	if !hasClimate || !hasDefrost || !hasSentry {
		t.Fatalf("expected climate/defrost/sentry entities, got climate=%v defrost=%v sentry=%v", hasClimate, hasDefrost, hasSentry)
	}
}

func TestMQTTClient311LoopbackPublishAndCommandDispatch(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var mu sync.Mutex
	var subscribed []string
	var published []string
	serverDone := make(chan struct{})

	go func() {
		defer close(serverDone)
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)

		// Expect CONNECT
		hdr, _, rerr := readMQTTPacket(br)
		if rerr != nil || hdr>>4 != 1 {
			return
		}
		// Reply CONNACK OK
		_, _ = conn.Write([]byte{0x20, 0x02, 0x00, 0x00})

		pushedCmds := false
		for {
			h, body, rerr := readMQTTPacket(br)
			if rerr != nil {
				return
			}
			switch h >> 4 {
			case 8: // SUBSCRIBE
				if len(body) >= 4 {
					tlen := int(binary.BigEndian.Uint16(body[2:4]))
					if 4+tlen <= len(body) {
						mu.Lock()
						subscribed = append(subscribed, string(body[4:4+tlen]))
						nSub := len(subscribed)
						mu.Unlock()
						// SUBACK
						_, _ = conn.Write([]byte{0x90, 0x03, body[0], body[1], 0x00})
						if nSub == 2 && !pushedCmds {
							pushedCmds = true
							for _, tc := range [][2]string{
								{"mimate/vehicles/7/climate/set/temp", "21.5"},
								{"mimate/vehicles/7/sentry/set", "ON"},
								{"mimate/vehicles/7/lock/set", "UNLOCK"}, // must be ignored!
							} {
								var pb bytes.Buffer
								writeMQTTString(&pb, tc[0])
								pb.WriteString(tc[1])
								_, _ = conn.Write(encodeMQTTPacket(0x30, pb.Bytes()))
							}
						}
					}
				}
			case 3: // PUBLISH
				if len(body) >= 2 {
					tlen := int(binary.BigEndian.Uint16(body[:2]))
					if 2+tlen <= len(body) {
						mu.Lock()
						published = append(published, string(body[2:2+tlen]))
						mu.Unlock()
					}
				}
			case 14: // DISCONNECT
				return
			}
		}
	}()

	var cmdMu sync.Mutex
	var gotCmds []Command
	cmdCh := make(chan struct{}, 4)

	bridge := NewMQTTBridge(
		MQTTConfig{
			Broker:      "tcp://" + ln.Addr().String(),
			ClientID:    "mimate-test",
			Username:    "u",
			Password:    "p",
			WillTopic:   "mimate/vehicles/7/availability",
			WillPayload: "offline",
		},
		DiscoveryOptions{EnableClimateControl: true, EnableSentryControl: true},
		func(_ context.Context, cmd Command) error {
			cmdMu.Lock()
			gotCmds = append(gotCmds, cmd)
			cmdMu.Unlock()
			cmdCh <- struct{}{}
			return nil
		},
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := bridge.Start(ctx); err != nil {
		t.Fatalf("bridge.Start: %v", err)
	}
	if err := bridge.PublishDiscovery(VehicleMeta{ID: 7, Name: "Car7", Model: "YU7"}); err != nil {
		t.Fatalf("PublishDiscovery: %v", err)
	}

	// Wait for the 2 valid allowlisted commands.
	for i := 0; i < 2; i++ {
		select {
		case <-cmdCh:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for MQTT commands")
		}
	}
	time.Sleep(50 * time.Millisecond)
	_ = bridge.Close()
	<-serverDone

	cmdMu.Lock()
	defer cmdMu.Unlock()
	if len(gotCmds) != 2 {
		t.Fatalf("expected exactly 2 allowlisted commands (lock/set ignored), got %+v", gotCmds)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(subscribed) != 2 {
		t.Fatalf("expected 2 subscriptions, got %+v", subscribed)
	}
	if len(published) < 25 {
		t.Fatalf("expected retained discovery publishes, got %d", len(published))
	}
}

func TestBuildCloudExtrasMessagesAndPhoto(t *testing.T) {
	monthKWh := 123.456
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x01, 0x02}
	longSummary := strings.Repeat("更新", 200) // 400 runes -> must clamp to 255 runes

	msgs := BuildCloudExtrasMessages(3, CloudExtrasPayload{
		Maintenance: []provider.MaintenanceItem{
			{Code: "BRAKE_FLUID", RemainingPct: 82.4},
			{Code: "ENGINE_COOLANT", RemainingPct: 91.0},
			{Code: "CABIN_AIR_FILTER", RemainingPct: 3.5}, // < 5.0 triggers maintenance_due ON
			{Code: "HEPA_CABIN_FILTER", RemainingPct: 76.2},
			{Code: "UNKNOWN_ITEM", RemainingPct: 50.0},
		},
		Traffic:             &provider.TrafficQuota{Surplus: 185},
		OTA:                 &provider.OTADetails{DisplayVersion: "1.20.5", ShortDescription: longSummary},
		SentryEvents:        &provider.SentryEventTotal{TotalCount: 9, DayCount: 2},
		HomeChargerMonthKWh: &monthKWh,
		OverheadPhotoJPEG:   jpeg,
	})

	got := make(map[string][]byte, len(msgs))
	for _, m := range msgs {
		if !m.Retain {
			t.Fatalf("expected retained message for %s", m.Topic)
		}
		got[m.Topic] = m.Payload
	}

	checks := map[string]string{
		"mimate/vehicles/3/maint_brake_fluid":      "82.4",
		"mimate/vehicles/3/maint_coolant":          "91.0",
		"mimate/vehicles/3/maint_cabin_filter":     "3.5",
		"mimate/vehicles/3/maint_hepa_filter":      "76.2",
		"mimate/vehicles/3/maintenance_due":        "ON",
		"mimate/vehicles/3/traffic_surplus_days":   "185",
		"mimate/vehicles/3/sentry_events_today":    "2",
		"mimate/vehicles/3/home_charger_month_kwh": "123.46",
	}
	for topic, want := range checks {
		if string(got[topic]) != want {
			t.Fatalf("%s: got %q want %q", topic, string(got[topic]), want)
		}
	}
	if !bytes.Equal(got["mimate/vehicles/3/photos/overhead"], jpeg) {
		t.Fatalf("overhead photo JPEG bytes mismatch")
	}
	var ota map[string]string
	if err := json.Unmarshal(got["mimate/vehicles/3/ota_state"], &ota); err != nil {
		t.Fatalf("ota_state JSON invalid: %v", err)
	}
	if ota["installed_version"] != "1.20.5" || len([]rune(ota["release_summary"])) != 255 {
		t.Fatalf("unexpected ota_state payload: ver=%q len=%d", ota["installed_version"], len([]rune(ota["release_summary"])))
	}
}

func TestBarkPublisherFormattingTimeSensitiveAndAllowlist(t *testing.T) {
	var payloads []BarkPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p BarkPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Errorf("decode bark payload: %v", err)
		}
		payloads = append(payloads, p)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Blocked when allowlist rejects host; error must not leak device key.
	if _, err := NewBarkPublisher(BarkConfig{
		URL:          srv.URL + "/SECRET_DEVICE_KEY_XYZ",
		AllowedHosts: []string{"bark.allowed.example"},
	}); err != ErrBarkNotAllowed {
		t.Fatalf("expected ErrBarkNotAllowed, got %v", err)
	}
	// Missing device key path must fail cleanly without leaking URL.
	if _, err := NewBarkPublisher(BarkConfig{URL: srv.URL}); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("expected invalid bark path error, got %v", err)
	}

	bp, err := NewBarkPublisher(BarkConfig{
		URL:   srv.URL + "/SECRET_DEVICE_KEY_XYZ/",
		Group: "MyEV",
		Sound: "minuet",
	})
	if err != nil {
		t.Fatalf("NewBarkPublisher: %v", err)
	}

	events := []Event{
		{Type: "auth_expired", Payload: map[string]interface{}{"account_id": 1}},
		{Type: "sentry_event", VehicleID: 2, Payload: map[string]interface{}{"day_count": 3, "total_count": 9}},
		{Type: "ota_update", VehicleID: 2, Payload: map[string]interface{}{"version": "1.21.0", "summary": strings.Repeat("新", 200)}},
		{Type: "maintenance_due", VehicleID: 2, Payload: map[string]interface{}{"name": "空调滤芯", "remaining_pct": 4.2}},
	}
	for _, e := range events {
		if err := bp.Publish(context.Background(), e); err != nil {
			t.Fatalf("Publish %s: %v", e.Type, err)
		}
	}
	if len(payloads) != 4 {
		t.Fatalf("expected 4 bark payloads, got %d", len(payloads))
	}
	if payloads[0].Level != "timeSensitive" || payloads[1].Level != "timeSensitive" {
		t.Fatalf("expected auth_expired & sentry_event timeSensitive, got %q %q", payloads[0].Level, payloads[1].Level)
	}
	if payloads[2].Level != "active" || payloads[3].Level != "active" {
		t.Fatalf("expected ota_update & maintenance_due active, got %q %q", payloads[2].Level, payloads[3].Level)
	}
	if payloads[0].Group != "MyEV" || payloads[0].Sound != "minuet" {
		t.Fatalf("unexpected group/sound: %+v", payloads[0])
	}
	if !strings.Contains(payloads[3].Body, "4.2%") {
		t.Fatalf("unexpected maintenance body: %q", payloads[3].Body)
	}
}

type stubPublisher struct {
	err    error
	called bool
}

func (s *stubPublisher) Publish(_ context.Context, _ Event) error {
	s.called = true
	return s.err
}

func TestMultiPublisherFanoutIsolatesErrors(t *testing.T) {
	p1 := &stubPublisher{err: errors.New("channel 1 failed")}
	p2 := &stubPublisher{}
	mp := NewMultiPublisher(nil, p1, nil, p2)
	if mp.Len() != 2 {
		t.Fatalf("expected 2 non-nil publishers, got %d", mp.Len())
	}
	err := mp.Publish(context.Background(), Event{Type: "test_notification"})
	if err == nil || !p1.called || !p2.called {
		t.Fatalf("expected joined error and both publishers called, err=%v p1=%v p2=%v", err, p1.called, p2.called)
	}
}

func TestMQTTAccountAuthOKStates(t *testing.T) {
	msgs := BuildDiscoveryConfigs(VehicleMeta{ID: 1, Name: "Car1", Model: "YU7"})
	found := false
	for _, m := range msgs {
		if m.Topic == "homeassistant/binary_sensor/mimate_1_account_auth_ok/config" {
			found = true
			if m.Payload["device_class"] != "connectivity" {
				t.Fatalf("expected connectivity device_class, got %+v", m.Payload)
			}
		}
	}
	if !found {
		t.Fatal("missing account_auth_ok discovery entity")
	}

	var snap provider.TelemetrySnapshot
	idleMsgs := BuildTelemetryMessages(1, snap, "Idle", "Parked")
	expMsgs := BuildTelemetryMessages(1, snap, "AuthExpired", "Parked")
	find := func(ms []PublishMessage, topic string) string {
		for _, m := range ms {
			if m.Topic == topic {
				return string(m.Payload)
			}
		}
		return ""
	}
	if got := find(idleMsgs, "mimate/vehicles/1/account_auth_ok"); got != "ON" {
		t.Fatalf("expected account_auth_ok=ON for Idle, got %q", got)
	}
	if got := find(expMsgs, "mimate/vehicles/1/account_auth_ok"); got != "OFF" {
		t.Fatalf("expected account_auth_ok=OFF for AuthExpired, got %q", got)
	}
}

func TestMQTTV17ExtraDiscoveryAndStates(t *testing.T) {
	msgs := BuildDiscoveryConfigs(VehicleMeta{ID: 7, Name: "Car7", Model: "YU7"})
	topics := map[string]bool{}
	for _, m := range msgs {
		topics[m.Topic] = true
	}
	for _, key := range []string{"ad_today_km", "ad_month_km", "next_reminder_days"} {
		want := "homeassistant/sensor/mimate_7_" + key + "/config"
		if !topics[want] {
			t.Fatalf("missing MQTT discovery topic %s", want)
		}
	}
	todayAD, monthAD := 12.5, 184.2
	remDays := 15
	pub := BuildCloudExtrasMessages(7, CloudExtrasPayload{
		ADTodayKM:        &todayAD,
		ADMonthKM:        &monthAD,
		NextReminderDays: &remDays,
	})
	got := map[string]string{}
	for _, p := range pub {
		got[p.Topic] = string(p.Payload)
	}
	if got["mimate/vehicles/7/ad_today_km"] != "12.5" || got["mimate/vehicles/7/ad_month_km"] != "184.2" || got["mimate/vehicles/7/next_reminder_days"] != "15" {
		t.Fatalf("unexpected v0.17.0 MQTT payloads: %+v", got)
	}
}

func TestMQTTChargingEntitiesAndCommandParsing(t *testing.T) {
	msgs := BuildDiscoveryConfigsWithOptions(
		VehicleMeta{ID: 5, Name: "Car5", Model: "YU7 Max"},
		DiscoveryOptions{EnableChargingControl: true},
	)
	var hasSwitch, hasLimit bool
	for _, m := range msgs {
		switch m.Topic {
		case "homeassistant/switch/mimate_5_charging_switch/config":
			hasSwitch = true
		case "homeassistant/number/mimate_5_charging_current_limit/config":
			hasLimit = true
			if m.Payload["min"] != 6 || m.Payload["max"] != 32 {
				t.Fatalf("unexpected charging current bounds: %+v", m.Payload)
			}
		}
	}
	if !hasSwitch || !hasLimit {
		t.Fatalf("expected charging switch & current limit number, got switch=%v limit=%v", hasSwitch, hasLimit)
	}

	if vid, tgt, ok := ParseCommandTopic("mimate/vehicles/5/charging/set/power"); !ok || vid != 5 || tgt != "charge_power" {
		t.Fatalf("unexpected parse charge_power: %d %q %v", vid, tgt, ok)
	}
	if vid, tgt, ok := ParseCommandTopic("mimate/vehicles/5/charging/set/current"); !ok || vid != 5 || tgt != "charge_current" {
		t.Fatalf("unexpected parse charge_current: %d %q %v", vid, tgt, ok)
	}
	if _, _, ok := ParseCommandTopic("mimate/vehicles/5/charging/set/unlock"); ok {
		t.Fatal("charging/set/unlock must be permanently rejected")
	}

	plugged := true
	kw, v, a, added, spd := 6.8, 213.0, 31.8, 0.095, 34.0
	mins, lim, amps := 86, 80, 32
	pub := BuildTelemetryMessages(5, provider.TelemetrySnapshot{
		ChargingState:            "charging",
		ChargingPlugged:          &plugged,
		ChargingPowerKW:          &kw,
		ChargingVoltageV:         &v,
		ChargingCurrentA:         &a,
		ChargingEnergyAddedKWh:   &added,
		ChargingMinutesRemaining: &mins,
		ChargingSpeedKMH:         &spd,
		ChargingLimitPct:         &lim,
		ChargingCurrentLimitA:    &amps,
	}, "Charging", "Charging")
	got := map[string]string{}
	for _, m := range pub {
		got[m.Topic] = string(m.Payload)
	}
	checks := map[string]string{
		"mimate/vehicles/5/charging_state":             "charging",
		"mimate/vehicles/5/charging_active":            "ON",
		"mimate/vehicles/5/charging_plugged":           "ON",
		"mimate/vehicles/5/charging_power_kw":          "6.80",
		"mimate/vehicles/5/charging_voltage_v":         "213.0",
		"mimate/vehicles/5/charging_current_a":         "31.8",
		"mimate/vehicles/5/charging_energy_added_kwh":  "0.095",
		"mimate/vehicles/5/charging_minutes_remaining": "86",
		"mimate/vehicles/5/charging_speed_kmh":         "34",
		"mimate/vehicles/5/charging_limit_pct":         "80",
		"mimate/vehicles/5/charging_current_limit_a":   "32",
	}
	for topic, want := range checks {
		if got[topic] != want {
			t.Fatalf("%s: got %q want %q", topic, got[topic], want)
		}
	}
}

type delayStubPublisher struct {
	delay time.Duration
	err   error
	got   atomic.Bool
}

func (s *delayStubPublisher) Publish(ctx context.Context, _ Event) error {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.got.Store(true)
	return s.err
}

func TestMultiPublisherConcurrentIsolation(t *testing.T) {
	slow := &delayStubPublisher{delay: 2 * time.Second}
	fast := &delayStubPublisher{}
	mp := NewMultiPublisher(slow, fast)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := mp.Publish(ctx, Event{Type: "charge_completed", Timestamp: time.Now()})
	if err == nil {
		t.Fatal("expected timeout error from slow channel")
	}
	if !fast.got.Load() {
		t.Fatal("slow channel starved fast channel delivery")
	}
}

func TestMQTTClientHandshakeTimeoutAndReconnect(t *testing.T) {
	// 1. Unresponsive broker (accepts TCP, never replies CONNACK) fails within handshakeTimeout.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer silent.Close()
	go func() {
		c, aerr := silent.Accept()
		if aerr == nil {
			defer c.Close()
			time.Sleep(time.Second)
		}
	}()
	sc := NewMQTTClient(MQTTConfig{Broker: "tcp://" + silent.Addr().String()}, nil)
	sc.handshakeTimeout = 120 * time.Millisecond
	start := time.Now()
	if derr := sc.Dial(context.Background()); derr == nil {
		_ = sc.Close()
		t.Fatal("expected timeout error from unresponsive broker")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("handshake timeout took too long: %v", time.Since(start))
	}

	// 2. Drop/restart broker triggers reconnect, re-subscribe, and onReconnect callback.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var conns atomic.Int32
	reSub := make(chan string, 4)
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			n := conns.Add(1)
			go func(conn net.Conn, idx int32) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				if h, _, rerr := readMQTTPacket(br); rerr != nil || h>>4 != 1 {
					return
				}
				_, _ = conn.Write([]byte{0x20, 0x02, 0x00, 0x00})
				for {
					h, body, rerr := readMQTTPacket(br)
					if rerr != nil {
						return
					}
					if h>>4 == 8 && len(body) >= 4 {
						tlen := int(binary.BigEndian.Uint16(body[2:4]))
						if 4+tlen <= len(body) {
							reSub <- string(body[4 : 4+tlen])
						}
						_, _ = conn.Write([]byte{0x90, 0x03, body[0], body[1], 0x00})
						if idx == 1 {
							// Simulate sudden broker disconnect after first subscribe.
							_ = conn.Close()
							return
						}
					}
				}
			}(c, n)
		}
	}()

	reconnected := make(chan struct{}, 2)
	mc := NewMQTTClient(MQTTConfig{Broker: "tcp://" + ln.Addr().String(), KeepAlive: 10 * time.Second}, nil)
	mc.reconnectBaseDelay = 50 * time.Millisecond
	mc.onReconnect = func() { reconnected <- struct{}{} }
	if derr := mc.Dial(context.Background()); derr != nil {
		t.Fatalf("Dial: %v", derr)
	}
	defer mc.Close()
	if serr := mc.Subscribe("mimate/vehicles/1/sentry/set"); serr != nil {
		t.Fatalf("Subscribe: %v", serr)
	}

	select {
	case <-reconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("expected automatic MQTT reconnect after broker disconnect")
	}
	if conns.Load() < 2 {
		t.Fatalf("expected >= 2 broker connections, got %d", conns.Load())
	}
}

func TestMQTTBridgeInitialConnectFailureAutoRecovers(t *testing.T) {
	// Reserve and immediately release a local TCP port so initial dial fails cleanly.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen probe: %v", err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	bridge := NewMQTTBridge(
		MQTTConfig{Broker: "tcp://" + addr, KeepAlive: 10 * time.Second},
		DiscoveryOptions{EnableSentryControl: true},
		nil,
	)
	bridge.client.handshakeTimeout = 150 * time.Millisecond
	bridge.client.reconnectBaseDelay = 50 * time.Millisecond
	reconnected := make(chan struct{}, 2)
	bridge.client.onReconnect = func() { reconnected <- struct{}{} }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connected, running, serr := bridge.StartWithRetry(ctx)
	if connected || !running || serr == nil {
		t.Fatalf("expected initial failure with background retry running, got connected=%v running=%v err=%v", connected, running, serr)
	}
	defer bridge.Close()

	// Bring up a mock MQTT broker on the exact same address.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("re-bind broker %s: %v", addr, err)
	}
	defer ln.Close()

	subCh := make(chan string, 4)
	pubCh := make(chan string, 64)
	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		if h, _, rerr := readMQTTPacket(br); rerr != nil || h>>4 != 1 {
			return
		}
		_, _ = conn.Write([]byte{0x20, 0x02, 0x00, 0x00})
		for {
			h, body, rerr := readMQTTPacket(br)
			if rerr != nil {
				return
			}
			switch h >> 4 {
			case 8: // SUBSCRIBE
				if len(body) >= 4 {
					tlen := int(binary.BigEndian.Uint16(body[2:4]))
					if 4+tlen <= len(body) {
						subCh <- string(body[4 : 4+tlen])
					}
					_, _ = conn.Write([]byte{0x90, 0x03, body[0], body[1], 0x00})
				}
			case 3: // PUBLISH
				if len(body) >= 2 {
					tlen := int(binary.BigEndian.Uint16(body[:2]))
					if 2+tlen <= len(body) {
						pubCh <- string(body[2 : 2+tlen])
					}
				}
			case 14:
				return
			}
		}
	}()

	select {
	case <-reconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("expected MQTTBridge to auto-connect after broker came online")
	}
	select {
	case topic := <-subCh:
		if topic != "mimate/vehicles/+/sentry/set" {
			t.Fatalf("unexpected auto-subscribed topic: %q", topic)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected opt-in sentry topic subscribed automatically after initial recovery")
	}
	if err := bridge.PublishDiscovery(VehicleMeta{ID: 1, Name: "Car1", Model: "YU7"}); err != nil {
		t.Fatalf("PublishDiscovery after recovery: %v", err)
	}
	select {
	case <-pubCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected discovery publish delivered after recovery")
	}
}
