package collector

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/mimate/mimate/internal/provider"
	"github.com/mimate/mimate/internal/provider/xiaomi"
	"github.com/mimate/mimate/internal/storage"
)

const pendingLoginTTL = 10 * time.Minute

type pendingLogin struct {
	ps            *xiaomi.PassportSession
	label         string
	loginMode     string
	deviceProfile string
	deviceID      string
	mobileID      string
	expiresAt     time.Time
}

// Onboarder handles packet-capture-free in-browser Xiaomi SMS login and direct
// credential import into the encrypted PostgreSQL vault. Pending SMS challenges
// live strictly in memory with a 10-minute TTL and are never persisted.
type Onboarder struct {
	client  *xiaomi.Client
	store   storage.Store
	onReady func(context.Context)

	mu        sync.Mutex
	pending   map[string]pendingLogin
	pendingQR map[string]*provider.QRLoginStatus
}

// NewOnboarder creates an Onboarder backed by client and encrypted store.
func NewOnboarder(client *xiaomi.Client, store storage.Store, onReady func(context.Context)) *Onboarder {
	return &Onboarder{
		client:    client,
		store:     store,
		onReady:   onReady,
		pending:   make(map[string]pendingLogin),
		pendingQR: make(map[string]*provider.QRLoginStatus),
	}
}

func (o *Onboarder) pruneExpiredLocked(now time.Time) {
	for id, p := range o.pending {
		if now.After(p.expiresAt) {
			delete(o.pending, id)
		}
	}
	for id, q := range o.pendingQR {
		if q.Status == "pending" && now.After(q.ExpiresAt) {
			q.Status = "expired"
			q.Message = "二维码已过期，请重新生成"
			q.QRDataURI = ""
		}
		if now.After(q.ExpiresAt.Add(2 * time.Minute)) {
			delete(o.pendingQR, id)
		}
	}
}

func normalizeLoginMeta(label, loginMode string) (string, string) {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "Xiaomi EV"
	}
	if loginMode != "master" && loginMode != "shared" {
		loginMode = "shared"
	}
	return label, loginMode
}

// StartSMSLogin initiates a packet-capture-free Xiaomi account login using a
// consistent virtual device profile, freshly generated 16-char deviceId, and
// virtual mobileId UUID.
func (o *Onboarder) StartSMSLogin(ctx context.Context, username, password, label, loginMode, deviceProfile string) (challengeID string, needSMS bool, vehiclesAdded int, err error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return "", false, 0, errors.New("collector: username and password are required")
	}
	label, loginMode = normalizeLoginMeta(label, loginMode)
	deviceProfile = xiaomi.NormalizeDeviceProfile(deviceProfile)

	deviceID, err := xiaomi.GenerateAppDeviceID()
	if err != nil {
		return "", false, 0, err
	}
	mobileID, err := xiaomi.GenerateVirtualMobileID()
	if err != nil {
		return "", false, 0, err
	}

	slog.Info("onboard_sms_start", "module", "onboard", "mode", loginMode, "profile", deviceProfile)
	ps, ch, err := o.client.LoginStartWithProfile(ctx, username, password, deviceID, deviceProfile)
	if err != nil {
		slog.Warn("onboard_sms_failed", "module", "onboard", "mode", loginMode, "profile", deviceProfile, "err", err.Error())
		return "", false, 0, err
	}
	if !ch.NeedCode {
		if ps.DirectCreds == nil {
			slog.Warn("onboard_sms_failed", "module", "onboard", "mode", loginMode, "profile", deviceProfile, "reason", "missing_pass_token")
			return "", false, 0, errors.New("collector: login succeeded without passToken")
		}
		creds := *ps.DirectCreds
		creds.DeviceID = deviceID
		creds.MobileID = mobileID
		creds.DeviceProfile = deviceProfile
		n, ferr := o.finishOnboarding(ctx, label, loginMode, creds, true)
		return "", false, n, ferr
	}
	slog.Info("onboard_sms_need_code", "module", "onboard", "mode", loginMode, "profile", deviceProfile)

	var raw [16]byte
	_, _ = rand.Read(raw[:])
	cid := hex.EncodeToString(raw[:])
	now := time.Now().UTC()
	o.mu.Lock()
	o.pruneExpiredLocked(now)
	o.pending[cid] = pendingLogin{
		ps:            ps,
		label:         label,
		loginMode:     loginMode,
		deviceProfile: deviceProfile,
		deviceID:      deviceID,
		mobileID:      mobileID,
		expiresAt:     now.Add(pendingLoginTTL),
	}
	o.mu.Unlock()
	return cid, true, 0, nil
}

