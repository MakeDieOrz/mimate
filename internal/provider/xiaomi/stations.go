package xiaomi

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/mimate/mimate/internal/geo"
	"github.com/mimate/mimate/internal/provider"
)

type rawStationPrice struct {
	FeeTime        string  `json:"feeTime"`
	ElectricityFee float64 `json:"electricityFee"`
	ServiceFee     float64 `json:"serviceFee"`
}

// SearchNearbyStations queries Xiaomi's public charging station map around the given WGS-84 coordinates.
// Pure cloud map read; never wakes the vehicle.
func (c *Client) SearchNearbyStations(ctx context.Context, sess provider.ServiceSession, vid string, wgs84Lat, wgs84Lon float64, keyword string) ([]provider.ChargingStationSummary, error) {
	if vid == "" {
		return nil, ErrInvalidInput
	}
	if wgs84Lat < -90 || wgs84Lat > 90 || wgs84Lon < -180 || wgs84Lon > 180 {
		return nil, ErrInvalidInput
	}
	gLat, gLon := geo.WGS84ToGCJ02(wgs84Lat, wgs84Lon)
	loc := map[string]string{
		"lat": strconv.FormatFloat(gLat, 'f', 6, 64),
		"lng": strconv.FormatFloat(gLon, 'f', 6, 64),
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["vid"] = vid
	body["searchType"] = 1
	body["keyword"] = strings.TrimSpace(keyword)
	body["targetLocation"] = loc
	body["filterOptionList"] = []string{}
	body["userLocation"] = nil
	body["filterType"] = 1
	body["pageNum"] = 1
	body["pageSize"] = 25

	var env struct {
		Code int `json:"code"`
		Data struct {
			StationList []struct {
				StationID     string      `json:"stationId"`
				StationName   string      `json:"stationName"`
				Address       string      `json:"address"`
				Longitude     interface{} `json:"longitude"`
				Latitude      interface{} `json:"latitude"`
				BusineHours   string      `json:"busineHours"`
				Distance      int         `json:"distance"`
				Brand         string      `json:"brand"`
				SuperFree     int         `json:"superFree"`
				SuperTotal    int         `json:"superTotal"`
				SuperMaxPower float64     `json:"superMaxPower"`
				FastFree      int         `json:"fastFree"`
				FastTotal     int         `json:"fastTotal"`
				FastMaxPower  float64     `json:"fastMaxPower"`
				SlowFree      int         `json:"slowFree"`
				SlowTotal     int         `json:"slowTotal"`
				SlowMaxPower  float64     `json:"slowMaxPower"`
				PriceInfo     struct {
					TotalFee interface{} `json:"totalFee"`
				} `json:"priceInfo"`
			} `json:"stationList"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointStationSearch, sess, body, &env); err != nil {
		return nil, err
	}
	if err := checkMobileOK(EndpointStationSearch, env.Code); err != nil {
		return nil, err
	}

	out := make([]provider.ChargingStationSummary, 0, len(env.Data.StationList))
	for _, s := range env.Data.StationList {
		if strings.TrimSpace(s.StationID) == "" {
			continue
		}
		rawLat := toFloat64(s.Latitude)
		rawLon := toFloat64(s.Longitude)
		wLat, wLon := geo.GCJ02ToWGS84(rawLat, rawLon)
		if rawLat == 0 && rawLon == 0 {
			wLat, wLon = wgs84Lat, wgs84Lon
		}
		isSuper := s.SuperTotal > 0 || s.SuperMaxPower >= 180 || strings.Contains(s.StationName, "超充")
		out = append(out, provider.ChargingStationSummary{
			StationID:      strings.TrimSpace(s.StationID),
			StationName:    strings.TrimSpace(s.StationName),
			Address:        strings.TrimSpace(s.Address),
			Operator:       strings.TrimSpace(s.Brand),
			WGS84Lat:       wLat,
			WGS84Lon:       wLon,
			DistanceM:      s.Distance,
			BusinessHours:  strings.TrimSpace(s.BusineHours),
			SuperTotal:     s.SuperTotal,
			SuperFree:      s.SuperFree,
			SuperMaxPower:  s.SuperMaxPower,
			FastTotal:      s.FastTotal,
			FastFree:       s.FastFree,
			FastMaxPower:   s.FastMaxPower,
			SlowTotal:      s.SlowTotal,
			SlowFree:       s.SlowFree,
			SlowMaxPower:   s.SlowMaxPower,
			TotalFee:       toFloat64(s.PriceInfo.TotalFee),
			IsSupercharger: isSuper,
		})
	}
	return out, nil
}

// GetStationDetail queries full charging station metadata and normalized TOU tariff periods.
func (c *Client) GetStationDetail(ctx context.Context, sess provider.ServiceSession, stationID string) (provider.ChargingStationDetail, error) {
	sid := strings.TrimSpace(stationID)
	if sid == "" {
		return provider.ChargingStationDetail{}, ErrInvalidInput
	}
	body := ProfileFor(sess.DeviceProfile).BodyMap()
	body["stationId"] = sid

	var env struct {
		Code int `json:"code"`
		Data struct {
			StationInfo struct {
				StationID                 string            `json:"stationId"`
				OperatorName              string            `json:"operatorName"`
				StationName               string            `json:"stationName"`
				Address                   string            `json:"address"`
				StationLng                float64           `json:"stationLng"`
				StationLat                float64           `json:"stationLat"`
				SiteGuide                 string            `json:"siteGuide"`
				ParkFee                   string            `json:"parkFee"`
				BusineHours               string            `json:"busineHours"`
				PlugAndCharge             string            `json:"plugAndCharge"`
				SuperEquipmentNum         int               `json:"superEquipmentNum"`
				FastEquipmentNum          int               `json:"fastEquipmentNum"`
				SlowEquipmentNum          int               `json:"slowEquipmentNum"`
				PriceChargingInfo         []rawStationPrice `json:"priceChargingInfo"`
				DiscountPriceChargingInfo []rawStationPrice `json:"discountPriceChargingInfo"`
			} `json:"stationInfo"`
		} `json:"data"`
	}
	if err := c.postMobile(ctx, EndpointStationDetail, sess, body, &env); err != nil {
		return provider.ChargingStationDetail{}, err
	}
	if err := checkMobileOK(EndpointStationDetail, env.Code); err != nil {
		return provider.ChargingStationDetail{}, err
	}
	info := env.Data.StationInfo
	if strings.TrimSpace(info.StationID) == "" && strings.TrimSpace(info.StationName) == "" {
		return provider.ChargingStationDetail{}, fmt.Errorf("%w: empty stationInfo for %s", ErrInvalidResponse, sid)
	}
	wLat, wLon := info.StationLat, info.StationLng
	if info.StationLat != 0 || info.StationLng != 0 {
		wLat, wLon = geo.GCJ02ToWGS84(info.StationLat, info.StationLng)
	}
	rawPrices := info.PriceChargingInfo
	if len(rawPrices) == 0 {
		rawPrices = info.DiscountPriceChargingInfo
	}
	isSuper := info.SuperEquipmentNum > 0 || strings.Contains(info.StationName, "超充")
	return provider.ChargingStationDetail{
		StationID:      firstNonEmpty(info.StationID, sid),
		StationName:    strings.TrimSpace(info.StationName),
		Operator:       strings.TrimSpace(info.OperatorName),
		Address:        strings.TrimSpace(info.Address),
		WGS84Lat:       wLat,
		WGS84Lon:       wLon,
		BusinessHours:  strings.TrimSpace(info.BusineHours),
		ParkFee:        strings.TrimSpace(info.ParkFee),
		SiteGuide:      strings.TrimSpace(info.SiteGuide),
		PlugAndCharge:  strings.TrimSpace(info.PlugAndCharge),
		SuperCount:     info.SuperEquipmentNum,
		FastCount:      info.FastEquipmentNum,
		SlowCount:      info.SlowEquipmentNum,
		IsSupercharger: isSuper,
		PricePeriods:   NormalizeStationPricePeriods(rawPrices),
	}, nil
}

type minuteSpan struct {
	start int
	end   int
	elec  float64
	svc   float64
	len   int
}

func parseFeeTimeSpans(feeTime string, elec, svc float64) []minuteSpan {
	parts := strings.Split(strings.TrimSpace(feeTime), "-")
	if len(parts) != 2 {
		return nil
	}
	sMin, ok1 := parseHHMMMinute(parts[0], false)
	eMin, ok2 := parseHHMMMinute(parts[1], true)
	if !ok1 || !ok2 {
		return nil
	}
	if sMin == eMin {
		return []minuteSpan{{start: 0, end: 1440, elec: elec, svc: svc, len: 1440}}
	}
	if sMin < eMin {
		return []minuteSpan{{start: sMin, end: eMin, elec: elec, svc: svc, len: eMin - sMin}}
	}
	// Overnight wrap: [start, 24:00) and [00:00, end)
	total := (1440 - sMin) + eMin
	out := make([]minuteSpan, 0, 2)
	if sMin < 1440 {
		out = append(out, minuteSpan{start: sMin, end: 1440, elec: elec, svc: svc, len: total})
	}
	if eMin > 0 {
		out = append(out, minuteSpan{start: 0, end: eMin, elec: elec, svc: svc, len: total})
	}
	return out
}

func parseHHMMMinute(raw string, isEnd bool) (int, bool) {
	p := strings.Split(strings.TrimSpace(raw), ":")
	if len(p) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(p[0])
	m, err2 := strconv.Atoi(p[1])
	if err1 != nil || err2 != nil || m < 0 || m > 59 {
		return 0, false
	}
	if h == 24 && m == 0 && isEnd {
		return 1440, true
	}
	if h < 0 || h > 23 {
		return 0, false
	}
	return h*60 + m, true
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func formatMinuteHHMM(m int) string {
	if m >= 1440 {
		return "24:00"
	}
	if m < 0 {
		m = 0
	}
	return fmt.Sprintf("%02d:%02d", m/60, m%60)
}

func toFloat64(v interface{}) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	default:
		return 0
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// NormalizeStationPricePeriods resolves overlapping Xiaomi priceChargingInfo windows
// (more specific shorter windows override broader enclosing windows), merges adjacent
// identical rates, and assigns 谷 / 平 / 峰 / 尖 labels from sorted price tiers.
func NormalizeStationPricePeriods(raw []rawStationPrice) []provider.StationPricePeriod {
	var spans []minuteSpan
	for _, p := range raw {
		e := round4(p.ElectricityFee)
		s := round4(p.ServiceFee)
		if e < 0 || s < 0 {
			continue
		}
		spans = append(spans, parseFeeTimeSpans(p.FeeTime, e, s)...)
	}
	if len(spans) == 0 {
		return nil
	}
	// Paint broadest windows first so narrower, more specific windows override them.
	sort.SliceStable(spans, func(i, j int) bool {
		return spans[i].len > spans[j].len
	})
	type cell struct {
		set  bool
		elec float64
		svc  float64
	}
	var day [1440]cell
	for _, sp := range spans {
		for m := sp.start; m < sp.end && m < 1440; m++ {
			day[m] = cell{set: true, elec: sp.elec, svc: sp.svc}
		}
	}

	var merged []provider.StationPricePeriod
	priceSet := make(map[float64]bool)
	for m := 0; m < 1440; {
		if !day[m].set {
			m++
			continue
		}
		cur := day[m]
		end := m + 1
		for end < 1440 && day[end].set && day[end].elec == cur.elec && day[end].svc == cur.svc {
			end++
		}
		tot := round4(cur.elec + cur.svc)
		priceSet[tot] = true
		merged = append(merged, provider.StationPricePeriod{
			StartMinute: m,
			EndMinute:   end,
			StartTime:   formatMinuteHHMM(m),
			EndTime:     formatMinuteHHMM(end),
			ElecFee:     cur.elec,
			ServiceFee:  cur.svc,
			TotalPrice:  tot,
		})
		m = end
	}
	if len(merged) == 0 {
		return nil
	}

	tiers := make([]float64, 0, len(priceSet))
	for p := range priceSet {
		tiers = append(tiers, p)
	}
	sort.Float64s(tiers)

	labelFor := func(price float64) string {
		if len(tiers) <= 1 {
			return "平"
		}
		idx := 0
		for i, t := range tiers {
			if t == price {
				idx = i
				break
			}
		}
		switch len(tiers) {
		case 2:
			if idx == 0 {
				return "谷"
			}
			return "峰"
		case 3:
			return []string{"谷", "平", "峰"}[idx]
		default:
			switch idx {
			case 0:
				return "谷"
			case len(tiers) - 1:
				return "尖"
			case len(tiers) - 2:
				return "峰"
			default:
				return "平"
			}
		}
	}
	for i := range merged {
		merged[i].Label = labelFor(merged[i].TotalPrice)
	}
	return merged
}
