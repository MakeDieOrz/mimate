package geo

import (
	"math"
	"strings"
)

// AdminDistrict represents a China county/district-level administrative division
// with official 6-digit GB/T 2260 adcode and approximate WGS-84 centroid.
type AdminDistrict struct {
	Adcode   string  `json:"adcode"`
	Province string  `json:"province"`
	City     string  `json:"city"`
	District string  `json:"district"`
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
}

const (
	maxDistrictDistanceCityHintMeters = 65_000.0
	maxDistrictDistanceGlobalMeters   = 45_000.0
)

// AdminDistrictCount returns the number of embedded offline district centroids.
func AdminDistrictCount() int {
	return len(cnAdminDistricts)
}

// MatchAdminDistrict resolves a China district/county offline from WGS-84 coordinates.
// When cityHint is non-empty, it prefers districts in that city within 65 km; otherwise
// it falls back to the nearest district within 45 km inside China.
func MatchAdminDistrict(lat, lon float64, cityHint string) (AdminDistrict, bool) {
	if (lat == 0 && lon == 0) || OutOfChina(lat, lon) {
		return AdminDistrict{}, false
	}
	hint := strings.TrimSpace(cityHint)
	hintBase := trimDivisionSuffix(hint)

	if hint != "" {
		bestIdx := -1
		bestDist := math.Inf(1)
		for i, d := range cnAdminDistricts {
			cBase := trimDivisionSuffix(d.City)
			if d.City != hint && (hintBase == "" || cBase != hintBase) {
				continue
			}
			dist := HaversineMeters(lat, lon, d.Lat, d.Lon)
			if dist < bestDist {
				bestDist = dist
				bestIdx = i
			}
		}
		if bestIdx >= 0 && bestDist <= maxDistrictDistanceCityHintMeters {
			return cnAdminDistricts[bestIdx], true
		}
	}

	bestIdx := -1
	bestDist := math.Inf(1)
	for i, d := range cnAdminDistricts {
		dist := HaversineMeters(lat, lon, d.Lat, d.Lon)
		if dist < bestDist {
			bestDist = dist
			bestIdx = i
		}
	}
	if bestIdx >= 0 && bestDist <= maxDistrictDistanceGlobalMeters {
		return cnAdminDistricts[bestIdx], true
	}
	return AdminDistrict{}, false
}

// MatchAdminDistrictByText resolves a China district/county offline from address text.
// It prefers a match scoped to cityHint, then a city+district pair found in addressText,
// and finally an unambiguous single district name when cityHint is empty.
func MatchAdminDistrictByText(addressText, cityHint string) (AdminDistrict, bool) {
	text := strings.TrimSpace(addressText)
	if text == "" {
		return AdminDistrict{}, false
	}
	hint := strings.TrimSpace(cityHint)
	hintBase := trimDivisionSuffix(hint)

	// Pass 1: city-scoped match (prefer longest district name).
	if hint != "" {
		bestIdx := -1
		bestLen := 0
		for i, d := range cnAdminDistricts {
			cBase := trimDivisionSuffix(d.City)
			if d.City != hint && (hintBase == "" || cBase != hintBase) {
				continue
			}
			if strings.Contains(text, d.District) && len(d.District) > bestLen {
				bestIdx = i
				bestLen = len(d.District)
			}
		}
		if bestIdx >= 0 {
			return cnAdminDistricts[bestIdx], true
		}
	}

	// Pass 2: text contains both city base name and district name (prefer longest district name).
	bestIdx := -1
	bestLen := 0
	for i, d := range cnAdminDistricts {
		cBase := trimDivisionSuffix(d.City)
		if cBase == "" {
			continue
		}
		if strings.Contains(text, cBase) && strings.Contains(text, d.District) && len(d.District) > bestLen {
			bestIdx = i
			bestLen = len(d.District)
		}
	}
	if bestIdx >= 0 {
		return cnAdminDistricts[bestIdx], true
	}

	// Pass 3: unambiguous unique district match when cityHint is empty.
	if hint == "" {
		matchIdx := -1
		matchCity := ""
		ambiguous := false
		for i, d := range cnAdminDistricts {
			if !strings.Contains(text, d.District) {
				continue
			}
			if matchIdx == -1 {
				matchIdx = i
				matchCity = d.City
				continue
			}
			if d.City != matchCity {
				ambiguous = true
				break
			}
			if len(d.District) > len(cnAdminDistricts[matchIdx].District) {
				matchIdx = i
			}
		}
		if matchIdx >= 0 && !ambiguous {
			return cnAdminDistricts[matchIdx], true
		}
	}
	return AdminDistrict{}, false
}