// VerifySMSLogin completes a pending SMS challenge, registers the virtual device,
// encrypts and stores credentials, imports discovered vehicles, and triggers sync.
func (o *Onboarder) VerifySMSLogin(ctx context.Context, challengeID, smsCode string) (int, error) {
	challengeID = strings.TrimSpace(challengeID)
	smsCode = strings.TrimSpace(smsCode)
	if challengeID == "" || smsCode == "" {
		return 0, errors.New("collector: challenge ID and SMS code are required")
	}

	now := time.Now().UTC()
	o.mu.Lock()
	o.pruneExpiredLocked(now)
	p, ok := o.pending[challengeID]
	if ok {
		delete(o.pending, challengeID)
	}
	o.mu.Unlock()
	if !ok {
		return 0, errors.New("collector: SMS verification session expired or not found")
	}

	slog.Info("onboard_sms_verify_start", "module", "onboard", "mode", p.loginMode, "profile", p.deviceProfile)
	creds, err := o.client.LoginVerifySMS(ctx, p.ps, smsCode, p.deviceID)
	if err != nil {
		slog.Warn("onboard_sms_verify_failed", "module", "onboard", "mode", p.loginMode, "profile", p.deviceProfile, "err", err.Error())
		return 0, err
	}
	creds.MobileID = p.mobileID
	creds.DeviceProfile = p.deviceProfile
	return o.finishOnboarding(ctx, p.label, p.loginMode, creds, true)
}

// StartQRLogin starts an official Xiaomi Passport QR code login session (no password,
// no verifyPhone risk check). When mobileID is provided, loginDevice is skipped to
// reuse the existing phone slot without kicking other devices.
func (o *Onboarder) StartQRLogin(ctx context.Context, label, loginMode, deviceProfile, deviceID, mobileID string) (provider.QRLoginStatus, error) {
	label, loginMode = normalizeLoginMeta(label, loginMode)
	deviceID = strings.TrimSpace(deviceID)
	mobileID = strings.TrimSpace(mobileID)
	deviceProfile = strings.TrimSpace(deviceProfile)
	if deviceProfile == "" && len(mobileID) == 36 {
		deviceProfile = "ios"
	}
	deviceProfile = xiaomi.NormalizeDeviceProfile(deviceProfile)

	deviceIDProvided := deviceID != ""
	mobileIDProvided := mobileID != ""
	shouldRegister := false
	if mobileID == "" {
		gen, err := xiaomi.GenerateVirtualMobileID()
		if err != nil {
			return provider.QRLoginStatus{}, err
		}
		mobileID = gen
		shouldRegister = true
	}

	slog.Info("onboard_qr_start",
		"module", "onboard",
		"mode", loginMode,
		"profile", deviceProfile,
		"will_register_device", shouldRegister,
		"mobile_id_provided", mobileIDProvided,
		"device_id_provided", deviceIDProvided,
	)

	init, err := o.client.StartQRLogin(ctx, deviceID, deviceProfile)
	if err != nil {
		slog.Warn("onboard_qr_failed", "module", "onboard", "step", "init", "mode", loginMode, "profile", deviceProfile, "err", err.Error())
		return provider.QRLoginStatus{}, err
	}

	var raw [16]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(init.TimeoutSec) * time.Second)
	status := &provider.QRLoginStatus{
		ID:        id,
		Status:    "pending",
		QRDataURI: "data:image/png;base64," + base64.StdEncoding.EncodeToString(init.QRImagePNG),
		Tips:      init.Tips,
		ExpiresAt: expiresAt,
	}

	o.mu.Lock()
	o.pruneExpiredLocked(now)
	o.pendingQR[id] = status
	snapshot := *status
	o.mu.Unlock()

	go func() {
		pollCtx, cancel := context.WithDeadline(context.Background(), expiresAt)
		defer cancel()
		creds, perr := o.client.PollQRLogin(pollCtx, init)
		if perr != nil {
			o.mu.Lock()
			if st, ok := o.pendingQR[id]; ok {
				if errors.Is(perr, context.DeadlineExceeded) {
					st.Status = "expired"
					st.Message = "二维码已过期，请重新生成"
					slog.Warn("onboard_qr_expired", "module", "onboard", "mode", loginMode, "profile", deviceProfile)
				} else {
					st.Status = "failed"
					st.Message = "扫码登录失败：" + perr.Error()
					slog.Warn("onboard_qr_failed", "module", "onboard", "step", "poll", "mode", loginMode, "profile", deviceProfile, "err", perr.Error())
				}
				st.QRDataURI = ""
			}
			o.mu.Unlock()
			return
		}
		creds.MobileID = mobileID
		creds.DeviceProfile = deviceProfile
		count, ferr := o.finishOnboarding(pollCtx, label, loginMode, creds, shouldRegister)
		o.mu.Lock()
		if st, ok := o.pendingQR[id]; ok {
			st.QRDataURI = ""
			if ferr != nil {
				st.Status = "failed"
				st.Message = "扫码成功但绑定失败：" + ferr.Error()
				slog.Error("onboard_qr_failed", "module", "onboard", "step", "finish", "mode", loginMode, "profile", deviceProfile, "err", ferr.Error())
			} else {
				st.Status = "completed"
				st.VehiclesAdded = count
				st.Message = "扫码绑定成功"
				slog.Info("onboard_qr_completed", "module", "onboard", "mode", loginMode, "profile", deviceProfile, "vehicles_added", count)
			}
		}
		o.mu.Unlock()
	}()

	return snapshot, nil
}

