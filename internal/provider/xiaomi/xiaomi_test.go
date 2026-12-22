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
	"time"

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
	ps, ch, err := client.LoginStartWithProfile(context.Background(), "13800138000", "secretpw", "YSFTVtest1234_ab", "android")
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
	if creds.PassToken != "pt_sms_ok" || creds.UserID != "u_888" || creds.ExpectedCUserID != "c_888" || creds.DeviceID != "YSFTVtest1234_ab" || creds.DeviceProfile != "android" {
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
	var lastHdr http.Header
	var lastBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != EndpointLoginDevice {
			http.NotFound(w, r)
			return
		}
		lastHdr = r.Header.Clone()
		if r.Header.Get("mobileid") != "11111111-2222-4333-8444-555555555555" {
			t.Errorf("unexpected mobileid header: %q", r.Header.Get("mobileid"))
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		lastBody = body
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
	for _, tc := range []struct {
		profile    string
		wantOS     string
		wantVendor string
		wantPush   string
		wantNoSDK  bool
	}{
		{"android", "android", "Xiaomi", "MIPUSH", false},
		{"ios", "ios", "Apple", "GE_TUI", true},
		{"ipad", "ios", "Apple", "GE_TUI", true},
	} {
		sess := provider.ServiceSession{
			ServiceToken:  "tok",
			CUserID:       "c1",
			MobileID:      "11111111-2222-4333-8444-555555555555",
			DeviceProfile: tc.profile,
		}
		if err := client.RegisterDevice(context.Background(), sess); err != nil {
			t.Fatalf("RegisterDevice(%s): %v", tc.profile, err)
		}
		if lastBody["deviceOsType"] != tc.wantOS || lastHdr.Get("deviceostype") != tc.wantOS {
			t.Fatalf("profile %s OS mismatch: body=%v hdr=%s", tc.profile, lastBody["deviceOsType"], lastHdr.Get("deviceostype"))
		}
		if lastBody["deviceVendor"] != tc.wantVendor || lastHdr.Get("devicevendor") != tc.wantVendor {
			t.Fatalf("profile %s vendor mismatch: body=%v hdr=%s", tc.profile, lastBody["deviceVendor"], lastHdr.Get("devicevendor"))
		}
		if lastBody["pushType"] != tc.wantPush {
			t.Fatalf("profile %s pushType mismatch: got %v want %s", tc.profile, lastBody["pushType"], tc.wantPush)
		}
		if tc.wantNoSDK && lastHdr.Get("androidsdkversion") != "" {
			t.Fatalf("profile %s must omit androidsdkversion header, got %q", tc.profile, lastHdr.Get("androidsdkversion"))
		}
		if strings.Contains(lastHdr.Get("Cookie"), "mobile_id=") {
			t.Fatalf("loginDevice cookie should match capture (mobileId only, not mobile_id), got %q", lastHdr.Get("Cookie"))
		}
	}

	codeToReturn = 500
	sess := provider.ServiceSession{ServiceToken: "tok", CUserID: "c1", MobileID: "11111111-2222-4333-8444-555555555555"}
	if err := client.RegisterDevice(context.Background(), sess); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on code 500, got %v", err)
	}
}

