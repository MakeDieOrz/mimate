package xiaomi

import (
	"strings"
)

// DeviceProfile defines a single consistent virtual device identity shared
// across Xiaomi Passport authentication, IcccUserDeviceService/loginDevice,
// and all subsequent mobile.iccc.xiaomiev.com API calls.
type DeviceProfile struct {
	Name           string
	OS             string // body / query deviceOsType ("android" or "ios")
	HeaderOS       string // mobile API header deviceostype ("android" or "iOS")
	Vendor         string
	Model          string // marketing model for loginDevice body & headers
	HeaderModel    string // hardware identifier for mobile API devicemodel header
	OSVersion      string
	AppVersion     string
	AppVersionCode string
	AndroidSDK     string
	PushType       string
	SDKVersion     string
	PassportUA     string
	MobileUA       string
	LoginDeviceUA  string
	XUserAgent     string
}

var deviceProfiles = map[string]DeviceProfile{
	"android": {
		Name:           "android",
		OS:             "android",
		HeaderOS:       "android",
		Vendor:         "Xiaomi",
		Model:          "24129PN74C",
		HeaderModel:    "24129PN74C",
		OSVersion:      "15",
		AppVersion:     "2.11.4",
		AppVersionCode: "26121417",
		AndroidSDK:     "35",
		PushType:       "MIPUSH",
		SDKVersion:     "4.2.77",
		PassportUA:     "APP/com.mi.car.mobile APPV/2.11.4 AndroidPassportSDK/4.2.77 Android/15",
		MobileUA:       "Dalvik/2.1.0 (Linux; U; Android 15; 24129PN74C Build/AQ3A.240812.002)",
		LoginDeviceUA:  "Dalvik/2.1.0 (Linux; U; Android 15; 24129PN74C Build/AQ3A.240812.002)",
		XUserAgent:     "channel/car platform/car.android",
	},
	"ios": {
		Name:           "ios",
		OS:             "ios",
		HeaderOS:       "iOS",
		Vendor:         "Apple",
		Model:          "iPhone 16 Pro",
		HeaderModel:    "iPhone17,1",
		OSVersion:      "27.4.0",
		AppVersion:     "2.11.4",
		AppVersionCode: "26121417",
		AndroidSDK:     "",
		PushType:       "GE_TUI",
		SDKVersion:     "4.2.77",
		PassportUA:     "APP/com.mi.car.mobile APPV/2.11.4 iosPassportSDK/4.2.77 iOS/27.4 MK/aVBob25lMTcsMQ== DEVT/aVBob25l DEVS/aU9T BRA/QXBwbGU= L/zh_CN",
		MobileUA:       "Runner/2.11.4 (com.mi.car.mobile; build:26121417; iOS 27.4.0) Alamofire/5.10.2",
		LoginDeviceUA:  "Runner/26121417 CFNetwork/3896.400.1 Darwin/27.4.0",
		XUserAgent:     "channel/car platform/car.ios",
	},
	"ipad": {
		Name:           "ipad",
		OS:             "ios",
		HeaderOS:       "iOS",
		Vendor:         "Apple",
		Model:          "iPad Pro",
		HeaderModel:    "iPad16,3",
		OSVersion:      "27.4.0",
		AppVersion:     "2.11.4",
		AppVersionCode: "26121417",
		AndroidSDK:     "",
		PushType:       "GE_TUI",
		SDKVersion:     "4.2.77",
		PassportUA:     "APP/com.mi.car.mobile APPV/2.11.4 iosPassportSDK/4.2.77 iOS/27.4 MK/aVBhZDE2LDM= DEVT/aVBhZA== DEVS/aU9T BRA/QXBwbGU= L/zh_CN",
		MobileUA:       "Runner/2.11.4 (com.mi.car.mobile; build:26121417; iOS 27.4.0) Alamofire/5.10.2",
		LoginDeviceUA:  "Runner/26121417 CFNetwork/3896.400.1 Darwin/27.4.0",
		XUserAgent:     "channel/car platform/car.ios",
	},
}

// NormalizeDeviceProfile maps user input to one of "android", "ios", or "ipad",
// defaulting safely to "android".
func NormalizeDeviceProfile(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ios", "iphone":
		return "ios"
	case "ipad", "tablet":
		return "ipad"
	default:
		return "android"
	}
}

// ProfileFor returns the consistent DeviceProfile for the given name.
func ProfileFor(name string) DeviceProfile {
	return deviceProfiles[NormalizeDeviceProfile(name)]
}

// MobileHeaders returns HTTP headers matching the real mobile app for business API calls.
func (p DeviceProfile) MobileHeaders() map[string]string {
	hdrs := map[string]string{
		"deviceappversioncode": p.AppVersionCode,
		"deviceappversionname": p.AppVersion,
		"deviceappversion":     p.AppVersion,
		"deviceostype":         p.HeaderOS,
		"accept-language":      "zh-CN",
		"devicevendor":         p.Vendor,
		"devicemodel":          p.HeaderModel,
		"deviceosversion":      p.OSVersion,
		"devicereleasechannel": "1",
		"devicepackagetype":    "1",
		"apptype":              "1",
		"x-user-agent":         p.XUserAgent,
	}
	if p.AndroidSDK != "" {
		hdrs["androidsdkversion"] = p.AndroidSDK
	}
	return hdrs
}

// LoginDeviceHeaders returns HTTP headers matching the real mobile app capture for
// IcccUserDeviceService/loginDevice.
func (p DeviceProfile) LoginDeviceHeaders() map[string]string {
	hdrs := map[string]string{
		"deviceostype":         p.OS,
		"deviceappversionname": p.AppVersion,
		"deviceappversioncode": p.AppVersionCode,
		"deviceosversion":      p.OSVersion,
		"devicevendor":         p.Vendor,
		"devicemodel":          p.Model,
		"devicepackagetype":    "release",
	}
	if p.AndroidSDK != "" {
		hdrs["androidsdkversion"] = p.AndroidSDK
	}
	return hdrs
}

// BodyMap returns device metadata fields expected by parking-spot/query and similar JSON bodies.
func (p DeviceProfile) BodyMap() map[string]interface{} {
	return map[string]interface{}{
		"deviceOsType":     p.OS,
		"deviceOsVersion":  p.OSVersion,
		"deviceAppVersion": p.AppVersion,
		"deviceModel":      p.Model,
		"deviceVendor":     p.Vendor,
	}
}
