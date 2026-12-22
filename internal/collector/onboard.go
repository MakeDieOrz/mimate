package collector

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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

	mu      sync.Mutex
	pending map[string]pendingLogin
}

// NewOnboarder creates an Onboarder backed by client and encrypted store.
func NewOnboarder(client *xiaomi.Client, store storage.Store, onReady func(context.Context)) *Onboarder {
	return &Onboarder{
		client:  client,
		store:   store,
		onReady: onReady,
		pending: make(map[string]pendingLogin),
	}
}

func (o *Onboarder) pruneExpiredLocked(now time.Time) {
	for id, p := range o.pending {
		if now.After(p.expiresAt) {
			delete(o.pending, id)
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

	ps, ch, err := o.client.LoginStartWithProfile(ctx, username, password, deviceID, deviceProfile)
	if err != nil {
		return "", false, 0, err
	}
	if !ch.NeedCode {
		if ps.DirectCreds == nil {
			return "", false, 0, errors.New("collector: login succeeded without passToken")
		}
		creds := *ps.DirectCreds
		creds.DeviceID = deviceID
		creds.MobileID = mobileID
		creds.DeviceProfile = deviceProfile
		n, ferr := o.finishOnboarding(ctx, label, loginMode, creds, true)
		return "", false, n, ferr
	}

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

	creds, err := o.client.LoginVerifySMS(ctx, p.ps, smsCode, p.deviceID)
	if err != nil {
		return 0, err
	}
	creds.MobileID = p.mobileID
	creds.DeviceProfile = p.deviceProfile
	return o.finishOnboarding(ctx, p.label, p.loginMode, creds, true)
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
	sess, err := o.client.ExchangePassToken(ctx, creds)
	if err != nil {
		return 0, err
	}
	if register {
		if err := o.client.RegisterDevice(ctx, sess); err != nil {
			return 0, err
		}
	}
	cars, err := o.client.ListVehicles(ctx, sess)
	if err != nil {
		return 0, err
	}
	acctID, err := o.store.UpsertAccountWithCredentials(ctx, storage.AccountRecord{
		Label:     label,
		LoginMode: loginMode,
		DeviceID:  creds.DeviceID,
	}, creds, &sess)
	if err != nil {
		return 0, err
	}
	for _, car := range cars {
		if _, uerr := o.store.UpsertVehicle(ctx, acctID, car); uerr != nil {
			return 0, uerr
		}
	}
	if o.onReady != nil {
		go o.onReady(context.Background())
	}
	return len(cars), nil
}