// GetQRLoginStatus returns a non-secret snapshot of an active or completed QR session.
func (o *Onboarder) GetQRLoginStatus(id string) (provider.QRLoginStatus, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return provider.QRLoginStatus{}, false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pruneExpiredLocked(time.Now().UTC())
	st, ok := o.pendingQR[id]
	if !ok {
		return provider.QRLoginStatus{}, false
	}
	return *st, true
}

// ImportCredentials verifies and encrypts user-supplied Xiaomi credentials.
// Missing deviceId or mobileId values are auto-generated and registered virtually;
// when an existing phone's mobileId is supplied, loginDevice is skipped to share its slot.
func (o *Onboarder) ImportCredentials(ctx context.Context, label, loginMode, deviceProfile, userID, passToken, deviceID, mobileID, cUserID string) (int, error) {
	label, loginMode = normalizeLoginMeta(label, loginMode)
	userID = strings.TrimSpace(userID)
	passToken = strings.TrimSpace(passToken)
	deviceID = strings.TrimSpace(deviceID)
	mobileID = strings.TrimSpace(mobileID)
	cUserID = strings.TrimSpace(cUserID)
	deviceProfile = strings.TrimSpace(deviceProfile)
	if userID == "" || passToken == "" {
		return 0, errors.New("collector: userId and passToken are required")
	}
	if deviceProfile == "" && len(mobileID) == 36 {
		deviceProfile = "ios"
	}
	deviceProfile = xiaomi.NormalizeDeviceProfile(deviceProfile)
	mobileIDProvided := mobileID != ""
	shouldRegister := false
	if deviceID == "" {
		gen, err := xiaomi.GenerateAppDeviceID()
		if err != nil {
			return 0, err
		}
		deviceID = gen
	}
	if mobileID == "" {
		gen, err := xiaomi.GenerateVirtualMobileID()
		if err != nil {
			return 0, err
		}
		mobileID = gen
		shouldRegister = true
	}
	slog.Info("onboard_import_start",
		"module", "onboard",
		"mode", loginMode,
		"profile", deviceProfile,
		"will_register_device", shouldRegister,
		"mobile_id_provided", mobileIDProvided,
	)
	creds := provider.AccountCredentials{
		PassToken:       passToken,
		UserID:          userID,
		DeviceID:        deviceID,
		MobileID:        mobileID,
		DeviceProfile:   deviceProfile,
		ExpectedCUserID: cUserID,
	}
	return o.finishOnboarding(ctx, label, loginMode, creds, shouldRegister)
}

func (o *Onboarder) finishOnboarding(ctx context.Context, label, loginMode string, creds provider.AccountCredentials, register bool) (int, error) {
	slog.Info("onboard_step_sts_exchange", "module", "onboard", "mode", loginMode, "profile", creds.DeviceProfile)
	sess, err := o.client.ExchangePassToken(ctx, creds)
	if err != nil {
		slog.Error("onboard_step_sts_exchange", "module", "onboard", "mode", loginMode, "profile", creds.DeviceProfile, "status", "error", "err", err.Error())
		return 0, err
	}
	slog.Info("onboard_step_register_device", "module", "onboard", "skipped", !register, "profile", sess.DeviceProfile)
	if register {
		if err := o.client.RegisterDevice(ctx, sess); err != nil {
			slog.Error("onboard_step_register_device", "module", "onboard", "profile", sess.DeviceProfile, "status", "error", "err", err.Error())
			return 0, err
		}
	}
	cars, err := o.client.ListVehicles(ctx, sess)
	if err != nil {
		slog.Error("onboard_step_list_vehicles", "module", "onboard", "profile", sess.DeviceProfile, "status", "error", "err", err.Error())
		return 0, err
	}
	slog.Info("onboard_step_list_vehicles", "module", "onboard", "vehicles_count", len(cars))
	acctID, err := o.store.UpsertAccountWithCredentials(ctx, storage.AccountRecord{
		Label:     label,
		LoginMode: loginMode,
		DeviceID:  creds.DeviceID,
	}, creds, &sess)
	if err != nil {
		slog.Error("onboard_step_save_account", "module", "onboard", "status", "error", "err", err.Error())
		return 0, err
	}
	for _, car := range cars {
		if _, uerr := o.store.UpsertVehicle(ctx, acctID, car); uerr != nil {
			slog.Error("onboard_step_save_account", "module", "onboard", "account_id", acctID, "status", "error", "err", uerr.Error())
			return 0, uerr
		}
	}
	slog.Info("onboard_step_save_account", "module", "onboard", "account_id", acctID, "vehicles_count", len(cars), "status", "ok")
	if o.onReady != nil {
		slog.Info("onboard_trigger_initial_sync", "module", "onboard", "account_id", acctID)
		go o.onReady(context.Background())
	}
	return len(cars), nil
}
