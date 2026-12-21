package xiaomi

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/mimate/mimate/internal/geo"
	"github.com/mimate/mimate/internal/provider"
)

func TestGenerateSharedDeviceID(t *testing.T) {
	re := regexp.MustCompile(`^YSFTV[a-zA-Z0-9]{8}_[a-zA-Z0-9_-]{2}$`)
	for i := 0; i < 20; i++ {
		id, err := GenerateSharedDeviceID()
		if err != nil {
			t.Fatalf("GenerateSharedDeviceID: %v", err)
		}
		if !re.MatchString(id) {
			t.Fatalf("deviceId %q does not match expected format", id)
		}
	}
}

func TestExchangePassTokenHappyPath(t *testing.T) {
	const nonce = "123456"
	const ssec = "secXYZ"
	expectedSum := sha1.Sum([]byte("nonce=" + nonce + "&" + ssec))
	expectedSign := base64.StdEncoding.EncodeToString(expectedSum[:])

	var mobileSrv *httptest.Server
	mobileSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mobile/sts" {
			t.Errorf("unexpected STS path: %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("clientSign"); got != expectedSign {
			t.Errorf("clientSign got %q want %q", got, expectedSign)
		}
		w.Header().Add("Set-Cookie", "serviceToken=tok280value; Path=/; HttpOnly")
		w.Header().Add("Set-Cookie", "cUserId=c_uid_99; Path=/")
		w.Header().Add("Set-Cookie", "iccc_app_api_slh=slh_valid; Path=/")
		// Xiaomi /mobile/sts sends a trailing empty clearing Set-Cookie for slh; must not erase slh_valid.
		w.Header().Add("Set-Cookie", "iccc_app_api_slh=; Path=/")
		w.WriteHeader(http.StatusOK)
	}))
	defer mobileSrv.Close()

	accountSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := fmt.Sprintf("&&&START&&&{\"code\":0,\"userId\":\"u100\",\"cUserId\":\"c_uid_99\",\"nonce\":\"%s\",\"ssecurity\":\"%s\",\"location\":\"%s/mobile/sts?d=1\"}",
			nonce, ssec, mobileSrv.URL)
		_, _ = w.Write([]byte(body))
	}))
	defer accountSrv.Close()

	client := NewClient(WithBaseURLs(accountSrv.URL, mobileSrv.URL))
	sess, err := client.ExchangePassToken(context.Background(), provider.AccountCredentials{
		PassToken:       "pass_abc",
		UserID:          "u100",
		DeviceID:        "YSFTVabcd1234_xy",
		MobileID:        "7D51046F-0000-0000-0000-000000000000",
		ExpectedCUserID: "c_uid_99",
	})
	if err != nil {
		t.Fatalf("ExchangePassToken: %v", err)
	}
	if sess.ServiceToken != "tok280value" || sess.CUserID != "c_uid_99" || sess.MobileID != "7D51046F-0000-0000-0000-000000000000" || sess.SLH != "slh_valid" {
		t.Fatalf("unexpected session: %+v", sess)
	}
}

func TestExchangePassTokenRejectsUntrustedHostAndMismatch(t *testing.T) {
	mobileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer mobileSrv.Close()

	// Untrusted host in location must be rejected.
	evilAccount := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`&&&START&&&{"code":0,"userId":"u100","nonce":"1","ssecurity":"s","location":"https://evil.example.com/sts"}`))
	}))
	defer evilAccount.Close()

	c1 := NewClient(WithBaseURLs(evilAccount.URL, mobileSrv.URL))
	_, err := c1.ExchangePassToken(context.Background(), provider.AccountCredentials{
		PassToken: "p", UserID: "u100", DeviceID: "YSFTV12345678_ab",
	})
	if !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("expected ErrUntrustedHost, got %v", err)
	}

	// Identity mismatch must be rejected.
	mismatchAccount := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := fmt.Sprintf(`&&&START&&&{"code":0,"userId":"other_user","nonce":"1","ssecurity":"s","location":"%s/sts"}`, mobileSrv.URL)
		_, _ = w.Write([]byte(body))
	}))
	defer mismatchAccount.Close()

	c2 := NewClient(WithBaseURLs(mismatchAccount.URL, mobileSrv.URL))
	_, err = c2.ExchangePassToken(context.Background(), provider.AccountCredentials{
		PassToken: "p", UserID: "u100", DeviceID: "YSFTV12345678_ab",
	})
	if !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("expected ErrIdentityMismatch, got %v", err)
	}
}

