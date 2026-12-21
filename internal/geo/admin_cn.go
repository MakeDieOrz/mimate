package geo

import (
	"math"
	"strings"
)

// AdminDivision represents a China prefecture-level (or direct-administered)
// administrative division using official 6-digit GB/T 2260 adcodes and WGS-84 centroids.
type AdminDivision struct {
	Adcode   string  `json:"adcode"`
	Province string  `json:"province"`
	City     string  `json:"city"`
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
}

const maxCentroidDistanceMeters = 250_000.0

// cnAdminDivisions provides an offline zero-dependency lookup table covering all
// 34 provincial-level regions of China (municipalities, provincial capitals,
// major prefecture-level cities, economic & highway hubs, plus HK/MO/TW).
var cnAdminDivisions = []AdminDivision{
	// Municipalities
	{Adcode: "110000", Province: "北京市", City: "北京市", Lat: 39.9042, Lon: 116.4074},
	{Adcode: "120000", Province: "天津市", City: "天津市", Lat: 39.3434, Lon: 117.3616},
	{Adcode: "310000", Province: "上海市", City: "上海市", Lat: 31.2304, Lon: 121.4737},
	{Adcode: "500000", Province: "重庆市", City: "重庆市", Lat: 29.5630, Lon: 106.5516},

	// Hebei
	{Adcode: "130100", Province: "河北省", City: "石家庄市", Lat: 38.0428, Lon: 114.5149},
	{Adcode: "130200", Province: "河北省", City: "唐山市", Lat: 39.6309, Lon: 118.1802},
	{Adcode: "130300", Province: "河北省", City: "秦皇岛市", Lat: 39.9354, Lon: 119.6005},
	{Adcode: "130400", Province: "河北省", City: "邯郸市", Lat: 36.6256, Lon: 114.5390},
	{Adcode: "130600", Province: "河北省", City: "保定市", Lat: 38.8740, Lon: 115.4646},
	{Adcode: "130700", Province: "河北省", City: "张家口市", Lat: 40.7676, Lon: 114.8863},
	{Adcode: "130800", Province: "河北省", City: "承德市", Lat: 40.9515, Lon: 117.9634},
	{Adcode: "130900", Province: "河北省", City: "沧州市", Lat: 38.3045, Lon: 116.8388},
	{Adcode: "131000", Province: "河北省", City: "廊坊市", Lat: 39.5380, Lon: 116.6838},

	// Shanxi
	{Adcode: "140100", Province: "山西省", City: "太原市", Lat: 37.8706, Lon: 112.5489},
	{Adcode: "140200", Province: "山西省", City: "大同市", Lat: 40.0768, Lon: 113.3001},
	{Adcode: "140800", Province: "山西省", City: "运城市", Lat: 35.0264, Lon: 111.0070},
	{Adcode: "141000", Province: "山西省", City: "临汾市", Lat: 36.0880, Lon: 111.5190},

	// Inner Mongolia
	{Adcode: "150100", Province: "内蒙古自治区", City: "呼和浩特市", Lat: 40.8424, Lon: 111.7492},
	{Adcode: "150200", Province: "内蒙古自治区", City: "包头市", Lat: 40.6574, Lon: 109.8404},
	{Adcode: "150400", Province: "内蒙古自治区", City: "赤峰市", Lat: 42.2578, Lon: 118.8869},
	{Adcode: "150600", Province: "内蒙古自治区", City: "鄂尔多斯市", Lat: 39.6083, Lon: 109.7813},
	{Adcode: "150700", Province: "内蒙古自治区", City: "呼伦贝尔市", Lat: 49.2116, Lon: 119.7657},

	// Liaoning
	{Adcode: "210100", Province: "辽宁省", City: "沈阳市", Lat: 41.8057, Lon: 123.4315},
	{Adcode: "210200", Province: "辽宁省", City: "大连市", Lat: 38.9140, Lon: 121.6147},
	{Adcode: "210300", Province: "辽宁省", City: "鞍山市", Lat: 41.1086, Lon: 122.9946},
	{Adcode: "210600", Province: "辽宁省", City: "丹东市", Lat: 40.0005, Lon: 124.3547},
	{Adcode: "210700", Province: "辽宁省", City: "锦州市", Lat: 41.0951, Lon: 121.1270},

	// Jilin
	{Adcode: "220100", Province: "吉林省", City: "长春市", Lat: 43.8171, Lon: 125.3235},
	{Adcode: "220200", Province: "吉林省", City: "吉林市", Lat: 43.8379, Lon: 126.5496},
	{Adcode: "222400", Province: "吉林省", City: "延边朝鲜族自治州", Lat: 42.8913, Lon: 129.5089},

	// Heilongjiang
	{Adcode: "230100", Province: "黑龙江省", City: "哈尔滨市", Lat: 45.8038, Lon: 126.5350},
	{Adcode: "230200", Province: "黑龙江省", City: "齐齐哈尔市", Lat: 47.3543, Lon: 123.9182},
	{Adcode: "230600", Province: "黑龙江省", City: "大庆市", Lat: 46.5893, Lon: 125.1038},
	{Adcode: "231000", Province: "黑龙江省", City: "牡丹江市", Lat: 44.5517, Lon: 129.6332},

	// Jiangsu
	{Adcode: "320100", Province: "江苏省", City: "南京市", Lat: 32.0603, Lon: 118.7969},
	{Adcode: "320200", Province: "江苏省", City: "无锡市", Lat: 31.4912, Lon: 120.3119},
	{Adcode: "320300", Province: "江苏省", City: "徐州市", Lat: 34.2044, Lon: 117.2858},
	{Adcode: "320400", Province: "江苏省", City: "常州市", Lat: 31.8112, Lon: 119.9741},
	{Adcode: "320500", Province: "江苏省", City: "苏州市", Lat: 31.2989, Lon: 120.5853},
	{Adcode: "320600", Province: "江苏省", City: "南通市", Lat: 31.9802, Lon: 120.8943},
	{Adcode: "320700", Province: "江苏省", City: "连云港市", Lat: 34.5965, Lon: 119.2216},
	{Adcode: "320900", Province: "江苏省", City: "盐城市", Lat: 33.3474, Lon: 120.1636},
	{Adcode: "321000", Province: "江苏省", City: "扬州市", Lat: 32.3942, Lon: 119.4129},
	{Adcode: "321100", Province: "江苏省", City: "镇江市", Lat: 32.1878, Lon: 119.4258},
	{Adcode: "321200", Province: "江苏省", City: "泰州市", Lat: 32.4558, Lon: 119.9231},

	// Zhejiang
	{Adcode: "330100", Province: "浙江省", City: "杭州市", Lat: 30.2741, Lon: 120.1551},
	{Adcode: "330200", Province: "浙江省", City: "宁波市", Lat: 29.8683, Lon: 121.5440},
	{Adcode: "330300", Province: "浙江省", City: "温州市", Lat: 27.9943, Lon: 120.6994},
	{Adcode: "330400", Province: "浙江省", City: "嘉兴市", Lat: 30.7468, Lon: 120.7555},
	{Adcode: "330500", Province: "浙江省", City: "湖州市", Lat: 30.8943, Lon: 120.0868},
	{Adcode: "330600", Province: "浙江省", City: "绍兴市", Lat: 30.0302, Lon: 120.5802},
	{Adcode: "330700", Province: "浙江省", City: "金华市", Lat: 29.0791, Lon: 119.6474},
	{Adcode: "330900", Province: "浙江省", City: "舟山市", Lat: 29.9853, Lon: 122.2072},
	{Adcode: "331000", Province: "浙江省", City: "台州市", Lat: 28.6564, Lon: 121.4208},

	// Anhui
	{Adcode: "340100", Province: "安徽省", City: "合肥市", Lat: 31.8206, Lon: 117.2272},
	{Adcode: "340200", Province: "安徽省", City: "芜湖市", Lat: 31.3529, Lon: 118.4331},
	{Adcode: "340300", Province: "安徽省", City: "蚌埠市", Lat: 32.9163, Lon: 117.3897},
	{Adcode: "340800", Province: "安徽省", City: "安庆市", Lat: 30.5435, Lon: 117.0638},
	{Adcode: "341000", Province: "安徽省", City: "黄山市", Lat: 29.7147, Lon: 118.3375},
	{Adcode: "341100", Province: "安徽省", City: "滁州市", Lat: 32.2556, Lon: 118.3333},

	// Fujian
	{Adcode: "350100", Province: "福建省", City: "福州市", Lat: 26.0745, Lon: 119.2965},
	{Adcode: "350200", Province: "福建省", City: "厦门市", Lat: 24.4798, Lon: 118.0894},
	{Adcode: "350400", Province: "福建省", City: "三明市", Lat: 26.2634, Lon: 117.6387},
	{Adcode: "350500", Province: "福建省", City: "泉州市", Lat: 24.8741, Lon: 118.6757},
	{Adcode: "350600", Province: "福建省", City: "漳州市", Lat: 24.5130, Lon: 117.6471},

	// Jiangxi
	{Adcode: "360100", Province: "江西省", City: "南昌市", Lat: 28.6820, Lon: 115.8579},
	{Adcode: "360400", Province: "江西省", City: "九江市", Lat: 29.7051, Lon: 116.0019},
	{Adcode: "360700", Province: "江西省", City: "赣州市", Lat: 25.8318, Lon: 114.9350},
	{Adcode: "361100", Province: "江西省", City: "上饶市", Lat: 28.4549, Lon: 117.9434},

	// Shandong
	{Adcode: "370100", Province: "山东省", City: "济南市", Lat: 36.6512, Lon: 117.1201},
	{Adcode: "370200", Province: "山东省", City: "青岛市", Lat: 36.0671, Lon: 120.3826},
	{Adcode: "370300", Province: "山东省", City: "淄博市", Lat: 36.8135, Lon: 118.0549},
	{Adcode: "370600", Province: "山东省", City: "烟台市", Lat: 37.4638, Lon: 121.4479},
	{Adcode: "370700", Province: "山东省", City: "潍坊市", Lat: 36.7069, Lon: 119.1618},
	{Adcode: "370800", Province: "山东省", City: "济宁市", Lat: 35.4149, Lon: 116.5871},
	{Adcode: "370900", Province: "山东省", City: "泰安市", Lat: 36.1999, Lon: 117.0876},
	{Adcode: "371000", Province: "山东省", City: "威海市", Lat: 37.5131, Lon: 122.1204},
	{Adcode: "371300", Province: "山东省", City: "临沂市", Lat: 35.1047, Lon: 118.3564},

	// Henan
	{Adcode: "410100", Province: "河南省", City: "郑州市", Lat: 34.7466, Lon: 113.6253},
	{Adcode: "410200", Province: "河南省", City: "开封市", Lat: 34.7972, Lon: 114.3076},
	{Adcode: "410300", Province: "河南省", City: "洛阳市", Lat: 34.6197, Lon: 112.4540},
	{Adcode: "410500", Province: "河南省", City: "安阳市", Lat: 36.0976, Lon: 114.3928},
	{Adcode: "410700", Province: "河南省", City: "新乡市", Lat: 35.3030, Lon: 113.9268},
	{Adcode: "411300", Province: "河南省", City: "南阳市", Lat: 32.9906, Lon: 112.5283},

	// Hubei
	{Adcode: "420100", Province: "湖北省", City: "武汉市", Lat: 30.5928, Lon: 114.3055},
	{Adcode: "420300", Province: "湖北省", City: "十堰市", Lat: 32.6294, Lon: 110.7980},
	{Adcode: "420500", Province: "湖北省", City: "宜昌市", Lat: 30.6920, Lon: 111.2865},
	{Adcode: "420600", Province: "湖北省", City: "襄阳市", Lat: 32.0089, Lon: 112.1224},
	{Adcode: "421000", Province: "湖北省", City: "荆州市", Lat: 30.3352, Lon: 112.2398},

	// Hunan
	{Adcode: "430100", Province: "湖南省", City: "长沙市", Lat: 28.2282, Lon: 112.9388},
	{Adcode: "430200", Province: "湖南省", City: "株洲市", Lat: 27.8278, Lon: 113.1340},
	{Adcode: "430300", Province: "湖南省", City: "湘潭市", Lat: 27.8297, Lon: 112.9440},
	{Adcode: "430400", Province: "湖南省", City: "衡阳市", Lat: 26.8938, Lon: 112.5719},
	{Adcode: "430600", Province: "湖南省", City: "岳阳市", Lat: 29.3571, Lon: 113.1290},
	{Adcode: "430800", Province: "湖南省", City: "张家界市", Lat: 29.1171, Lon: 110.4792},

	// Guangdong
	{Adcode: "440100", Province: "广东省", City: "广州市", Lat: 23.1291, Lon: 113.2644},
	{Adcode: "440200", Province: "广东省", City: "韶关市", Lat: 24.8104, Lon: 113.5975},
	{Adcode: "440300", Province: "广东省", City: "深圳市", Lat: 22.5431, Lon: 114.0579},
	{Adcode: "440400", Province: "广东省", City: "珠海市", Lat: 22.2710, Lon: 113.5767},
	{Adcode: "440500", Province: "广东省", City: "汕头市", Lat: 23.3541, Lon: 116.6820},
	{Adcode: "440600", Province: "广东省", City: "佛山市", Lat: 23.0215, Lon: 113.1214},
	{Adcode: "440700", Province: "广东省", City: "江门市", Lat: 22.5787, Lon: 113.0819},
	{Adcode: "440800", Province: "广东省", City: "湛江市", Lat: 21.2707, Lon: 110.3594},
	{Adcode: "441300", Province: "广东省", City: "惠州市", Lat: 23.1118, Lon: 114.4162},
	{Adcode: "441900", Province: "广东省", City: "东莞市", Lat: 23.0207, Lon: 113.7518},
	{Adcode: "442000", Province: "广东省", City: "中山市", Lat: 22.5176, Lon: 113.3928},

	// Guangxi
	{Adcode: "450100", Province: "广西壮族自治区", City: "南宁市", Lat: 22.8170, Lon: 108.3665},
	{Adcode: "450200", Province: "广西壮族自治区", City: "柳州市", Lat: 24.3255, Lon: 109.4159},
	{Adcode: "450300", Province: "广西壮族自治区", City: "桂林市", Lat: 25.2736, Lon: 110.2902},
	{Adcode: "450500", Province: "广西壮族自治区", City: "北海市", Lat: 21.4812, Lon: 109.1201},

	// Hainan
	{Adcode: "460100", Province: "海南省", City: "海口市", Lat: 20.0440, Lon: 110.1999},
	{Adcode: "460200", Province: "海南省", City: "三亚市", Lat: 18.2528, Lon: 109.5120},

	// Sichuan
	{Adcode: "510100", Province: "四川省", City: "成都市", Lat: 30.5728, Lon: 104.0668},
	{Adcode: "510500", Province: "四川省", City: "泸州市", Lat: 28.8718, Lon: 105.4423},
	{Adcode: "510700", Province: "四川省", City: "绵阳市", Lat: 31.4675, Lon: 104.6791},
	{Adcode: "511100", Province: "四川省", City: "乐山市", Lat: 29.5521, Lon: 103.7656},
	{Adcode: "511300", Province: "四川省", City: "南充市", Lat: 30.8378, Lon: 106.1107},
	{Adcode: "511500", Province: "四川省", City: "宜宾市", Lat: 28.7518, Lon: 104.6434},
	{Adcode: "513200", Province: "四川省", City: "阿坝藏族羌族自治州", Lat: 31.8994, Lon: 102.2246},
	{Adcode: "513300", Province: "四川省", City: "甘孜藏族自治州", Lat: 30.0499, Lon: 101.9623},

	// Guizhou
	{Adcode: "520100", Province: "贵州省", City: "贵阳市", Lat: 26.6470, Lon: 106.6302},
	{Adcode: "520300", Province: "贵州省", City: "遵义市", Lat: 27.7257, Lon: 106.9274},

	// Yunnan
	{Adcode: "530100", Province: "云南省", City: "昆明市", Lat: 24.8801, Lon: 102.8329},
	{Adcode: "530300", Province: "云南省", City: "曲靖市", Lat: 25.4900, Lon: 103.7962},
	{Adcode: "530700", Province: "云南省", City: "丽江市", Lat: 26.8550, Lon: 100.2278},
	{Adcode: "532800", Province: "云南省", City: "西双版纳傣族自治州", Lat: 22.0080, Lon: 100.7974},
	{Adcode: "532900", Province: "云南省", City: "大理白族自治州", Lat: 25.6065, Lon: 100.2676},

	// Tibet
	{Adcode: "540100", Province: "西藏自治区", City: "拉萨市", Lat: 29.6525, Lon: 91.1721},
	{Adcode: "540400", Province: "西藏自治区", City: "林芝市", Lat: 29.6491, Lon: 94.3615},

	// Shaanxi
	{Adcode: "610100", Province: "陕西省", City: "西安市", Lat: 34.3416, Lon: 108.9398},
	{Adcode: "610300", Province: "陕西省", City: "宝鸡市", Lat: 34.3620, Lon: 107.2379},
	{Adcode: "610400", Province: "陕西省", City: "咸阳市", Lat: 34.3296, Lon: 108.7090},
	{Adcode: "610600", Province: "陕西省", City: "延安市", Lat: 36.5854, Lon: 109.4898},
	{Adcode: "610800", Province: "陕西省", City: "榆林市", Lat: 38.2853, Lon: 109.7341},

	// Gansu
	{Adcode: "620100", Province: "甘肃省", City: "兰州市", Lat: 36.0611, Lon: 103.8343},
	{Adcode: "620500", Province: "甘肃省", City: "天水市", Lat: 34.5809, Lon: 105.7249},
	{Adcode: "620900", Province: "甘肃省", City: "酒泉市", Lat: 39.7325, Lon: 98.4944},

	// Qinghai
	{Adcode: "630100", Province: "青海省", City: "西宁市", Lat: 36.6171, Lon: 101.7782},
	{Adcode: "632800", Province: "青海省", City: "海西蒙古族藏族自治州", Lat: 37.3771, Lon: 97.3697},

	// Ningxia
	{Adcode: "640100", Province: "宁夏回族自治区", City: "银川市", Lat: 38.4872, Lon: 106.2309},
	{Adcode: "640500", Province: "宁夏回族自治区", City: "中卫市", Lat: 37.5005, Lon: 105.1968},

	// Xinjiang
	{Adcode: "650100", Province: "新疆维吾尔自治区", City: "乌鲁木齐市", Lat: 43.8256, Lon: 87.6168},
	{Adcode: "650400", Province: "新疆维吾尔自治区", City: "吐鲁番市", Lat: 42.9513, Lon: 89.1895},
	{Adcode: "653100", Province: "新疆维吾尔自治区", City: "喀什地区", Lat: 39.4677, Lon: 75.9897},
	{Adcode: "654000", Province: "新疆维吾尔自治区", City: "伊犁哈萨克自治州", Lat: 43.9169, Lon: 81.3242},

	// SARs & Taiwan
	{Adcode: "810000", Province: "香港特别行政区", City: "香港特别行政区", Lat: 22.3193, Lon: 114.1694},
	{Adcode: "820000", Province: "澳门特别行政区", City: "澳门特别行政区", Lat: 22.1987, Lon: 113.5439},
	{Adcode: "710000", Province: "台湾省", City: "台北市", Lat: 25.0330, Lon: 121.5654},
	{Adcode: "710200", Province: "台湾省", City: "高雄市", Lat: 22.6273, Lon: 120.3014},
}

