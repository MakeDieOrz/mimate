package geo

import (
	"math"
	"testing"
)

func TestGCJ02WGS84RoundTrip(t *testing.T) {
	// Tiananmen Square, Beijing (WGS-84 approx).
	origLat, origLon := 39.908722, 116.397496
	gLat, gLon := WGS84ToGCJ02(origLat, origLon)
	if math.Abs(gLat-origLat) < 1e-4 || math.Abs(gLon-origLon) < 1e-4 {
		t.Fatalf("expected visible GCJ-02 offset in China, got (%f, %f)", gLat, gLon)
	}
	wLat, wLon := GCJ02ToWGS84(gLat, gLon)
	if math.Abs(wLat-origLat) > 1e-5 || math.Abs(wLon-origLon) > 1e-5 {
		t.Fatalf("round-trip drift too large: got (%f, %f) want (%f, %f)", wLat, wLon, origLat, origLon)
	}
}

func TestNormalizeCoord(t *testing.T) {
	lat, lon := 30.775856, 120.672364
	// WGS-84 (coordType=0) stays untouched.
	nLat, nLon := NormalizeCoord(lat, lon, CoordTypeWGS84)
	if nLat != lat || nLon != lon {
		t.Fatalf("WGS84 should not be transformed: got (%f, %f)", nLat, nLon)
	}
	// GCJ-02 (coordType=2) shifts to WGS-84.
	gLat, gLon := WGS84ToGCJ02(lat, lon)
	backLat, backLon := NormalizeCoord(gLat, gLon, CoordTypeGCJ02)
	if math.Abs(backLat-lat) > 1e-5 || math.Abs(backLon-lon) > 1e-5 {
		t.Fatalf("NormalizeCoord GCJ02 mismatch: got (%f, %f) want (%f, %f)", backLat, backLon, lat, lon)
	}
	// Outside China stays untouched even for GCJ-02 flag.
	usLat, usLon := 37.7749, -122.4194
	oLat, oLon := NormalizeCoord(usLat, usLon, CoordTypeGCJ02)
	if oLat != usLat || oLon != usLon {
		t.Fatalf("outside China should passthrough, got (%f, %f)", oLat, oLon)
	}
}

func TestGeofenceCircleAndPolygon(t *testing.T) {
	if !PointInCircle(39.9087, 116.3975, 39.90872, 116.39750, 50) {
		t.Fatal("expected point inside 50m circle")
	}
	if PointInCircle(39.9187, 116.3975, 39.90872, 116.39750, 100) {
		t.Fatal("expected point outside 100m circle")
	}

	square := []Point{
		{Lat: 31.0, Lon: 121.0},
		{Lat: 31.0, Lon: 121.1},
		{Lat: 31.1, Lon: 121.1},
		{Lat: 31.1, Lon: 121.0},
	}
	if !PointInPolygon(31.05, 121.05, square) {
		t.Fatal("expected point inside square")
	}
	if PointInPolygon(31.2, 121.05, square) {
		t.Fatal("expected point outside square")
	}
}

func TestMatchGeofenceSpecificity(t *testing.T) {
	fences := []GeofenceSpec{
		{ID: 1, Kind: "circle", CenterLat: 39.9087, CenterLon: 116.3975, RadiusMeters: 1000},
		{ID: 2, Kind: "circle", CenterLat: 39.9087, CenterLon: 116.3975, RadiusMeters: 120},
		{ID: 3, Kind: "polygon", Polygon: []Point{
			{Lat: 31.0, Lon: 121.0}, {Lat: 31.0, Lon: 121.2},
			{Lat: 31.2, Lon: 121.2}, {Lat: 31.2, Lon: 121.0},
		}},
	}
	if id, ok := MatchGeofence(39.90872, 116.39752, fences); !ok || id != 2 {
		t.Fatalf("expected smallest circle id=2, got id=%d ok=%v", id, ok)
	}
	if id, ok := MatchGeofence(39.9130, 116.3975, fences); !ok || id != 1 {
		t.Fatalf("expected outer circle id=1, got id=%d ok=%v", id, ok)
	}
	if id, ok := MatchGeofence(31.1, 121.1, fences); !ok || id != 3 {
		t.Fatalf("expected polygon fallback id=3, got id=%d ok=%v", id, ok)
	}
	if _, ok := MatchGeofence(25.0, 100.0, fences); ok {
		t.Fatal("expected no match outside all geofences")
	}
}

func TestMatchAdminDivisionByCoordsAndHint(t *testing.T) {
	cases := []struct {
		name     string
		lat, lon float64
		hint     string
		wantCity string
		wantProv string
		wantOK   bool
	}{
		{"beijing_coords", 39.91, 116.40, "", "北京市", "北京市", true},
		{"shanghai_coords", 31.23, 121.48, "", "上海市", "上海市", true},
		{"hangzhou_coords", 30.28, 120.16, "", "杭州市", "浙江省", true},
		{"shenzhen_coords", 22.55, 114.06, "", "深圳市", "广东省", true},
		{"chengdu_coords", 30.58, 104.07, "", "成都市", "四川省", true},
		{"hint_only", 0, 0, "广东省深圳市南山区科技园", "深圳市", "广东省", true},
		{"overseas_miss", 37.7749, -122.4194, "", "", "", false},
	}
	for _, tc := range cases {
		got, ok := MatchAdminDivision(tc.lat, tc.lon, tc.hint)
		if ok != tc.wantOK {
			t.Fatalf("%s: got ok=%v want %v (%+v)", tc.name, ok, tc.wantOK, got)
		}
		if ok && (got.City != tc.wantCity || got.Province != tc.wantProv) {
			t.Fatalf("%s: got %s/%s want %s/%s", tc.name, got.Province, got.City, tc.wantProv, tc.wantCity)
		}
	}
}