func TestListVehiclesAndTelemetryNormalization(t *testing.T) {
	encodedVIN := base64.StdEncoding.EncodeToString([]byte("XM123456789012345"))
	origLat, origLon := 30.775856, 120.672364
	gcjLat, gcjLon := geo.WGS84ToGCJ02(origLat, origLon)

	mobileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case EndpointCarList:
			if r.Header.Get("mobileid") != "dev1" {
				t.Errorf("expected mobileid header 'dev1', got %q", r.Header.Get("mobileid"))
			}
			if r.Header.Get("Accept") != "application/json" {
				t.Errorf("expected Accept header 'application/json', got %q", r.Header.Get("Accept"))
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"ownCarList": []map[string]interface{}{
						{"vid": "v1", "carName": "My SU7", "carModel": "SU7 Max", "encodeVin": encodedVIN},
					},
					"authorizedCarList": []map[string]interface{}{
						{"vid": "v2", "carName": "Shared YU7", "carModel": "YU7"},
					},
				},
			})
		case EndpointSub:
			if !strings.Contains(r.Header.Get("Cookie"), "mobile_id=dev1") {
				t.Errorf("expected mobile_id cookie on subscriptions, got %q", r.Header.Get("Cookie"))
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"code": 0,
				"data": map[string]interface{}{
					"properties": []map[string]interface{}{
						{"iid": "4.4.1", "value": 82, "timestamp": 1766280000000},
						{"iid": "4.4.3", "value": 540, "timestamp": 1766280000000},
						{"iid": "4.4.18", "value": 610, "timestamp": 1766280000000},
						{"iid": "7.2.2", "value": 8, "timestamp": 1766280000000},
						{"iid": "10.1.1", "value": 1, "timestamp": 1766280000000},
						{"iid": "13.2.1", "value": 12345.6, "timestamp": 1766280000000},
						{"iid": "13.3.1", "value": 42.5, "timestamp": 1766280000000},
						{"iid": "13.6.1", "value": 0, "timestamp": 1766280000000},
						{"iid": "2.1.3", "value": 2, "timestamp": 1766280000000},
						{"iid": "9.5.1", "value": 0, "timestamp": 1766280000000},   // kPa
						{"iid": "9.1.1", "value": 290, "timestamp": 1766280000000}, // 2.9 bar
						{"iid": "13.1.8", "value": 2, "timestamp": 1766280000000},  // GCJ-02
						{"iid": "13.1.9", "value": gcjLon, "timestamp": 1766280000000},
						{"iid": "13.1.10", "value": gcjLat, "timestamp": 1766280000000},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mobileSrv.Close()

	client := NewClient(WithBaseURLs(mobileSrv.URL, mobileSrv.URL))
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "c1", MobileID: "dev1"}

	cars, err := client.ListVehicles(context.Background(), sess)
	if err != nil {
		t.Fatalf("ListVehicles: %v", err)
	}
	if len(cars) != 2 || cars[0].VIN != "XM123456789012345" || cars[1].OwnershipSource != "authorized" {
		t.Fatalf("unexpected vehicles: %+v", cars)
	}

	snap, err := client.FetchTelemetry(context.Background(), sess, "v1")
	if err != nil {
		t.Fatalf("FetchTelemetry: %v", err)
	}
	if snap.Gear != "P" || snap.Locked == nil || !*snap.Locked {
		t.Fatalf("unexpected gear/lock: %+v", snap)
	}
	if snap.OutsideTempC == nil || *snap.OutsideTempC != 8 || snap.StandardRangeKM == nil || *snap.StandardRangeKM != 610 || snap.SpeedKMH == nil || *snap.SpeedKMH != 42.5 || snap.SentryModeOn == nil || !*snap.SentryModeOn {
		t.Fatalf("unexpected YU7 first-party fields: %+v", snap)
	}
	if snap.TireFLBar == nil || math.Abs(*snap.TireFLBar-2.9) > 1e-4 {
		t.Fatalf("expected tire FL 2.9 bar, got %v", snap.TireFLBar)
	}
	if snap.WGS84Lat == nil || math.Abs(*snap.WGS84Lat-origLat) > 1e-5 || math.Abs(*snap.WGS84Lon-origLon) > 1e-5 {
		t.Fatalf("GCJ-02 normalization mismatch: got (%v,%v) want (%f,%f)", snap.WGS84Lat, snap.WGS84Lon, origLat, origLon)
	}
}

func TestLoginSMSFlowHappyPath(t *testing.T) {
	var srvURL string
	var gotIdentitySession bool
	mux := http.NewServeMux()
	mux.HandleFunc("/pass/serviceLogin", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`&&&START&&&{"qs":"?sid=iccc_app_api","_sign":"sig1","callback":"https://mobile.iccc.xiaomiev.com/mobile/sts"}`))
	})
	mux.HandleFunc("/pass/serviceLoginAuth2", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `&&&START&&&{"code":0,"notificationUrl":"%s/fe/service/identity/authStart?context=ctx99"}`, srvURL)
	})
	mux.HandleFunc("/fe/service/identity/authStart", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "identity_session", Value: "idsess1", Path: "/"})
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/identity/list", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`&&&START&&&{"code":0}`))
	})
	mux.HandleFunc("/identity/auth/verifyPhone", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("_flag") == "4" {
			_, _ = w.Write([]byte(`&&&START&&&{"code":0}`))
			return
		}
		_, _ = fmt.Fprintf(w, `&&&START&&&{"code":0,"location":"%s/pass/hop1"}`, srvURL)
	})
	mux.HandleFunc("/identity/auth/sendPhoneTicket", func(w http.ResponseWriter, r *http.Request) {
		if ck, err := r.Cookie("identity_session"); err == nil && ck.Value == "idsess1" {
			gotIdentitySession = true
		}
		_, _ = w.Write([]byte(`&&&START&&&{"code":0}`))
	})
	mux.HandleFunc("/pass/hop1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", srvURL+"/pass/hop2")
		w.WriteHeader(http.StatusFound)
	})
	mux.HandleFunc("/pass/hop2", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "passToken", Value: "pt_sms_ok", Path: "/"})
		http.SetCookie(w, &http.Cookie{Name: "userId", Value: "u_888", Path: "/"})
		http.SetCookie(w, &http.Cookie{Name: "cUserId", Value: "c_888", Path: "/"})
		w.WriteHeader(http.StatusOK)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	srvURL = srv.URL

	client := NewClient(WithBaseURLs(srv.URL, srv.URL))
	ps, ch, err := client.LoginStart(context.Background(), "13800138000", "secretpw")
	if err != nil {
		t.Fatalf("LoginStart: %v", err)
	}
	if !ch.NeedCode || !gotIdentitySession {
		t.Fatalf("expected NeedCode=true and identity_session cookie forwarded, got NeedCode=%v gotSess=%v", ch.NeedCode, gotIdentitySession)
	}
	creds, err := client.LoginVerifySMS(context.Background(), ps, "123456", "YSFTVtest1234_ab")
	if err != nil {
		t.Fatalf("LoginVerifySMS: %v", err)
	}
	if creds.PassToken != "pt_sms_ok" || creds.UserID != "u_888" || creds.ExpectedCUserID != "c_888" || creds.DeviceID != "YSFTVtest1234_ab" {
		t.Fatalf("unexpected creds: %+v", creds)
	}
}