// cnAdminDistricts embeds approximate WGS-84 centroids for all districts of the
// four municipalities plus major provincial capitals and Tier-1/New-Tier-1/Tier-2 cities.
var cnAdminDistricts = []AdminDistrict{
	// 北京市 (16)
	{Adcode: "110101", Province: "北京市", City: "北京市", District: "东城区", Lat: 39.9284, Lon: 116.4164},
	{Adcode: "110102", Province: "北京市", City: "北京市", District: "西城区", Lat: 39.9123, Lon: 116.3659},
	{Adcode: "110105", Province: "北京市", City: "北京市", District: "朝阳区", Lat: 39.9215, Lon: 116.4864},
	{Adcode: "110106", Province: "北京市", City: "北京市", District: "丰台区", Lat: 39.8585, Lon: 116.2863},
	{Adcode: "110107", Province: "北京市", City: "北京市", District: "石景山区", Lat: 39.9056, Lon: 116.2229},
	{Adcode: "110108", Province: "北京市", City: "北京市", District: "海淀区", Lat: 39.9593, Lon: 116.2981},
	{Adcode: "110109", Province: "北京市", City: "北京市", District: "门头沟区", Lat: 39.9404, Lon: 116.1014},
	{Adcode: "110111", Province: "北京市", City: "北京市", District: "房山区", Lat: 39.7479, Lon: 116.1433},
	{Adcode: "110112", Province: "北京市", City: "北京市", District: "通州区", Lat: 39.9097, Lon: 116.6564},
	{Adcode: "110113", Province: "北京市", City: "北京市", District: "顺义区", Lat: 40.1302, Lon: 116.6542},
	{Adcode: "110114", Province: "北京市", City: "北京市", District: "昌平区", Lat: 40.2207, Lon: 116.2312},
	{Adcode: "110115", Province: "北京市", City: "北京市", District: "大兴区", Lat: 39.7269, Lon: 116.3414},
	{Adcode: "110116", Province: "北京市", City: "北京市", District: "怀柔区", Lat: 40.3160, Lon: 116.6319},
	{Adcode: "110117", Province: "北京市", City: "北京市", District: "平谷区", Lat: 40.1405, Lon: 117.1213},
	{Adcode: "110118", Province: "北京市", City: "北京市", District: "密云区", Lat: 40.3762, Lon: 116.8434},
	{Adcode: "110119", Province: "北京市", City: "北京市", District: "延庆区", Lat: 40.4567, Lon: 115.9749},

	// 上海市 (16)
	{Adcode: "310101", Province: "上海市", City: "上海市", District: "黄浦区", Lat: 31.2317, Lon: 121.4844},
	{Adcode: "310104", Province: "上海市", City: "上海市", District: "徐汇区", Lat: 31.1885, Lon: 121.4365},
	{Adcode: "310105", Province: "上海市", City: "上海市", District: "长宁区", Lat: 31.2204, Lon: 121.4246},
	{Adcode: "310106", Province: "上海市", City: "上海市", District: "静安区", Lat: 31.2288, Lon: 121.4480},
	{Adcode: "310107", Province: "上海市", City: "上海市", District: "普陀区", Lat: 31.2495, Lon: 121.3970},
	{Adcode: "310109", Province: "上海市", City: "上海市", District: "虹口区", Lat: 31.2646, Lon: 121.5051},
	{Adcode: "310110", Province: "上海市", City: "上海市", District: "杨浦区", Lat: 31.2596, Lon: 121.5260},
	{Adcode: "310112", Province: "上海市", City: "上海市", District: "闵行区", Lat: 31.1128, Lon: 121.3817},
	{Adcode: "310113", Province: "上海市", City: "上海市", District: "宝山区", Lat: 31.4045, Lon: 121.4896},
	{Adcode: "310114", Province: "上海市", City: "上海市", District: "嘉定区", Lat: 31.3747, Lon: 121.2655},
	{Adcode: "310115", Province: "上海市", City: "上海市", District: "浦东新区", Lat: 31.2215, Lon: 121.5444},
	{Adcode: "310116", Province: "上海市", City: "上海市", District: "金山区", Lat: 30.7417, Lon: 121.3416},
	{Adcode: "310117", Province: "上海市", City: "上海市", District: "松江区", Lat: 31.0322, Lon: 121.2278},
	{Adcode: "310118", Province: "上海市", City: "上海市", District: "青浦区", Lat: 31.1498, Lon: 121.1242},
	{Adcode: "310120", Province: "上海市", City: "上海市", District: "奉贤区", Lat: 30.9179, Lon: 121.4741},
	{Adcode: "310151", Province: "上海市", City: "上海市", District: "崇明区", Lat: 31.6229, Lon: 121.3975},

	// 天津市 (16)
	{Adcode: "120101", Province: "天津市", City: "天津市", District: "和平区", Lat: 39.1172, Lon: 117.2147},
	{Adcode: "120102", Province: "天津市", City: "天津市", District: "河东区", Lat: 39.1221, Lon: 117.2516},
	{Adcode: "120103", Province: "天津市", City: "天津市", District: "河西区", Lat: 39.1096, Lon: 117.2233},
	{Adcode: "120104", Province: "天津市", City: "天津市", District: "南开区", Lat: 39.1382, Lon: 117.1507},
	{Adcode: "120105", Province: "天津市", City: "天津市", District: "河北区", Lat: 39.1479, Lon: 117.1969},
	{Adcode: "120106", Province: "天津市", City: "天津市", District: "红桥区", Lat: 39.1673, Lon: 117.1515},
	{Adcode: "120110", Province: "天津市", City: "天津市", District: "东丽区", Lat: 39.0866, Lon: 117.3140},
	{Adcode: "120111", Province: "天津市", City: "天津市", District: "西青区", Lat: 39.1411, Lon: 117.0093},
	{Adcode: "120112", Province: "天津市", City: "天津市", District: "津南区", Lat: 38.9914, Lon: 117.3853},
	{Adcode: "120113", Province: "天津市", City: "天津市", District: "北辰区", Lat: 39.2248, Lon: 117.1355},
	{Adcode: "120114", Province: "天津市", City: "天津市", District: "武清区", Lat: 39.3842, Lon: 117.0444},
	{Adcode: "120115", Province: "天津市", City: "天津市", District: "宝坻区", Lat: 39.7176, Lon: 117.3103},
	{Adcode: "120116", Province: "天津市", City: "天津市", District: "滨海新区", Lat: 39.0033, Lon: 117.7109},
	{Adcode: "120117", Province: "天津市", City: "天津市", District: "宁河区", Lat: 39.3301, Lon: 117.8255},
	{Adcode: "120118", Province: "天津市", City: "天津市", District: "静海区", Lat: 38.9475, Lon: 116.9744},
	{Adcode: "120119", Province: "天津市", City: "天津市", District: "蓟州区", Lat: 40.0458, Lon: 117.4080},

	// 重庆市 (26 main districts)
	{Adcode: "500101", Province: "重庆市", City: "重庆市", District: "万州区", Lat: 30.8078, Lon: 108.4087},
	{Adcode: "500102", Province: "重庆市", City: "重庆市", District: "涪陵区", Lat: 29.7030, Lon: 107.3901},
	{Adcode: "500103", Province: "重庆市", City: "重庆市", District: "渝中区", Lat: 29.5529, Lon: 106.5690},
	{Adcode: "500104", Province: "重庆市", City: "重庆市", District: "大渡口区", Lat: 29.4846, Lon: 106.4823},
	{Adcode: "500105", Province: "重庆市", City: "重庆市", District: "江北区", Lat: 29.6066, Lon: 106.5743},
	{Adcode: "500106", Province: "重庆市", City: "重庆市", District: "沙坪坝区", Lat: 29.5411, Lon: 106.4575},
	{Adcode: "500107", Province: "重庆市", City: "重庆市", District: "九龙坡区", Lat: 29.5023, Lon: 106.5111},
	{Adcode: "500108", Province: "重庆市", City: "重庆市", District: "南岸区", Lat: 29.5005, Lon: 106.6444},
	{Adcode: "500109", Province: "重庆市", City: "重庆市", District: "北碚区", Lat: 29.8051, Lon: 106.3961},
	{Adcode: "500110", Province: "重庆市", City: "重庆市", District: "綦江区", Lat: 29.0281, Lon: 106.6514},
	{Adcode: "500111", Province: "重庆市", City: "重庆市", District: "大足区", Lat: 29.7070, Lon: 105.7217},
	{Adcode: "500112", Province: "重庆市", City: "重庆市", District: "渝北区", Lat: 29.7182, Lon: 106.6311},
	{Adcode: "500113", Province: "重庆市", City: "重庆市", District: "巴南区", Lat: 29.4024, Lon: 106.5403},
	{Adcode: "500114", Province: "重庆市", City: "重庆市", District: "黔江区", Lat: 29.5335, Lon: 108.7707},
	{Adcode: "500115", Province: "重庆市", City: "重庆市", District: "长寿区", Lat: 29.8576, Lon: 107.0816},
	{Adcode: "500116", Province: "重庆市", City: "重庆市", District: "江津区", Lat: 29.2901, Lon: 106.2593},
	{Adcode: "500117", Province: "重庆市", City: "重庆市", District: "合川区", Lat: 29.9721, Lon: 106.2761},
	{Adcode: "500118", Province: "重庆市", City: "重庆市", District: "永川区", Lat: 29.3563, Lon: 105.9271},
	{Adcode: "500119", Province: "重庆市", City: "重庆市", District: "南川区", Lat: 29.1579, Lon: 107.0993},
	{Adcode: "500120", Province: "重庆市", City: "重庆市", District: "璧山区", Lat: 29.5920, Lon: 106.2273},
	{Adcode: "500151", Province: "重庆市", City: "重庆市", District: "铜梁区", Lat: 29.8448, Lon: 106.0564},
	{Adcode: "500152", Province: "重庆市", City: "重庆市", District: "潼南区", Lat: 30.1910, Lon: 105.8401},
	{Adcode: "500153", Province: "重庆市", City: "重庆市", District: "荣昌区", Lat: 29.4050, Lon: 105.5946},
	{Adcode: "500154", Province: "重庆市", City: "重庆市", District: "开州区", Lat: 31.1609, Lon: 108.3931},
	{Adcode: "500155", Province: "重庆市", City: "重庆市", District: "梁平区", Lat: 30.6542, Lon: 107.7696},
	{Adcode: "500156", Province: "重庆市", City: "重庆市", District: "武隆区", Lat: 29.3256, Lon: 107.7600},

	// 广州市 (11)
	{Adcode: "440103", Province: "广东省", City: "广州市", District: "荔湾区", Lat: 23.1258, Lon: 113.2442},
	{Adcode: "440104", Province: "广东省", City: "广州市", District: "越秀区", Lat: 23.1290, Lon: 113.2668},
	{Adcode: "440105", Province: "广东省", City: "广州市", District: "海珠区", Lat: 23.0838, Lon: 113.3174},
	{Adcode: "440106", Province: "广东省", City: "广州市", District: "天河区", Lat: 23.1246, Lon: 113.3612},
	{Adcode: "440111", Province: "广东省", City: "广州市", District: "白云区", Lat: 23.1579, Lon: 113.2732},
	{Adcode: "440112", Province: "广东省", City: "广州市", District: "黄埔区", Lat: 23.1819, Lon: 113.4807},
	{Adcode: "440113", Province: "广东省", City: "广州市", District: "番禺区", Lat: 22.9376, Lon: 113.3842},
	{Adcode: "440114", Province: "广东省", City: "广州市", District: "花都区", Lat: 23.4041, Lon: 113.2202},
	{Adcode: "440115", Province: "广东省", City: "广州市", District: "南沙区", Lat: 22.8017, Lon: 113.5250},
	{Adcode: "440117", Province: "广东省", City: "广州市", District: "从化区", Lat: 23.5489, Lon: 113.5866},
	{Adcode: "440118", Province: "广东省", City: "广州市", District: "增城区", Lat: 23.2614, Lon: 113.8109},

	// 深圳市 (9)
	{Adcode: "440303", Province: "广东省", City: "深圳市", District: "罗湖区", Lat: 22.5484, Lon: 114.1317},
	{Adcode: "440304", Province: "广东省", City: "深圳市", District: "福田区", Lat: 22.5229, Lon: 114.0557},
	{Adcode: "440305", Province: "广东省", City: "深圳市", District: "南山区", Lat: 22.5333, Lon: 113.9304},
	{Adcode: "440306", Province: "广东省", City: "深圳市", District: "宝安区", Lat: 22.5551, Lon: 113.8831},
	{Adcode: "440307", Province: "广东省", City: "深圳市", District: "龙岗区", Lat: 22.7199, Lon: 114.2469},
	{Adcode: "440308", Province: "广东省", City: "深圳市", District: "盐田区", Lat: 22.5570, Lon: 114.2368},
	{Adcode: "440309", Province: "广东省", City: "深圳市", District: "龙华区", Lat: 22.6967, Lon: 114.0443},
	{Adcode: "440310", Province: "广东省", City: "深圳市", District: "坪山区", Lat: 22.6911, Lon: 114.3463},
	{Adcode: "440311", Province: "广东省", City: "深圳市", District: "光明区", Lat: 22.7484, Lon: 113.9359},

	// 珠海 / 佛山 / 东莞 / 中山 / 惠州
	{Adcode: "440402", Province: "广东省", City: "珠海市", District: "香洲区", Lat: 22.2662, Lon: 113.5439},
	{Adcode: "440403", Province: "广东省", City: "珠海市", District: "斗门区", Lat: 22.2097, Lon: 113.2964},
	{Adcode: "440404", Province: "广东省", City: "珠海市", District: "金湾区", Lat: 22.1465, Lon: 113.3638},
	{Adcode: "440604", Province: "广东省", City: "佛山市", District: "禅城区", Lat: 23.0095, Lon: 113.1227},
	{Adcode: "440605", Province: "广东省", City: "佛山市", District: "南海区", Lat: 23.0288, Lon: 113.1429},
	{Adcode: "440606", Province: "广东省", City: "佛山市", District: "顺德区", Lat: 22.8051, Lon: 113.2932},
	{Adcode: "440607", Province: "广东省", City: "佛山市", District: "三水区", Lat: 23.1558, Lon: 112.8970},
	{Adcode: "440608", Province: "广东省", City: "佛山市", District: "高明区", Lat: 22.8998, Lon: 112.8926},
	{Adcode: "441302", Province: "广东省", City: "惠州市", District: "惠城区", Lat: 23.0846, Lon: 114.3826},
	{Adcode: "441303", Province: "广东省", City: "惠州市", District: "惠阳区", Lat: 22.7897, Lon: 114.4563},
	{Adcode: "441900", Province: "广东省", City: "东莞市", District: "南城街道", Lat: 23.0207, Lon: 113.7518},
	{Adcode: "442000", Province: "广东省", City: "中山市", District: "石岐街道", Lat: 22.5211, Lon: 113.3824},

	// 杭州市 (10)
	{Adcode: "330102", Province: "浙江省", City: "杭州市", District: "上城区", Lat: 30.2424, Lon: 120.1695},
	{Adcode: "330105", Province: "浙江省", City: "杭州市", District: "拱墅区", Lat: 30.3193, Lon: 120.1419},
	{Adcode: "330106", Province: "浙江省", City: "杭州市", District: "西湖区", Lat: 30.2596, Lon: 120.1302},
	{Adcode: "330108", Province: "浙江省", City: "杭州市", District: "滨江区", Lat: 30.2084, Lon: 120.2119},
	{Adcode: "330109", Province: "浙江省", City: "杭州市", District: "萧山区", Lat: 30.1835, Lon: 120.2645},
	{Adcode: "330110", Province: "浙江省", City: "杭州市", District: "余杭区", Lat: 30.2741, Lon: 119.9999},
	{Adcode: "330111", Province: "浙江省", City: "杭州市", District: "富阳区", Lat: 30.0487, Lon: 119.9605},
	{Adcode: "330112", Province: "浙江省", City: "杭州市", District: "临安区", Lat: 30.2339, Lon: 119.7247},
	{Adcode: "330113", Province: "浙江省", City: "杭州市", District: "临平区", Lat: 30.4188, Lon: 120.2999},
	{Adcode: "330114", Province: "浙江省", City: "杭州市", District: "钱塘区", Lat: 30.3119, Lon: 120.4878},

	// 宁波 / 温州 / 嘉兴
	{Adcode: "330203", Province: "浙江省", City: "宁波市", District: "海曙区", Lat: 29.8599, Lon: 121.5511},
	{Adcode: "330205", Province: "浙江省", City: "宁波市", District: "江北区", Lat: 29.8878, Lon: 121.5553},
	{Adcode: "330206", Province: "浙江省", City: "宁波市", District: "北仑区", Lat: 29.8990, Lon: 121.8442},
	{Adcode: "330211", Province: "浙江省", City: "宁波市", District: "镇海区", Lat: 29.9488, Lon: 121.7161},
	{Adcode: "330212", Province: "浙江省", City: "宁波市", District: "鄞州区", Lat: 29.8161, Lon: 121.5476},
	{Adcode: "330302", Province: "浙江省", City: "温州市", District: "鹿城区", Lat: 28.0159, Lon: 120.6552},
	{Adcode: "330303", Province: "浙江省", City: "温州市", District: "龙湾区", Lat: 27.9316, Lon: 120.8118},
	{Adcode: "330304", Province: "浙江省", City: "温州市", District: "瓯海区", Lat: 27.9718, Lon: 120.6143},
	{Adcode: "330402", Province: "浙江省", City: "嘉兴市", District: "南湖区", Lat: 30.7523, Lon: 120.7590},
	{Adcode: "330411", Province: "浙江省", City: "嘉兴市", District: "秀洲区", Lat: 30.7647, Lon: 120.7087},

	// 南京 / 无锡 / 苏州 / 常州 / 南通 / 徐州
	{Adcode: "320102", Province: "江苏省", City: "南京市", District: "玄武区", Lat: 32.0486, Lon: 118.7979},
	{Adcode: "320104", Province: "江苏省", City: "南京市", District: "秦淮区", Lat: 32.0338, Lon: 118.7982},
	{Adcode: "320105", Province: "江苏省", City: "南京市", District: "建邺区", Lat: 32.0040, Lon: 118.7327},
	{Adcode: "320106", Province: "江苏省", City: "南京市", District: "鼓楼区", Lat: 32.0663, Lon: 118.7697},
	{Adcode: "320111", Province: "江苏省", City: "南京市", District: "浦口区", Lat: 32.0584, Lon: 118.6278},
	{Adcode: "320113", Province: "江苏省", City: "南京市", District: "栖霞区", Lat: 32.0962, Lon: 118.9086},
	{Adcode: "320114", Province: "江苏省", City: "南京市", District: "雨花台区", Lat: 31.9921, Lon: 118.7793},
	{Adcode: "320115", Province: "江苏省", City: "南京市", District: "江宁区", Lat: 31.9534, Lon: 118.8400},
	{Adcode: "320116", Province: "江苏省", City: "南京市", District: "六合区", Lat: 32.3406, Lon: 118.8414},
	{Adcode: "320205", Province: "江苏省", City: "无锡市", District: "锡山区", Lat: 31.5887, Lon: 120.3574},
	{Adcode: "320206", Province: "江苏省", City: "无锡市", District: "惠山区", Lat: 31.6810, Lon: 120.2985},
	{Adcode: "320211", Province: "江苏省", City: "无锡市", District: "滨湖区", Lat: 31.5290, Lon: 120.2846},
	{Adcode: "320213", Province: "江苏省", City: "无锡市", District: "梁溪区", Lat: 31.5742, Lon: 120.3037},
	{Adcode: "320214", Province: "江苏省", City: "无锡市", District: "新吴区", Lat: 31.5515, Lon: 120.3524},
	{Adcode: "320302", Province: "江苏省", City: "徐州市", District: "鼓楼区", Lat: 34.2670, Lon: 117.1856},
	{Adcode: "320303", Province: "江苏省", City: "徐州市", District: "云龙区", Lat: 34.2546, Lon: 117.2165},
	{Adcode: "320311", Province: "江苏省", City: "徐州市", District: "泉山区", Lat: 34.2211, Lon: 117.1823},
	{Adcode: "320402", Province: "江苏省", City: "常州市", District: "天宁区", Lat: 31.7753, Lon: 119.9612},
	{Adcode: "320404", Province: "江苏省", City: "常州市", District: "钟楼区", Lat: 31.7812, Lon: 119.9482},
	{Adcode: "320411", Province: "江苏省", City: "常州市", District: "新北区", Lat: 31.8257, Lon: 119.9746},
	{Adcode: "320412", Province: "江苏省", City: "常州市", District: "武进区", Lat: 31.7160, Lon: 119.9424},
	{Adcode: "320505", Province: "江苏省", City: "苏州市", District: "虎丘区", Lat: 31.2983, Lon: 120.5731},
	{Adcode: "320506", Province: "江苏省", City: "苏州市", District: "吴中区", Lat: 31.2633, Lon: 120.6322},
	{Adcode: "320507", Province: "江苏省", City: "苏州市", District: "相城区", Lat: 31.3693, Lon: 120.6424},
	{Adcode: "320508", Province: "江苏省", City: "苏州市", District: "姑苏区", Lat: 31.3100, Lon: 120.6164},
	{Adcode: "320509", Province: "江苏省", City: "苏州市", District: "吴江区", Lat: 31.1387, Lon: 120.6447},
	{Adcode: "320583", Province: "江苏省", City: "苏州市", District: "昆山市", Lat: 31.3856, Lon: 120.9807},
	{Adcode: "320602", Province: "江苏省", City: "南通市", District: "崇川区", Lat: 31.9802, Lon: 120.8574},
	{Adcode: "320612", Province: "江苏省", City: "南通市", District: "通州区", Lat: 32.0650, Lon: 121.0734},

	// 成都市 (12)
	{Adcode: "510104", Province: "四川省", City: "成都市", District: "锦江区", Lat: 30.6561, Lon: 104.0835},
	{Adcode: "510105", Province: "四川省", City: "成都市", District: "青羊区", Lat: 30.6746, Lon: 104.0616},
	{Adcode: "510106", Province: "四川省", City: "成都市", District: "金牛区", Lat: 30.6913, Lon: 104.0522},
	{Adcode: "510107", Province: "四川省", City: "成都市", District: "武侯区", Lat: 30.6420, Lon: 104.0430},
	{Adcode: "510108", Province: "四川省", City: "成都市", District: "成华区", Lat: 30.6600, Lon: 104.1019},
	{Adcode: "510112", Province: "四川省", City: "成都市", District: "龙泉驿区", Lat: 30.5565, Lon: 104.2746},
	{Adcode: "510113", Province: "四川省", City: "成都市", District: "青白江区", Lat: 30.8788, Lon: 104.2509},
	{Adcode: "510114", Province: "四川省", City: "成都市", District: "新都区", Lat: 30.8235, Lon: 104.1587},
	{Adcode: "510115", Province: "四川省", City: "成都市", District: "温江区", Lat: 30.6822, Lon: 103.8569},
	{Adcode: "510116", Province: "四川省", City: "成都市", District: "双流区", Lat: 30.5744, Lon: 103.9237},
	{Adcode: "510117", Province: "四川省", City: "成都市", District: "郫都区", Lat: 30.8105, Lon: 103.8878},
	{Adcode: "510118", Province: "四川省", City: "成都市", District: "新津区", Lat: 30.4099, Lon: 103.8114},

	// 武汉市 (13)
	{Adcode: "420102", Province: "湖北省", City: "武汉市", District: "江岸区", Lat: 30.6001, Lon: 114.3094},
	{Adcode: "420103", Province: "湖北省", City: "武汉市", District: "江汉区", Lat: 30.6010, Lon: 114.2709},
	{Adcode: "420104", Province: "湖北省", City: "武汉市", District: "硚口区", Lat: 30.5718, Lon: 114.2156},
	{Adcode: "420105", Province: "湖北省", City: "武汉市", District: "汉阳区", Lat: 30.5493, Lon: 114.2186},
	{Adcode: "420106", Province: "湖北省", City: "武汉市", District: "武昌区", Lat: 30.5535, Lon: 114.3160},
	{Adcode: "420107", Province: "湖北省", City: "武汉市", District: "青山区", Lat: 30.6342, Lon: 114.3911},
	{Adcode: "420111", Province: "湖北省", City: "武汉市", District: "洪山区", Lat: 30.5004, Lon: 114.3438},
	{Adcode: "420112", Province: "湖北省", City: "武汉市", District: "东西湖区", Lat: 30.6203, Lon: 114.1371},
	{Adcode: "420113", Province: "湖北省", City: "武汉市", District: "汉南区", Lat: 30.3088, Lon: 114.0846},
	{Adcode: "420114", Province: "湖北省", City: "武汉市", District: "蔡甸区", Lat: 30.5819, Lon: 114.0294},
	{Adcode: "420115", Province: "湖北省", City: "武汉市", District: "江夏区", Lat: 30.3752, Lon: 114.3215},
	{Adcode: "420116", Province: "湖北省", City: "武汉市", District: "黄陂区", Lat: 30.8823, Lon: 114.3755},
	{Adcode: "420117", Province: "湖北省", City: "武汉市", District: "新洲区", Lat: 30.8414, Lon: 114.8013},

	// 西安市 (11)
	{Adcode: "610102", Province: "陕西省", City: "西安市", District: "新城区", Lat: 34.2664, Lon: 108.9609},
	{Adcode: "610103", Province: "陕西省", City: "西安市", District: "碑林区", Lat: 34.2306, Lon: 108.9344},
	{Adcode: "610104", Province: "陕西省", City: "西安市", District: "莲湖区", Lat: 34.2656, Lon: 108.9332},
	{Adcode: "610111", Province: "陕西省", City: "西安市", District: "灞桥区", Lat: 34.2727, Lon: 109.0646},
	{Adcode: "610112", Province: "陕西省", City: "西安市", District: "未央区", Lat: 34.3082, Lon: 108.9469},
	{Adcode: "610113", Province: "陕西省", City: "西安市", District: "雁塔区", Lat: 34.2225, Lon: 108.9486},
	{Adcode: "610114", Province: "陕西省", City: "西安市", District: "阎良区", Lat: 34.6621, Lon: 109.2262},
	{Adcode: "610115", Province: "陕西省", City: "西安市", District: "临潼区", Lat: 34.3667, Lon: 109.2140},
	{Adcode: "610116", Province: "陕西省", City: "西安市", District: "长安区", Lat: 34.1585, Lon: 108.9065},
	{Adcode: "610117", Province: "陕西省", City: "西安市", District: "高陵区", Lat: 34.5348, Lon: 109.0882},
	{Adcode: "610118", Province: "陕西省", City: "西安市", District: "鄠邑区", Lat: 34.1086, Lon: 108.6052},

	// 郑州市 (6)
	{Adcode: "410102", Province: "河南省", City: "郑州市", District: "中原区", Lat: 34.7484, Lon: 113.6130},
	{Adcode: "410103", Province: "河南省", City: "郑州市", District: "二七区", Lat: 34.7244, Lon: 113.6393},
	{Adcode: "410104", Province: "河南省", City: "郑州市", District: "管城回族区", Lat: 34.7538, Lon: 113.6773},
	{Adcode: "410105", Province: "河南省", City: "郑州市", District: "金水区", Lat: 34.7999, Lon: 113.6606},
	{Adcode: "410106", Province: "河南省", City: "郑州市", District: "上街区", Lat: 34.8087, Lon: 113.3089},
	{Adcode: "410108", Province: "河南省", City: "郑州市", District: "惠济区", Lat: 34.8675, Lon: 113.6169},

	// 长沙市 (6)
	{Adcode: "430102", Province: "湖南省", City: "长沙市", District: "芙蓉区", Lat: 28.1844, Lon: 113.0318},
	{Adcode: "430103", Province: "湖南省", City: "长沙市", District: "天心区", Lat: 28.1127, Lon: 112.9899},
	{Adcode: "430104", Province: "湖南省", City: "长沙市", District: "岳麓区", Lat: 28.2345, Lon: 112.9313},
	{Adcode: "430105", Province: "湖南省", City: "长沙市", District: "开福区", Lat: 28.2558, Lon: 112.9862},
	{Adcode: "430111", Province: "湖南省", City: "长沙市", District: "雨花区", Lat: 28.1355, Lon: 113.0357},
	{Adcode: "430112", Province: "湖南省", City: "长沙市", District: "望城区", Lat: 28.3475, Lon: 112.8195},

	// 青岛 / 济南 / 烟台
	{Adcode: "370102", Province: "山东省", City: "济南市", District: "历下区", Lat: 36.6666, Lon: 117.0768},
	{Adcode: "370103", Province: "山东省", City: "济南市", District: "市中区", Lat: 36.6514, Lon: 116.9974},
	{Adcode: "370104", Province: "山东省", City: "济南市", District: "槐荫区", Lat: 36.6516, Lon: 116.9007},
	{Adcode: "370105", Province: "山东省", City: "济南市", District: "天桥区", Lat: 36.6780, Lon: 116.9874},
	{Adcode: "370112", Province: "山东省", City: "济南市", District: "历城区", Lat: 36.6799, Lon: 117.0651},
	{Adcode: "370202", Province: "山东省", City: "青岛市", District: "市南区", Lat: 36.0642, Lon: 120.3877},
	{Adcode: "370203", Province: "山东省", City: "青岛市", District: "市北区", Lat: 36.0874, Lon: 120.3748},
	{Adcode: "370211", Province: "山东省", City: "青岛市", District: "黄岛区", Lat: 35.9600, Lon: 120.1978},
	{Adcode: "370212", Province: "山东省", City: "青岛市", District: "崂山区", Lat: 36.1074, Lon: 120.4692},
	{Adcode: "370213", Province: "山东省", City: "青岛市", District: "李沧区", Lat: 36.1450, Lon: 120.4328},
	{Adcode: "370214", Province: "山东省", City: "青岛市", District: "城阳区", Lat: 36.3073, Lon: 120.3963},
	{Adcode: "370602", Province: "山东省", City: "烟台市", District: "芝罘区", Lat: 37.5363, Lon: 121.4002},
	{Adcode: "370613", Province: "山东省", City: "烟台市", District: "莱山区", Lat: 37.4642, Lon: 121.4451},

	// 厦门 / 福州 / 泉州
	{Adcode: "350102", Province: "福建省", City: "福州市", District: "鼓楼区", Lat: 26.0823, Lon: 119.3039},
	{Adcode: "350103", Province: "福建省", City: "福州市", District: "台江区", Lat: 26.0529, Lon: 119.3142},
	{Adcode: "350104", Province: "福建省", City: "福州市", District: "仓山区", Lat: 26.0468, Lon: 119.2735},
	{Adcode: "350111", Province: "福建省", City: "福州市", District: "晋安区", Lat: 26.0818, Lon: 119.3283},
	{Adcode: "350203", Province: "福建省", City: "厦门市", District: "思明区", Lat: 24.4456, Lon: 118.0823},
	{Adcode: "350205", Province: "福建省", City: "厦门市", District: "海沧区", Lat: 24.4846, Lon: 118.0329},
	{Adcode: "350206", Province: "福建省", City: "厦门市", District: "湖里区", Lat: 24.5130, Lon: 118.1462},
	{Adcode: "350211", Province: "福建省", City: "厦门市", District: "集美区", Lat: 24.5759, Lon: 118.0972},
	{Adcode: "350212", Province: "福建省", City: "厦门市", District: "同安区", Lat: 24.7224, Lon: 118.1519},
	{Adcode: "350213", Province: "福建省", City: "厦门市", District: "翔安区", Lat: 24.6185, Lon: 118.2479},
	{Adcode: "350502", Province: "福建省", City: "泉州市", District: "鲤城区", Lat: 24.9074, Lon: 118.5871},
	{Adcode: "350503", Province: "福建省", City: "泉州市", District: "丰泽区", Lat: 24.8911, Lon: 118.6132},

	// 合肥市 (4)
	{Adcode: "340102", Province: "安徽省", City: "合肥市", District: "瑶海区", Lat: 31.8581, Lon: 117.3095},
	{Adcode: "340103", Province: "安徽省", City: "合肥市", District: "庐阳区", Lat: 31.8787, Lon: 117.2645},
	{Adcode: "340104", Province: "安徽省", City: "合肥市", District: "蜀山区", Lat: 31.8511, Lon: 117.2610},
	{Adcode: "340111", Province: "安徽省", City: "合肥市", District: "包河区", Lat: 31.8299, Lon: 117.3098},

	// 沈阳 / 大连 / 长春 / 哈尔滨
	{Adcode: "210102", Province: "辽宁省", City: "沈阳市", District: "和平区", Lat: 41.7871, Lon: 123.4204},
	{Adcode: "210103", Province: "辽宁省", City: "沈阳市", District: "沈河区", Lat: 41.7966, Lon: 123.4587},
	{Adcode: "210104", Province: "辽宁省", City: "沈阳市", District: "大东区", Lat: 41.8054, Lon: 123.4700},
	{Adcode: "210106", Province: "辽宁省", City: "沈阳市", District: "铁西区", Lat: 41.8035, Lon: 123.3767},
	{Adcode: "210112", Province: "辽宁省", City: "沈阳市", District: "浑南区", Lat: 41.7155, Lon: 123.4494},
	{Adcode: "210202", Province: "辽宁省", City: "大连市", District: "中山区", Lat: 38.9188, Lon: 121.6447},
	{Adcode: "210203", Province: "辽宁省", City: "大连市", District: "西岗区", Lat: 38.9146, Lon: 121.6124},
	{Adcode: "210204", Province: "辽宁省", City: "大连市", District: "沙河口区", Lat: 38.9054, Lon: 121.5802},
	{Adcode: "210211", Province: "辽宁省", City: "大连市", District: "甘井子区", Lat: 38.9532, Lon: 121.5255},
	{Adcode: "220102", Province: "吉林省", City: "长春市", District: "南关区", Lat: 43.8640, Lon: 125.3504},
	{Adcode: "220103", Province: "吉林省", City: "长春市", District: "宽城区", Lat: 43.9436, Lon: 125.3263},
	{Adcode: "220104", Province: "吉林省", City: "长春市", District: "朝阳区", Lat: 43.8838, Lon: 125.2883},
	{Adcode: "220105", Province: "吉林省", City: "长春市", District: "二道区", Lat: 43.8652, Lon: 125.3743},
	{Adcode: "220106", Province: "吉林省", City: "长春市", District: "绿园区", Lat: 43.8809, Lon: 125.2558},
	{Adcode: "230102", Province: "黑龙江省", City: "哈尔滨市", District: "道里区", Lat: 45.7620, Lon: 126.6170},
	{Adcode: "230103", Province: "黑龙江省", City: "哈尔滨市", District: "南岗区", Lat: 45.7599, Lon: 126.6685},
	{Adcode: "230104", Province: "黑龙江省", City: "哈尔滨市", District: "道外区", Lat: 45.7918, Lon: 126.6494},
	{Adcode: "230109", Province: "黑龙江省", City: "哈尔滨市", District: "松北区", Lat: 45.8083, Lon: 126.5628},

	// 河北（石家庄 / 唐山 / 保定 / 廊坊）
	{Adcode: "130102", Province: "河北省", City: "石家庄市", District: "长安区", Lat: 38.0468, Lon: 114.5391},
	{Adcode: "130104", Province: "河北省", City: "石家庄市", District: "桥西区", Lat: 38.0325, Lon: 114.4698},
	{Adcode: "130105", Province: "河北省", City: "石家庄市", District: "新华区", Lat: 38.0510, Lon: 114.4633},
	{Adcode: "130108", Province: "河北省", City: "石家庄市", District: "裕华区", Lat: 38.0061, Lon: 114.5311},
	{Adcode: "130202", Province: "河北省", City: "唐山市", District: "路南区", Lat: 39.6251, Lon: 118.1544},
	{Adcode: "130203", Province: "河北省", City: "唐山市", District: "路北区", Lat: 39.6353, Lon: 118.2008},
	{Adcode: "130602", Province: "河北省", City: "保定市", District: "竞秀区", Lat: 38.8778, Lon: 115.4616},
	{Adcode: "130606", Province: "河北省", City: "保定市", District: "莲池区", Lat: 38.8675, Lon: 115.4896},
	{Adcode: "131002", Province: "河北省", City: "廊坊市", District: "安次区", Lat: 39.5092, Lon: 116.6949},
	{Adcode: "131003", Province: "河北省", City: "廊坊市", District: "广阳区", Lat: 39.5219, Lon: 116.7138},

	// 其余省会与重点旅游城市
	{Adcode: "140105", Province: "山西省", City: "太原市", District: "小店区", Lat: 37.7365, Lon: 112.5657},
	{Adcode: "140106", Province: "山西省", City: "太原市", District: "迎泽区", Lat: 37.8634, Lon: 112.5634},
	{Adcode: "140107", Province: "山西省", City: "太原市", District: "杏花岭区", Lat: 37.8806, Lon: 112.5624},
	{Adcode: "140109", Province: "山西省", City: "太原市", District: "万柏林区", Lat: 37.8592, Lon: 112.5155},
	{Adcode: "150102", Province: "内蒙古自治区", City: "呼和浩特市", District: "新城区", Lat: 40.8588, Lon: 111.6656},
	{Adcode: "150103", Province: "内蒙古自治区", City: "呼和浩特市", District: "回民区", Lat: 40.8075, Lon: 111.6240},
	{Adcode: "150105", Province: "内蒙古自治区", City: "呼和浩特市", District: "赛罕区", Lat: 40.7916, Lon: 111.7022},
	{Adcode: "360102", Province: "江西省", City: "南昌市", District: "东湖区", Lat: 28.6987, Lon: 115.8988},
	{Adcode: "360103", Province: "江西省", City: "南昌市", District: "西湖区", Lat: 28.6614, Lon: 115.8773},
	{Adcode: "360111", Province: "江西省", City: "南昌市", District: "青山湖区", Lat: 28.6817, Lon: 115.9617},
	{Adcode: "360113", Province: "江西省", City: "南昌市", District: "红谷滩区", Lat: 28.6901, Lon: 115.8548},
	{Adcode: "450102", Province: "广西壮族自治区", City: "南宁市", District: "兴宁区", Lat: 22.8535, Lon: 108.3669},
	{Adcode: "450103", Province: "广西壮族自治区", City: "南宁市", District: "青秀区", Lat: 22.7858, Lon: 108.3462},
	{Adcode: "450107", Province: "广西壮族自治区", City: "南宁市", District: "西乡塘区", Lat: 22.8328, Lon: 108.3135},
	{Adcode: "460105", Province: "海南省", City: "海口市", District: "秀英区", Lat: 20.0076, Lon: 110.2935},
	{Adcode: "460106", Province: "海南省", City: "海口市", District: "龙华区", Lat: 20.0319, Lon: 110.3249},
	{Adcode: "460108", Province: "海南省", City: "海口市", District: "美兰区", Lat: 20.0309, Lon: 110.3690},
	{Adcode: "460202", Province: "海南省", City: "三亚市", District: "海棠区", Lat: 18.4021, Lon: 109.7524},
	{Adcode: "460203", Province: "海南省", City: "三亚市", District: "吉阳区", Lat: 18.2820, Lon: 109.5890},
	{Adcode: "460204", Province: "海南省", City: "三亚市", District: "天涯区", Lat: 18.2933, Lon: 109.4527},
	{Adcode: "520102", Province: "贵州省", City: "贵阳市", District: "南明区", Lat: 26.5682, Lon: 106.7145},
	{Adcode: "520103", Province: "贵州省", City: "贵阳市", District: "云岩区", Lat: 26.6041, Lon: 106.7248},
	{Adcode: "520115", Province: "贵州省", City: "贵阳市", District: "观山湖区", Lat: 26.6476, Lon: 106.6258},
	{Adcode: "530102", Province: "云南省", City: "昆明市", District: "五华区", Lat: 25.0436, Lon: 102.7079},
	{Adcode: "530103", Province: "云南省", City: "昆明市", District: "盘龙区", Lat: 25.0836, Lon: 102.7521},
	{Adcode: "530111", Province: "云南省", City: "昆明市", District: "官渡区", Lat: 25.0201, Lon: 102.7436},
	{Adcode: "530112", Province: "云南省", City: "昆明市", District: "西山区", Lat: 25.0377, Lon: 102.6646},
	{Adcode: "540102", Province: "西藏自治区", City: "拉萨市", District: "城关区", Lat: 29.6442, Lon: 91.1322},
	{Adcode: "620102", Province: "甘肃省", City: "兰州市", District: "城关区", Lat: 36.0596, Lon: 103.8253},
	{Adcode: "620103", Province: "甘肃省", City: "兰州市", District: "七里河区", Lat: 36.0695, Lon: 103.7858},
	{Adcode: "620105", Province: "甘肃省", City: "兰州市", District: "安宁区", Lat: 36.1035, Lon: 103.7190},
	{Adcode: "630102", Province: "青海省", City: "西宁市", District: "城东区", Lat: 36.6184, Lon: 101.8037},
	{Adcode: "630103", Province: "青海省", City: "西宁市", District: "城中区", Lat: 36.6164, Lon: 101.7840},
	{Adcode: "630104", Province: "青海省", City: "西宁市", District: "城西区", Lat: 36.6263, Lon: 101.7658},
	{Adcode: "640104", Province: "宁夏回族自治区", City: "银川市", District: "兴庆区", Lat: 38.4664, Lon: 106.2887},
	{Adcode: "640106", Province: "宁夏回族自治区", City: "银川市", District: "金凤区", Lat: 38.4727, Lon: 106.2426},
	{Adcode: "650102", Province: "新疆维吾尔自治区", City: "乌鲁木齐市", District: "天山区", Lat: 43.7944, Lon: 87.6317},
	{Adcode: "650103", Province: "新疆维吾尔自治区", City: "乌鲁木齐市", District: "沙依巴克区", Lat: 43.8012, Lon: 87.5979},
	{Adcode: "650104", Province: "新疆维吾尔自治区", City: "乌鲁木齐市", District: "新市区", Lat: 43.8406, Lon: 87.5612},
}