func TestLoginStartWithProfileAndTrustTrue(t *testing.T) {
	var seenInitCookie, seenInitUA, seenTrust string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pass/serviceLogin":
			seenInitCookie = r.Header.Get("Cookie")
			seenInitUA = r.Header.Get("User-Agent")
			_, _ = w.Write([]byte(`&&&START&&&{"qs":"q"," _sign":"s","_sign":"s","callback":"cb"}`))
		case "/pass/serviceLoginAuth2":
			_, _ = w.Write([]byte(`&&&START&&&{"code":0,"notificationUrl":"` + srv.URL + `/identity/authStart?context=ctx123"}`))
		case "/identity/authStart", "/identity/list", "/identity/auth/verifyPhone":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				seenTrust = r.FormValue("trust")
				http.SetCookie(w, &http.Cookie{Name: "passToken", Value: "pt_ok", Path: "/"})
				http.SetCookie(w, &http.Cookie{Name: "userId", Value: "12345", Path: "/"})
				_, _ = w.Write([]byte(`{"location":"` + srv.URL + `/done"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/identity/auth/sendPhoneTicket":
			_, _ = w.Write([]byte(`{"code":0}`))
		default:
			_, _ = w.Write([]byte(`ok`))
		}
	}))
	defer srv.Close()

	client := NewClient(WithBaseURLs(srv.URL, srv.URL))
	ps, ch, err := client.LoginStartWithProfile(context.Background(), "user@example.com", "secret", "AbCdEfGh12345678", "ios")
	if err != nil {
		t.Fatalf("LoginStartWithProfile: %v", err)
	}
	if !ch.NeedCode || ps.DeviceID != "AbCdEfGh12345678" || ps.DeviceProfile != "ios" {
		t.Fatalf("unexpected challenge/session: ch=%+v ps=%+v", ch, ps)
	}
	if !strings.Contains(seenInitCookie, "deviceId=AbCdEfGh12345678") || !strings.Contains(seenInitCookie, "sdkVersion=") {
		t.Fatalf("expected deviceId and sdkVersion cookies on initial serviceLogin, got %q", seenInitCookie)
	}
	if !strings.Contains(seenInitUA, "iosPassportSDK") {
		t.Fatalf("expected native iOS Passport UA, got %q", seenInitUA)
	}
	creds, err := client.LoginVerifySMS(context.Background(), ps, "654321", "")
	if err != nil {
		t.Fatalf("LoginVerifySMS: %v", err)
	}
	if seenTrust != "true" {
		t.Fatalf("expected verifyPhone trust=true, got %q", seenTrust)
	}
	if creds.DeviceID != "AbCdEfGh12345678" || creds.DeviceProfile != "ios" {
		t.Fatalf("unexpected returned creds metadata: %+v", creds)
	}
}

func TestStripHTML(t *testing.T) {
	in := `<ul><li style="line-height: 2;">新增功能 &amp; 优化</li><li>修复已知问题<br/>提升稳定性</li></ul>`
	got := stripHTML(in)
	if strings.Contains(got, "<") || strings.Contains(got, ">") || strings.Contains(got, "&amp;") {
		t.Fatalf("expected clean plain text, got %q", got)
	}
	if !strings.Contains(got, "新增功能 & 优化") || !strings.Contains(got, "提升稳定性") {
		t.Fatalf("expected readable content preserved, got %q", got)
	}
}

func TestValidateAllowedURLIdentityHostsAndFragment(t *testing.T) {
	c := NewClient()
	u, err := c.validateAllowedURL("https://cn.account.xiaomi.com/fe/service/identity/authStart?context=abc#step1")
	if err != nil {
		t.Fatalf("expected official identity host with fragment allowed, got %v", err)
	}
	if u.Fragment != "" {
		t.Fatalf("expected fragment stripped, got %q", u.Fragment)
	}
	if _, err := c.validateAllowedURL("https://evil.example.com/identity"); !errors.Is(err, ErrUntrustedHost) || !strings.Contains(err.Error(), "evil.example.com") {
		t.Fatalf("expected ErrUntrustedHost mentioning evil.example.com, got %v", err)
	}
	if _, err := c.validateSTSLocations("https://cn.account.xiaomi.com/mobile/sts"); !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("validateSTSLocations must still reject non-mobile host, got %v", err)
	}
	if _, err := c.validateSTSLocations("https://mobile.iccc.xiaomiev.com/mobile/sts#frag"); !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("validateSTSLocations must still reject fragments, got %v", err)
	}
}

func TestQRLoginHappyPathAndUntrustedLP(t *testing.T) {
	pollCalls := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/longPolling/loginUrl":
			_, _ = w.Write([]byte(`&&&START&&&{"code":0,"desc":"ok","qr":"` + srv.URL + `/pass/qr/login?t=1","lp":"` + srv.URL + `/lp/s?k=1","timeout":120,"qrTips":"scan"}`))
		case "/pass/qr/login":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
		case "/lp/s":
			pollCalls++
			if pollCalls == 1 {
				_, _ = w.Write([]byte(`&&&START&&&{"code":70016,"desc":"waiting"}`))
				return
			}
			_, _ = w.Write([]byte(`&&&START&&&{"code":0,"passToken":"pt_qr","userId":999,"cUserId":"cu_qr"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(WithBaseURLs(srv.URL, srv.URL))
	if _, err := c.validateLPURL("https://evil.example.com/lp/s?k=1"); !errors.Is(err, ErrUntrustedHost) {
		t.Fatalf("expected ErrUntrustedHost for untrusted LP host, got %v", err)
	}
	init, err := c.StartQRLogin(context.Background(), "QRDev12345678901", "android")
	if err != nil {
		t.Fatalf("StartQRLogin: %v", err)
	}
	if len(init.QRImagePNG) == 0 || init.DeviceID != "QRDev12345678901" || init.DeviceProfile != "android" {
		t.Fatalf("unexpected QRLoginInit: %+v", init)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	creds, err := c.PollQRLogin(ctx, init)
	if err != nil {
		t.Fatalf("PollQRLogin: %v", err)
	}
	if creds.PassToken != "pt_qr" || creds.UserID != "999" || creds.ExpectedCUserID != "cu_qr" || creds.DeviceID != "QRDev12345678901" {
		t.Fatalf("unexpected QR creds: %+v", creds)
	}
	if pollCalls < 2 {
		t.Fatalf("expected retry on 70016, pollCalls=%d", pollCalls)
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