func TestLoginVerifySMSRejectsUntrustedRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity/auth/verifyPhone" {
			_, _ = w.Write([]byte(`&&&START&&&{"code":0,"location":"https://evil.example.com/steal"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	client := NewClient(WithBaseURLs(srv.URL, srv.URL))
	ps := &PassportSession{Context: "ctx99", client: srv.Client()}
	_, err := client.LoginVerifySMS(context.Background(), ps, "123456", "YSFTVtest1234_ab")
	if !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("expected ErrUntrustedHost, got %v", err)
	}
}

func TestUnauthorizedIncludesSafeErrorDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":1003,"message":"device mismatch"}`))
	}))
	defer srv.Close()

	client := NewClient(WithBaseURLs(srv.URL, srv.URL))
	_, err := client.ListVehicles(context.Background(), provider.ServiceSession{ServiceToken: "tok", CUserID: "c1", MobileID: "dev1"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if !strings.Contains(err.Error(), "code=1003") {
		t.Fatalf("expected safe error detail code=1003, got %q", err.Error())
	}
}

func TestGenerateVirtualMobileID(t *testing.T) {
	re := regexp.MustCompile(`^[0-9A-F]{8}-[0-9A-F]{4}-4[0-9A-F]{3}-[89AB][0-9A-F]{3}-[0-9A-F]{12}$`)
	seen := make(map[string]bool)
	for i := 0; i < 20; i++ {
		id, err := GenerateVirtualMobileID()
		if err != nil {
			t.Fatalf("GenerateVirtualMobileID: %v", err)
		}
		if !re.MatchString(id) {
			t.Fatalf("mobileId %q does not match uppercase UUID v4 format", id)
		}
		if seen[id] {
			t.Fatalf("duplicate mobileId generated: %s", id)
		}
		seen[id] = true
	}
}

func TestRegisterDevice(t *testing.T) {
	regIDRE := regexp.MustCompile(`^[0-9a-f]{32}$`)
	codeToReturn := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != EndpointLoginDevice {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("mobileid") != "11111111-2222-4333-8444-555555555555" {
			t.Errorf("unexpected mobileid header: %q", r.Header.Get("mobileid"))
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body["bundleName"] != "com.mi.car.mobile" {
			t.Errorf("unexpected bundleName: %v", body["bundleName"])
		}
		regID, _ := body["regId"].(string)
		if !regIDRE.MatchString(regID) {
			t.Errorf("expected 32-char lowercase hex regId, got %q", regID)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": codeToReturn, "message": "ok"})
	}))
	defer srv.Close()

	client := NewClient(WithBaseURLs(srv.URL, srv.URL))
	sess := provider.ServiceSession{
		ServiceToken: "tok",
		CUserID:      "c1",
		MobileID:     "11111111-2222-4333-8444-555555555555",
	}
	if err := client.RegisterDevice(context.Background(), sess); err != nil {
		t.Fatalf("RegisterDevice happy path: %v", err)
	}

	codeToReturn = 500
	if err := client.RegisterDevice(context.Background(), sess); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on code 500, got %v", err)
	}
}

func TestFetchTelemetryLiveChargingFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code": 200,
			"data": map[string]interface{}{
				"properties": []map[string]interface{}{
					{"iid": "4.2.1", "value": 1, "timestamp": 1766280000000},
					{"iid": "4.2.2", "value": 2, "timestamp": 1766280000000},
					{"iid": "4.2.3", "value": 86, "timestamp": 1766280000000},
					{"iid": "4.2.4", "value": 34, "timestamp": 1766280000000},
					{"iid": "4.2.7", "value": 31.8, "timestamp": 1766280000000},
					{"iid": "4.2.8", "value": 213, "timestamp": 1766280000000},
					{"iid": "4.2.11", "value": 80, "timestamp": 1766280000000},
					{"iid": "4.2.12", "value": 32, "timestamp": 1766280000000},
					{"iid": "4.2.14", "value": 6.8, "timestamp": 1766280000000},
					{"iid": "4.2.15", "value": 1, "timestamp": 1766280000000},
					{"iid": "4.2.37", "value": 0.095, "timestamp": 1766280000000},
					{"iid": "4.4.1", "value": 72.0, "timestamp": 1766280000000},
					{"iid": "4.4.22", "value": 47, "timestamp": 1766280000000},
				},
			},
		})
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL))
	snap, err := c.FetchTelemetry(context.Background(), provider.ServiceSession{ServiceToken: "tok", CUserID: "c1", MobileID: "dev1"}, "v1")
	if err != nil {
		t.Fatalf("FetchTelemetry: %v", err)
	}
	if snap.ChargingState != "charging" || snap.ChargingPlugged == nil || !*snap.ChargingPlugged {
		t.Fatalf("unexpected charging state/plugged: state=%q plugged=%v", snap.ChargingState, snap.ChargingPlugged)
	}
	if snap.ChargingPowerKW == nil || *snap.ChargingPowerKW != 6.8 ||
		snap.ChargingVoltageV == nil || *snap.ChargingVoltageV != 213 ||
		snap.ChargingCurrentA == nil || *snap.ChargingCurrentA != 31.8 ||
		snap.ChargingEnergyAddedKWh == nil || *snap.ChargingEnergyAddedKWh != 0.095 {
		t.Fatalf("unexpected live charging metrics: %+v", snap)
	}
	if snap.ChargingMinutesRemaining == nil || *snap.ChargingMinutesRemaining != 86 ||
		snap.ChargingSpeedKMH == nil || *snap.ChargingSpeedKMH != 34 ||
		snap.ChargingStandardSpeedKMH == nil || *snap.ChargingStandardSpeedKMH != 47 ||
		snap.ChargingLimitPct == nil || *snap.ChargingLimitPct != 80 ||
		snap.ChargingCurrentLimitA == nil || *snap.ChargingCurrentLimitA != 32 {
		t.Fatalf("unexpected charging ETA/speed/limits: %+v", snap)
	}
}