func trimDivisionSuffix(name string) string {
	for _, suf := range []string{"特别行政区", "朝鲜族自治州", "藏族羌族自治州", "蒙古族藏族自治州", "哈萨克自治州", "藏族自治州", "白族自治州", "傣族自治州", "自治州", "地区", "市"} {
		if strings.HasSuffix(name, suf) {
			return strings.TrimSuffix(name, suf)
		}
	}
	return name
}

func trimProvinceSuffix(name string) string {
	for _, suf := range []string{"特别行政区", "维吾尔自治区", "回族自治区", "壮族自治区", "自治区", "省", "市"} {
		if strings.HasSuffix(name, suf) {
			return strings.TrimSuffix(name, suf)
		}
	}
	return name
}

// MatchAdminDivision resolves a China administrative division offline.
// When locationHint is non-empty, it prefers the longest matching city name
// (breaking ties when the province name is also present). Otherwise, it falls
// back to the nearest WGS-84 city centroid within 250 km inside China.
func MatchAdminDivision(lat, lon float64, locationHint string) (AdminDivision, bool) {
	hint := strings.TrimSpace(locationHint)
	if hint != "" {
		bestIdx := -1
		bestScore := -1
		for i, d := range cnAdminDivisions {
			cityBase := trimDivisionSuffix(d.City)
			provBase := trimProvinceSuffix(d.Province)
			matchedLen := 0
			if strings.Contains(hint, d.City) {
				matchedLen = len([]rune(d.City))
			} else if len([]rune(cityBase)) >= 2 && strings.Contains(hint, cityBase) {
				matchedLen = len([]rune(cityBase))
			}
			if matchedLen == 0 {
				continue
			}
			score := matchedLen * 10
			if strings.Contains(hint, d.Province) || (len([]rune(provBase)) >= 2 && strings.Contains(hint, provBase)) {
				score += 1000
			}
			if score > bestScore {
				bestScore = score
				bestIdx = i
			}
		}
		if bestIdx >= 0 {
			return cnAdminDivisions[bestIdx], true
		}
	}

	if (lat == 0 && lon == 0) || OutOfChina(lat, lon) {
		return AdminDivision{}, false
	}
	bestIdx := -1
	bestDist := math.Inf(1)
	for i, d := range cnAdminDivisions {
		dist := HaversineMeters(lat, lon, d.Lat, d.Lon)
		if dist < bestDist {
			bestDist = dist
			bestIdx = i
		}
	}
	if bestIdx >= 0 && bestDist <= maxCentroidDistanceMeters {
		return cnAdminDivisions[bestIdx], true
	}
	return AdminDivision{}, false
}
