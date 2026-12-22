package geo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGridKey(t *testing.T) {
	if got := GridKey(39.90421, 116.40739); got != "39.904,116.407" {
		t.Fatalf("unexpected GridKey: %q", got)
	}
}

func TestNewNominatimClientValidation(t *testing.T) {
	if _, err := NewNominatimClient("http://public.example.com"); err == nil {
		t.Fatal("expected error for plain HTTP public host")
	}
	if _, err := NewNominatimClient("http://127.0.0.1:8080"); err != nil {
		t.Fatalf("expected loopback HTTP allowed, got %v", err)
	}
	if _, err := NewNominatimClient("http://192.168.1.50:8080"); err != nil {
		t.Fatalf("expected private LAN HTTP allowed, got %v", err)
	}
	if _, err := NewNominatimClient("https://nominatim.openstreetmap.org"); err != nil {
		t.Fatalf("expected public HTTPS allowed, got %v", err)
	}
}

func TestNominatimReverseAndRateLimit(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/reverse" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("User-Agent") == "" {
			t.Errorf("missing User-Agent header")
		}
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"name":         "",
				"display_name": "中关村大街, 海淀区, 北京市, 中国",
				"address": map[string]string{
					"road":          "中关村大街",
					"city_district": "海淀区",
					"city":          "北京市",
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"name":         "某科技园停车场",
			"display_name": "某科技园停车场, 海淀区, 北京市, 中国",
			"address": map[string]string{
				"road":          "中关村南大街",
				"city_district": "海淀区",
				"city":          "北京市",
			},
		})
	}))
	defer srv.Close()

	client, err := NewNominatimClient(srv.URL, WithMinInterval(50*time.Millisecond))
	if err != nil {
		t.Fatalf("NewNominatimClient: %v", err)
	}

	a1, err := client.Reverse(context.Background(), 39.9834, 116.3167)
	if err != nil {
		t.Fatalf("first Reverse failed: %v", err)
	}
	if a1.Province != "北京市" || a1.City != "北京市" || a1.District != "海淀区" || a1.Road != "中关村大街" {
		t.Fatalf("unexpected address fields: %+v", a1)
	}
	if a1.ShortName != "海淀区 · 中关村大街" {
		t.Fatalf("unexpected ShortName: %q", a1.ShortName)
	}

	start := time.Now()
	a2, err := client.Reverse(context.Background(), 39.9835, 116.3168)
	if err != nil {
		t.Fatalf("second Reverse failed: %v", err)
	}
	if time.Since(start) < 40*time.Millisecond {
		t.Fatalf("expected rate limiter delay between calls")
	}
	if a2.ShortName != "海淀区 · 某科技园停车场" {
		t.Fatalf("expected POI short name, got %q", a2.ShortName)
	}
}

func TestNominatimBeijingMunicipalityQuirk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"name":         "台基厂头条14号院",
			"display_name": "台基厂头条14号院, 台基厂头条, 东华门街道, 东城区, 北京市, 100010, 中国",
			"address": map[string]string{
				"road":           "台基厂头条",
				"suburb":         "东华门街道",
				"city":           "东城区",
				"ISO3166-2-lvl4": "CN-BJ",
			},
		})
	}))
	defer srv.Close()

	client, err := NewNominatimClient(srv.URL, WithMinInterval(0))
	if err != nil {
		t.Fatalf("NewNominatimClient: %v", err)
	}
	got, err := client.Reverse(context.Background(), 39.9042, 116.4074)
	if err != nil {
		t.Fatalf("Reverse failed: %v", err)
	}
	if got.Province != "北京市" || got.City != "北京市" || got.District != "东城区" {
		t.Fatalf("unexpected Beijing municipality mapping: %+v", got)
	}
	if got.ShortName != "东城区 · 台基厂头条14号院" {
		t.Fatalf("unexpected ShortName: %q", got.ShortName)
	}
}