func TestAdminDivisionsDatasetIntegrityAndRemotePrefectures(t *testing.T) {
	if got := AdminDivisionCount(); got < 320 {
		t.Fatalf("expected >= 320 offline prefecture-level divisions, got %d", got)
	}
	seen := make(map[string]bool, AdminDivisionCount())
	for _, d := range cnAdminDivisions {
		if len(d.Adcode) != 6 || seen[d.Adcode] {
			t.Fatalf("invalid or duplicate adcode %q (%s/%s)", d.Adcode, d.Province, d.City)
		}
		seen[d.Adcode] = true
		if OutOfChina(d.Lat, d.Lon) {
			t.Fatalf("division %s/%s coords out of China bounds: (%f, %f)", d.Province, d.City, d.Lat, d.Lon)
		}
	}
	remote := []struct {
		lat, lon float64
		wantBase string
	}{
		{29.65, 91.17, "拉萨"},
		{39.47, 75.99, "喀什"},
		{47.84, 88.14, "阿勒泰"},
		{18.25, 109.51, "三亚"},
		{22.01, 100.80, "西双版纳"},
		{30.27, 109.49, "恩施"},
		{42.26, 118.89, "赤峰"},
		{49.21, 119.77, "呼伦贝尔"},
		{42.82, 93.52, "哈密"},
	}
	for _, tc := range remote {
		got, ok := MatchAdminDivision(tc.lat, tc.lon, "")
		if !ok {
			t.Fatalf("expected match for %s (%f, %f)", tc.wantBase, tc.lat, tc.lon)
		}
		if base := trimDivisionSuffix(got.City); base != tc.wantBase {
			t.Fatalf("coords (%f, %f): got %s want %s", tc.lat, tc.lon, got.City, tc.wantBase)
		}
	}
}

func TestMatchAdminDistrictDatasetAndLookup(t *testing.T) {
	if got := AdminDistrictCount(); got < 150 {
		t.Fatalf("expected >= 150 offline districts, got %d", got)
	}
	seen := make(map[string]bool, AdminDistrictCount())
	for _, d := range cnAdminDistricts {
		if len(d.Adcode) != 6 || seen[d.Adcode] {
			t.Fatalf("invalid or duplicate district adcode %q (%s/%s/%s)", d.Adcode, d.Province, d.City, d.District)
		}
		seen[d.Adcode] = true
		if OutOfChina(d.Lat, d.Lon) {
			t.Fatalf("district %s/%s/%s out of China bounds", d.Province, d.City, d.District)
		}
	}
	cases := []struct {
		name     string
		lat, lon float64
		cityHint string
		wantDist string
		wantOK   bool
	}{
		{"bj_fengtai", 39.8277, 116.2976, "北京市", "丰台区", true},
		{"bj_haidian", 39.9593, 116.2981, "北京市", "海淀区", true},
		{"bj_chaoyang", 39.9215, 116.4864, "", "朝阳区", true},
		{"bj_dongcheng", 39.9284, 116.4164, "北京市", "东城区", true},
		{"sh_pudong", 31.2215, 121.5444, "上海市", "浦东新区", true},
		{"sz_nanshan", 22.5333, 113.9304, "深圳市", "南山区", true},
		{"hz_xihu", 30.2596, 120.1302, "杭州市", "西湖区", true},
		{"overseas", 37.7749, -122.4194, "", "", false},
	}
	for _, tc := range cases {
		got, ok := MatchAdminDistrict(tc.lat, tc.lon, tc.cityHint)
		if ok != tc.wantOK {
			t.Fatalf("%s: got ok=%v want %v (%+v)", tc.name, ok, tc.wantOK, got)
		}
		if ok && got.District != tc.wantDist {
			t.Fatalf("%s: got district=%q want %q (%+v)", tc.name, got.District, tc.wantDist, got)
		}
	}
}

func TestMatchAdminDistrictByText(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		cityHint string
		wantCity string
		wantDist string
		wantOK   bool
	}{
		{"bj_full_addr", "北京市海淀区中关村", "", "北京市", "海淀区", true},
		{"bj_with_hint", "丰台区科技园", "北京市", "北京市", "丰台区", true},
		{"disambig_bj_chaoyang", "朝阳区望京", "北京市", "北京市", "朝阳区", true},
		{"disambig_cc_chaoyang", "朝阳区红旗街", "长春市", "长春市", "朝阳区", true},
		{"ambiguous_without_city", "朝阳区某路", "", "", "", false},
		{"unique_district_only", "浦东新区世纪大道", "", "上海市", "浦东新区", true},
		{"empty_text", "", "北京市", "", "", false},
		{"unknown_text", "火星基地一号", "", "", "", false},
	}
	for _, tc := range cases {
		got, ok := MatchAdminDistrictByText(tc.text, tc.cityHint)
		if ok != tc.wantOK {
			t.Fatalf("%s: got ok=%v want %v (%+v)", tc.name, ok, tc.wantOK, got)
		}
		if ok && (got.City != tc.wantCity || got.District != tc.wantDist) {
			t.Fatalf("%s: got %s/%s want %s/%s", tc.name, got.City, got.District, tc.wantCity, tc.wantDist)
		}
	}
}
