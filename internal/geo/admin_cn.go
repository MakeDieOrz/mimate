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

// AdminDivisionCount returns the number of offline administrative divisions embedded.
func AdminDivisionCount() int {
	return len(cnAdminDivisions)
}

// cnAdminDivisions provides a complete offline zero-dependency lookup table covering
// all 34 provincial-level regions of China: 4 municipalities, 333 prefecture-level
// cities / autonomous prefectures / regions / leagues, plus HK, MO, and TW hubs.
var cnAdminDivisions = []AdminDivision{
	// Municipalities (4)
	{Adcode: "110000", Province: "北京市", City: "北京市", Lat: 39.9042, Lon: 116.4074},
	{Adcode: "120000", Province: "天津市", City: "天津市", Lat: 39.3434, Lon: 117.3616},
	{Adcode: "310000", Province: "上海市", City: "上海市", Lat: 31.2304, Lon: 121.4737},
	{Adcode: "500000", Province: "重庆市", City: "重庆市", Lat: 29.5630, Lon: 106.5516},

	// Hebei (11)
	{Adcode: "130100", Province: "河北省", City: "石家庄市", Lat: 38.0428, Lon: 114.5149},
	{Adcode: "130200", Province: "河北省", City: "唐山市", Lat: 39.6309, Lon: 118.1802},
	{Adcode: "130300", Province: "河北省", City: "秦皇岛市", Lat: 39.9354, Lon: 119.6005},
	{Adcode: "130400", Province: "河北省", City: "邯郸市", Lat: 36.6256, Lon: 114.5390},
	{Adcode: "130500", Province: "河北省", City: "邢台市", Lat: 37.0706, Lon: 114.5048},
	{Adcode: "130600", Province: "河北省", City: "保定市", Lat: 38.8740, Lon: 115.4646},
	{Adcode: "130700", Province: "河北省", City: "张家口市", Lat: 40.7676, Lon: 114.8863},
	{Adcode: "130800", Province: "河北省", City: "承德市", Lat: 40.9515, Lon: 117.9634},
	{Adcode: "130900", Province: "河北省", City: "沧州市", Lat: 38.3045, Lon: 116.8388},
	{Adcode: "131000", Province: "河北省", City: "廊坊市", Lat: 39.5380, Lon: 116.6838},
	{Adcode: "131100", Province: "河北省", City: "衡水市", Lat: 37.7389, Lon: 115.6702},

	// Shanxi (11)
	{Adcode: "140100", Province: "山西省", City: "太原市", Lat: 37.8706, Lon: 112.5489},
	{Adcode: "140200", Province: "山西省", City: "大同市", Lat: 40.0768, Lon: 113.3001},
	{Adcode: "140300", Province: "山西省", City: "阳泉市", Lat: 37.8570, Lon: 113.5805},
	{Adcode: "140400", Province: "山西省", City: "长治市", Lat: 36.1954, Lon: 113.1163},
	{Adcode: "140500", Province: "山西省", City: "晋城市", Lat: 35.4907, Lon: 112.8513},
	{Adcode: "140600", Province: "山西省", City: "朔州市", Lat: 39.3316, Lon: 112.4328},
	{Adcode: "140700", Province: "山西省", City: "晋中市", Lat: 37.6870, Lon: 112.7527},
	{Adcode: "140800", Province: "山西省", City: "运城市", Lat: 35.0264, Lon: 111.0070},
	{Adcode: "140900", Province: "山西省", City: "忻州市", Lat: 38.4167, Lon: 112.7342},
	{Adcode: "141000", Province: "山西省", City: "临汾市", Lat: 36.0880, Lon: 111.5190},
	{Adcode: "141100", Province: "山西省", City: "吕梁市", Lat: 37.5183, Lon: 111.1443},

	// Inner Mongolia (12)
	{Adcode: "150100", Province: "内蒙古自治区", City: "呼和浩特市", Lat: 40.8424, Lon: 111.7492},
	{Adcode: "150200", Province: "内蒙古自治区", City: "包头市", Lat: 40.6574, Lon: 109.8404},
	{Adcode: "150300", Province: "内蒙古自治区", City: "乌海市", Lat: 39.6550, Lon: 106.7942},
	{Adcode: "150400", Province: "内蒙古自治区", City: "赤峰市", Lat: 42.2578, Lon: 118.8869},
	{Adcode: "150500", Province: "内蒙古自治区", City: "通辽市", Lat: 43.6174, Lon: 122.2442},
	{Adcode: "150600", Province: "内蒙古自治区", City: "鄂尔多斯市", Lat: 39.6083, Lon: 109.7813},
	{Adcode: "150700", Province: "内蒙古自治区", City: "呼伦贝尔市", Lat: 49.2116, Lon: 119.7657},
	{Adcode: "150800", Province: "内蒙古自治区", City: "巴彦淖尔市", Lat: 40.7432, Lon: 107.3877},
	{Adcode: "150900", Province: "内蒙古自治区", City: "乌兰察布市", Lat: 40.9948, Lon: 113.1326},
	{Adcode: "152200", Province: "内蒙古自治区", City: "兴安盟", Lat: 46.0823, Lon: 122.0377},
	{Adcode: "152500", Province: "内蒙古自治区", City: "锡林郭勒盟", Lat: 43.9334, Lon: 116.0482},
	{Adcode: "152900", Province: "内蒙古自治区", City: "阿拉善盟", Lat: 38.8519, Lon: 105.7290},

	// Liaoning (14)
	{Adcode: "210100", Province: "辽宁省", City: "沈阳市", Lat: 41.8057, Lon: 123.4315},
	{Adcode: "210200", Province: "辽宁省", City: "大连市", Lat: 38.9140, Lon: 121.6147},
	{Adcode: "210300", Province: "辽宁省", City: "鞍山市", Lat: 41.1086, Lon: 122.9946},
	{Adcode: "210400", Province: "辽宁省", City: "抚顺市", Lat: 41.8809, Lon: 123.9572},
	{Adcode: "210500", Province: "辽宁省", City: "本溪市", Lat: 41.2942, Lon: 123.7665},
	{Adcode: "210600", Province: "辽宁省", City: "丹东市", Lat: 40.0005, Lon: 124.3547},
	{Adcode: "210700", Province: "辽宁省", City: "锦州市", Lat: 41.0951, Lon: 121.1270},
	{Adcode: "210800", Province: "辽宁省", City: "营口市", Lat: 40.6670, Lon: 122.2354},
	{Adcode: "210900", Province: "辽宁省", City: "阜新市", Lat: 42.0216, Lon: 121.6703},
	{Adcode: "211000", Province: "辽宁省", City: "辽阳市", Lat: 41.2678, Lon: 123.2374},
	{Adcode: "211100", Province: "辽宁省", City: "盘锦市", Lat: 41.1199, Lon: 122.0707},
	{Adcode: "211200", Province: "辽宁省", City: "铁岭市", Lat: 42.2862, Lon: 123.8442},
	{Adcode: "211300", Province: "辽宁省", City: "朝阳市", Lat: 41.5737, Lon: 120.4508},
	{Adcode: "211400", Province: "辽宁省", City: "葫芦岛市", Lat: 40.7110, Lon: 120.8369},

	// Jilin (9)
	{Adcode: "220100", Province: "吉林省", City: "长春市", Lat: 43.8171, Lon: 125.3235},
	{Adcode: "220200", Province: "吉林省", City: "吉林市", Lat: 43.8379, Lon: 126.5496},
	{Adcode: "220300", Province: "吉林省", City: "四平市", Lat: 43.1664, Lon: 124.3504},
	{Adcode: "220400", Province: "吉林省", City: "辽源市", Lat: 42.8879, Lon: 125.1435},
	{Adcode: "220500", Province: "吉林省", City: "通化市", Lat: 41.7284, Lon: 125.9397},
	{Adcode: "220600", Province: "吉林省", City: "白山市", Lat: 41.9383, Lon: 126.4236},
	{Adcode: "220700", Province: "吉林省", City: "松原市", Lat: 45.1418, Lon: 124.8251},
	{Adcode: "220800", Province: "吉林省", City: "白城市", Lat: 45.6196, Lon: 122.8390},
	{Adcode: "222400", Province: "吉林省", City: "延边朝鲜族自治州", Lat: 42.8913, Lon: 129.5089},

	// Heilongjiang (13)
	{Adcode: "230100", Province: "黑龙江省", City: "哈尔滨市", Lat: 45.8038, Lon: 126.5350},
	{Adcode: "230200", Province: "黑龙江省", City: "齐齐哈尔市", Lat: 47.3543, Lon: 123.9182},
	{Adcode: "230300", Province: "黑龙江省", City: "鸡西市", Lat: 45.2951, Lon: 130.9693},
	{Adcode: "230400", Province: "黑龙江省", City: "鹤岗市", Lat: 47.3499, Lon: 130.2979},
	{Adcode: "230500", Province: "黑龙江省", City: "双鸭山市", Lat: 46.6464, Lon: 131.1591},
	{Adcode: "230600", Province: "黑龙江省", City: "大庆市", Lat: 46.5893, Lon: 125.1038},
	{Adcode: "230700", Province: "黑龙江省", City: "伊春市", Lat: 47.7275, Lon: 128.8407},
	{Adcode: "230800", Province: "黑龙江省", City: "佳木斯市", Lat: 46.7999, Lon: 130.3189},
	{Adcode: "230900", Province: "黑龙江省", City: "七台河市", Lat: 45.7713, Lon: 131.0030},
	{Adcode: "231000", Province: "黑龙江省", City: "牡丹江市", Lat: 44.5517, Lon: 129.6332},
	{Adcode: "231100", Province: "黑龙江省", City: "黑河市", Lat: 50.2451, Lon: 127.5285},
	{Adcode: "231200", Province: "黑龙江省", City: "绥化市", Lat: 46.6538, Lon: 126.9689},
	{Adcode: "232700", Province: "黑龙江省", City: "大兴安岭地区", Lat: 52.3352, Lon: 124.7115},

	// Jiangsu (13)
	{Adcode: "320100", Province: "江苏省", City: "南京市", Lat: 32.0603, Lon: 118.7969},
	{Adcode: "320200", Province: "江苏省", City: "无锡市", Lat: 31.4912, Lon: 120.3119},
	{Adcode: "320300", Province: "江苏省", City: "徐州市", Lat: 34.2044, Lon: 117.2858},
	{Adcode: "320400", Province: "江苏省", City: "常州市", Lat: 31.8112, Lon: 119.9741},
	{Adcode: "320500", Province: "江苏省", City: "苏州市", Lat: 31.2989, Lon: 120.5853},
	{Adcode: "320600", Province: "江苏省", City: "南通市", Lat: 31.9802, Lon: 120.8943},
	{Adcode: "320700", Province: "江苏省", City: "连云港市", Lat: 34.5965, Lon: 119.2216},
	{Adcode: "320800", Province: "江苏省", City: "淮安市", Lat: 33.5511, Lon: 119.1132},
	{Adcode: "320900", Province: "江苏省", City: "盐城市", Lat: 33.3474, Lon: 120.1636},
	{Adcode: "321000", Province: "江苏省", City: "扬州市", Lat: 32.3942, Lon: 119.4129},
	{Adcode: "321100", Province: "江苏省", City: "镇江市", Lat: 32.1878, Lon: 119.4258},
	{Adcode: "321200", Province: "江苏省", City: "泰州市", Lat: 32.4558, Lon: 119.9231},
	{Adcode: "321300", Province: "江苏省", City: "宿迁市", Lat: 33.9630, Lon: 118.2752},

	// Zhejiang (11)
	{Adcode: "330100", Province: "浙江省", City: "杭州市", Lat: 30.2741, Lon: 120.1551},
	{Adcode: "330200", Province: "浙江省", City: "宁波市", Lat: 29.8683, Lon: 121.5440},
	{Adcode: "330300", Province: "浙江省", City: "温州市", Lat: 27.9943, Lon: 120.6994},
	{Adcode: "330400", Province: "浙江省", City: "嘉兴市", Lat: 30.7468, Lon: 120.7555},
	{Adcode: "330500", Province: "浙江省", City: "湖州市", Lat: 30.8943, Lon: 120.0868},
	{Adcode: "330600", Province: "浙江省", City: "绍兴市", Lat: 30.0302, Lon: 120.5802},
	{Adcode: "330700", Province: "浙江省", City: "金华市", Lat: 29.0791, Lon: 119.6474},
	{Adcode: "330800", Province: "浙江省", City: "衢州市", Lat: 28.9701, Lon: 118.8595},
	{Adcode: "330900", Province: "浙江省", City: "舟山市", Lat: 29.9853, Lon: 122.2072},
	{Adcode: "331000", Province: "浙江省", City: "台州市", Lat: 28.6564, Lon: 121.4208},
	{Adcode: "331100", Province: "浙江省", City: "丽水市", Lat: 28.4676, Lon: 119.9228},

	// Anhui (16)
	{Adcode: "340100", Province: "安徽省", City: "合肥市", Lat: 31.8206, Lon: 117.2272},
	{Adcode: "340200", Province: "安徽省", City: "芜湖市", Lat: 31.3529, Lon: 118.4331},
	{Adcode: "340300", Province: "安徽省", City: "蚌埠市", Lat: 32.9163, Lon: 117.3897},
	{Adcode: "340400", Province: "安徽省", City: "淮南市", Lat: 32.6255, Lon: 116.9999},
	{Adcode: "340500", Province: "安徽省", City: "马鞍山市", Lat: 31.6705, Lon: 118.5068},
	{Adcode: "340600", Province: "安徽省", City: "淮北市", Lat: 33.9558, Lon: 116.7983},
	{Adcode: "340700", Province: "安徽省", City: "铜陵市", Lat: 30.9445, Lon: 117.8121},
	{Adcode: "340800", Province: "安徽省", City: "安庆市", Lat: 30.5435, Lon: 117.0638},
	{Adcode: "341000", Province: "安徽省", City: "黄山市", Lat: 29.7147, Lon: 118.3375},
	{Adcode: "341100", Province: "安徽省", City: "滁州市", Lat: 32.2556, Lon: 118.3333},
	{Adcode: "341200", Province: "安徽省", City: "阜阳市", Lat: 32.8901, Lon: 115.8142},
	{Adcode: "341300", Province: "安徽省", City: "宿州市", Lat: 33.6461, Lon: 116.9641},
	{Adcode: "341500", Province: "安徽省", City: "六安市", Lat: 31.7337, Lon: 116.5197},
	{Adcode: "341600", Province: "安徽省", City: "亳州市", Lat: 33.8446, Lon: 115.7787},
	{Adcode: "341700", Province: "安徽省", City: "池州市", Lat: 30.6648, Lon: 117.4916},
	{Adcode: "341800", Province: "安徽省", City: "宣城市", Lat: 30.9407, Lon: 118.7588},

	// Fujian (9)
	{Adcode: "350100", Province: "福建省", City: "福州市", Lat: 26.0745, Lon: 119.2965},
	{Adcode: "350200", Province: "福建省", City: "厦门市", Lat: 24.4798, Lon: 118.0894},
	{Adcode: "350300", Province: "福建省", City: "莆田市", Lat: 25.4541, Lon: 119.0078},
	{Adcode: "350400", Province: "福建省", City: "三明市", Lat: 26.2634, Lon: 117.6387},
	{Adcode: "350500", Province: "福建省", City: "泉州市", Lat: 24.8741, Lon: 118.6757},
	{Adcode: "350600", Province: "福建省", City: "漳州市", Lat: 24.5130, Lon: 117.6471},
	{Adcode: "350700", Province: "福建省", City: "南平市", Lat: 26.6418, Lon: 118.1777},
	{Adcode: "350800", Province: "福建省", City: "龙岩市", Lat: 25.0751, Lon: 117.0177},
	{Adcode: "350900", Province: "福建省", City: "宁德市", Lat: 26.6657, Lon: 119.5479},

	// Jiangxi (11)
	{Adcode: "360100", Province: "江西省", City: "南昌市", Lat: 28.6820, Lon: 115.8579},
	{Adcode: "360200", Province: "江西省", City: "景德镇市", Lat: 29.2688, Lon: 117.1784},
	{Adcode: "360300", Province: "江西省", City: "萍乡市", Lat: 27.6229, Lon: 113.8547},
	{Adcode: "360400", Province: "江西省", City: "九江市", Lat: 29.7051, Lon: 116.0019},
	{Adcode: "360500", Province: "江西省", City: "新余市", Lat: 27.8178, Lon: 114.9174},
	{Adcode: "360600", Province: "江西省", City: "鹰潭市", Lat: 28.2602, Lon: 117.0692},
	{Adcode: "360700", Province: "江西省", City: "赣州市", Lat: 25.8318, Lon: 114.9350},
	{Adcode: "360800", Province: "江西省", City: "吉安市", Lat: 27.1130, Lon: 114.9929},
	{Adcode: "360900", Province: "江西省", City: "宜春市", Lat: 27.8156, Lon: 114.4168},
	{Adcode: "361000", Province: "江西省", City: "抚州市", Lat: 27.9492, Lon: 116.3584},
	{Adcode: "361100", Province: "江西省", City: "上饶市", Lat: 28.4549, Lon: 117.9434},

	// Shandong (16)
	{Adcode: "370100", Province: "山东省", City: "济南市", Lat: 36.6512, Lon: 117.1201},
	{Adcode: "370200", Province: "山东省", City: "青岛市", Lat: 36.0671, Lon: 120.3826},
	{Adcode: "370300", Province: "山东省", City: "淄博市", Lat: 36.8135, Lon: 118.0549},
	{Adcode: "370400", Province: "山东省", City: "枣庄市", Lat: 34.8105, Lon: 117.3237},
	{Adcode: "370500", Province: "山东省", City: "东营市", Lat: 37.4347, Lon: 118.6748},
	{Adcode: "370600", Province: "山东省", City: "烟台市", Lat: 37.4638, Lon: 121.4479},
	{Adcode: "370700", Province: "山东省", City: "潍坊市", Lat: 36.7069, Lon: 119.1618},
	{Adcode: "370800", Province: "山东省", City: "济宁市", Lat: 35.4149, Lon: 116.5871},
	{Adcode: "370900", Province: "山东省", City: "泰安市", Lat: 36.1999, Lon: 117.0876},
	{Adcode: "371000", Province: "山东省", City: "威海市", Lat: 37.5131, Lon: 122.1204},
	{Adcode: "371100", Province: "山东省", City: "日照市", Lat: 35.4164, Lon: 119.5269},
	{Adcode: "371300", Province: "山东省", City: "临沂市", Lat: 35.1047, Lon: 118.3564},
	{Adcode: "371400", Province: "山东省", City: "德州市", Lat: 37.4341, Lon: 116.3575},
	{Adcode: "371500", Province: "山东省", City: "聊城市", Lat: 36.4567, Lon: 115.9854},
	{Adcode: "371600", Province: "山东省", City: "滨州市", Lat: 37.3820, Lon: 117.9707},
	{Adcode: "371700", Province: "山东省", City: "菏泽市", Lat: 35.2338, Lon: 115.4807},

	// Henan (17)
	{Adcode: "410100", Province: "河南省", City: "郑州市", Lat: 34.7466, Lon: 113.6253},
	{Adcode: "410200", Province: "河南省", City: "开封市", Lat: 34.7972, Lon: 114.3076},
	{Adcode: "410300", Province: "河南省", City: "洛阳市", Lat: 34.6197, Lon: 112.4540},
	{Adcode: "410400", Province: "河南省", City: "平顶山市", Lat: 33.7662, Lon: 113.1928},
	{Adcode: "410500", Province: "河南省", City: "安阳市", Lat: 36.0976, Lon: 114.3928},
	{Adcode: "410600", Province: "河南省", City: "鹤壁市", Lat: 35.7472, Lon: 114.2974},
	{Adcode: "410700", Province: "河南省", City: "新乡市", Lat: 35.3030, Lon: 113.9268},
	{Adcode: "410800", Province: "河南省", City: "焦作市", Lat: 35.2159, Lon: 113.2418},
	{Adcode: "410900", Province: "河南省", City: "濮阳市", Lat: 35.7621, Lon: 115.0293},
	{Adcode: "411000", Province: "河南省", City: "许昌市", Lat: 34.0355, Lon: 113.8526},
	{Adcode: "411100", Province: "河南省", City: "漯河市", Lat: 33.5814, Lon: 114.0165},
	{Adcode: "411200", Province: "河南省", City: "三门峡市", Lat: 34.7724, Lon: 111.2002},
	{Adcode: "411300", Province: "河南省", City: "南阳市", Lat: 32.9906, Lon: 112.5283},
	{Adcode: "411400", Province: "河南省", City: "商丘市", Lat: 34.4142, Lon: 115.6564},
	{Adcode: "411500", Province: "河南省", City: "信阳市", Lat: 32.1470, Lon: 114.0913},
	{Adcode: "411600", Province: "河南省", City: "周口市", Lat: 33.6261, Lon: 114.6969},
	{Adcode: "411700", Province: "河南省", City: "驻马店市", Lat: 33.0115, Lon: 114.0223},

	// Hubei (13)
	{Adcode: "420100", Province: "湖北省", City: "武汉市", Lat: 30.5928, Lon: 114.3055},
	{Adcode: "420200", Province: "湖北省", City: "黄石市", Lat: 30.1997, Lon: 115.0389},
	{Adcode: "420300", Province: "湖北省", City: "十堰市", Lat: 32.6294, Lon: 110.7980},
	{Adcode: "420500", Province: "湖北省", City: "宜昌市", Lat: 30.6920, Lon: 111.2865},
	{Adcode: "420600", Province: "湖北省", City: "襄阳市", Lat: 32.0089, Lon: 112.1224},
	{Adcode: "420700", Province: "湖北省", City: "鄂州市", Lat: 30.3909, Lon: 114.8948},
	{Adcode: "420800", Province: "湖北省", City: "荆门市", Lat: 31.0354, Lon: 112.1993},
	{Adcode: "420900", Province: "湖北省", City: "孝感市", Lat: 30.9246, Lon: 113.9169},
	{Adcode: "421000", Province: "湖北省", City: "荆州市", Lat: 30.3352, Lon: 112.2398},
	{Adcode: "421100", Province: "湖北省", City: "黄冈市", Lat: 30.4539, Lon: 114.8724},
	{Adcode: "421200", Province: "湖北省", City: "咸宁市", Lat: 29.8414, Lon: 114.3225},
	{Adcode: "421300", Province: "湖北省", City: "随州市", Lat: 31.6902, Lon: 113.3825},
	{Adcode: "422800", Province: "湖北省", City: "恩施土家族苗族自治州", Lat: 30.2722, Lon: 109.4882},

	// Hunan (14)
	{Adcode: "430100", Province: "湖南省", City: "长沙市", Lat: 28.2282, Lon: 112.9388},
	{Adcode: "430200", Province: "湖南省", City: "株洲市", Lat: 27.8278, Lon: 113.1340},
	{Adcode: "430300", Province: "湖南省", City: "湘潭市", Lat: 27.8297, Lon: 112.9440},
	{Adcode: "430400", Province: "湖南省", City: "衡阳市", Lat: 26.8938, Lon: 112.5719},
	{Adcode: "430500", Province: "湖南省", City: "邵阳市", Lat: 27.2389, Lon: 111.4677},
	{Adcode: "430600", Province: "湖南省", City: "岳阳市", Lat: 29.3571, Lon: 113.1290},
	{Adcode: "430700", Province: "湖南省", City: "常德市", Lat: 29.0317, Lon: 111.6985},
	{Adcode: "430800", Province: "湖南省", City: "张家界市", Lat: 29.1171, Lon: 110.4792},
	{Adcode: "430900", Province: "湖南省", City: "益阳市", Lat: 28.5539, Lon: 112.3552},
	{Adcode: "431000", Province: "湖南省", City: "郴州市", Lat: 25.7705, Lon: 113.0147},
	{Adcode: "431100", Province: "湖南省", City: "永州市", Lat: 26.4203, Lon: 111.6134},
	{Adcode: "431200", Province: "湖南省", City: "怀化市", Lat: 27.5697, Lon: 109.9985},
	{Adcode: "431300", Province: "湖南省", City: "娄底市", Lat: 27.6975, Lon: 111.9945},
	{Adcode: "433100", Province: "湖南省", City: "湘西土家族苗族自治州", Lat: 28.3119, Lon: 109.7392},

	// Guangdong (21)
	{Adcode: "440100", Province: "广东省", City: "广州市", Lat: 23.1291, Lon: 113.2644},
	{Adcode: "440200", Province: "广东省", City: "韶关市", Lat: 24.8104, Lon: 113.5975},
	{Adcode: "440300", Province: "广东省", City: "深圳市", Lat: 22.5431, Lon: 114.0579},
	{Adcode: "440400", Province: "广东省", City: "珠海市", Lat: 22.2710, Lon: 113.5767},
	{Adcode: "440500", Province: "广东省", City: "汕头市", Lat: 23.3541, Lon: 116.6820},
	{Adcode: "440600", Province: "广东省", City: "佛山市", Lat: 23.0215, Lon: 113.1214},
	{Adcode: "440700", Province: "广东省", City: "江门市", Lat: 22.5787, Lon: 113.0819},
	{Adcode: "440800", Province: "广东省", City: "湛江市", Lat: 21.2707, Lon: 110.3594},
	{Adcode: "440900", Province: "广东省", City: "茂名市", Lat: 21.6630, Lon: 110.9255},
	{Adcode: "441200", Province: "广东省", City: "肇庆市", Lat: 23.0472, Lon: 112.4651},
	{Adcode: "441300", Province: "广东省", City: "惠州市", Lat: 23.1118, Lon: 114.4162},
	{Adcode: "441400", Province: "广东省", City: "梅州市", Lat: 24.2886, Lon: 116.1225},
	{Adcode: "441500", Province: "广东省", City: "汕尾市", Lat: 22.7862, Lon: 115.3753},
	{Adcode: "441600", Province: "广东省", City: "河源市", Lat: 23.7435, Lon: 114.7004},
	{Adcode: "441700", Province: "广东省", City: "阳江市", Lat: 21.8579, Lon: 111.9822},
	{Adcode: "441800", Province: "广东省", City: "清远市", Lat: 23.6818, Lon: 113.0560},
	{Adcode: "441900", Province: "广东省", City: "东莞市", Lat: 23.0207, Lon: 113.7518},
	{Adcode: "442000", Province: "广东省", City: "中山市", Lat: 22.5176, Lon: 113.3928},
	{Adcode: "445100", Province: "广东省", City: "潮州市", Lat: 23.6570, Lon: 116.6226},
	{Adcode: "445200", Province: "广东省", City: "揭阳市", Lat: 23.5499, Lon: 116.3728},
	{Adcode: "445300", Province: "广东省", City: "云浮市", Lat: 22.9151, Lon: 112.0445},

	// Guangxi (14)
	{Adcode: "450100", Province: "广西壮族自治区", City: "南宁市", Lat: 22.8170, Lon: 108.3665},
	{Adcode: "450200", Province: "广西壮族自治区", City: "柳州市", Lat: 24.3255, Lon: 109.4159},
	{Adcode: "450300", Province: "广西壮族自治区", City: "桂林市", Lat: 25.2736, Lon: 110.2902},
	{Adcode: "450400", Province: "广西壮族自治区", City: "梧州市", Lat: 23.4769, Lon: 111.2792},
	{Adcode: "450500", Province: "广西壮族自治区", City: "北海市", Lat: 21.4812, Lon: 109.1201},
	{Adcode: "450600", Province: "广西壮族自治区", City: "防城港市", Lat: 21.6868, Lon: 108.3547},
	{Adcode: "450700", Province: "广西壮族自治区", City: "钦州市", Lat: 21.9799, Lon: 108.6540},
	{Adcode: "450800", Province: "广西壮族自治区", City: "贵港市", Lat: 23.1115, Lon: 109.5989},
	{Adcode: "450900", Province: "广西壮族自治区", City: "玉林市", Lat: 22.6545, Lon: 110.1811},
	{Adcode: "451000", Province: "广西壮族自治区", City: "百色市", Lat: 23.9024, Lon: 106.6182},
	{Adcode: "451100", Province: "广西壮族自治区", City: "贺州市", Lat: 24.4036, Lon: 111.5668},
	{Adcode: "451200", Province: "广西壮族自治区", City: "河池市", Lat: 24.6929, Lon: 108.0853},
	{Adcode: "451300", Province: "广西壮族自治区", City: "来宾市", Lat: 23.7503, Lon: 109.2215},
	{Adcode: "451400", Province: "广西壮族自治区", City: "崇左市", Lat: 22.3774, Lon: 107.3649},

	// Hainan (4)
	{Adcode: "460100", Province: "海南省", City: "海口市", Lat: 20.0440, Lon: 110.1999},
	{Adcode: "460200", Province: "海南省", City: "三亚市", Lat: 18.2528, Lon: 109.5120},
	{Adcode: "460300", Province: "海南省", City: "三沙市", Lat: 16.8325, Lon: 112.3338},
	{Adcode: "460400", Province: "海南省", City: "儋州市", Lat: 19.5209, Lon: 109.5808},

	// Sichuan (21)
	{Adcode: "510100", Province: "四川省", City: "成都市", Lat: 30.5728, Lon: 104.0668},
	{Adcode: "510300", Province: "四川省", City: "自贡市", Lat: 29.3390, Lon: 104.7784},
	{Adcode: "510400", Province: "四川省", City: "攀枝花市", Lat: 26.5823, Lon: 101.7186},
	{Adcode: "510500", Province: "四川省", City: "泸州市", Lat: 28.8718, Lon: 105.4423},
	{Adcode: "510600", Province: "四川省", City: "德阳市", Lat: 31.1269, Lon: 104.3980},
	{Adcode: "510700", Province: "四川省", City: "绵阳市", Lat: 31.4675, Lon: 104.6791},
	{Adcode: "510800", Province: "四川省", City: "广元市", Lat: 32.4354, Lon: 105.8434},
	{Adcode: "510900", Province: "四川省", City: "遂宁市", Lat: 30.5328, Lon: 105.5929},
	{Adcode: "511000", Province: "四川省", City: "内江市", Lat: 29.5802, Lon: 105.0584},
	{Adcode: "511100", Province: "四川省", City: "乐山市", Lat: 29.5521, Lon: 103.7656},
	{Adcode: "511300", Province: "四川省", City: "南充市", Lat: 30.8378, Lon: 106.1107},
	{Adcode: "511400", Province: "四川省", City: "眉山市", Lat: 30.0754, Lon: 103.8485},
	{Adcode: "511500", Province: "四川省", City: "宜宾市", Lat: 28.7518, Lon: 104.6434},
	{Adcode: "511600", Province: "四川省", City: "广安市", Lat: 30.4560, Lon: 106.6332},
	{Adcode: "511700", Province: "四川省", City: "达州市", Lat: 31.2096, Lon: 107.4680},
	{Adcode: "511800", Province: "四川省", City: "雅安市", Lat: 29.9805, Lon: 103.0133},
	{Adcode: "511900", Province: "四川省", City: "巴中市", Lat: 31.8679, Lon: 106.7475},
	{Adcode: "512000", Province: "四川省", City: "资阳市", Lat: 30.1289, Lon: 104.6276},
	{Adcode: "513200", Province: "四川省", City: "阿坝藏族羌族自治州", Lat: 31.8994, Lon: 102.2246},
	{Adcode: "513300", Province: "四川省", City: "甘孜藏族自治州", Lat: 30.0499, Lon: 101.9623},
	{Adcode: "513400", Province: "四川省", City: "凉山彝族自治州", Lat: 27.8816, Lon: 102.2673},

	// Guizhou (9)
	{Adcode: "520100", Province: "贵州省", City: "贵阳市", Lat: 26.6470, Lon: 106.6302},
	{Adcode: "520200", Province: "贵州省", City: "六盘水市", Lat: 26.5927, Lon: 104.8304},
	{Adcode: "520300", Province: "贵州省", City: "遵义市", Lat: 27.7257, Lon: 106.9274},
	{Adcode: "520400", Province: "贵州省", City: "安顺市", Lat: 26.2531, Lon: 105.9476},
	{Adcode: "520500", Province: "贵州省", City: "毕节市", Lat: 27.2985, Lon: 105.3050},
	{Adcode: "520600", Province: "贵州省", City: "铜仁市", Lat: 27.7315, Lon: 109.1896},
	{Adcode: "522300", Province: "贵州省", City: "黔西南布依族苗族自治州", Lat: 25.0878, Lon: 104.9064},
	{Adcode: "522600", Province: "贵州省", City: "黔东南苗族侗族自治州", Lat: 26.5836, Lon: 107.9829},
	{Adcode: "522700", Province: "贵州省", City: "黔南布依族苗族自治州", Lat: 26.2540, Lon: 107.5221},

	// Yunnan (16)
	{Adcode: "530100", Province: "云南省", City: "昆明市", Lat: 24.8801, Lon: 102.8329},
	{Adcode: "530300", Province: "云南省", City: "曲靖市", Lat: 25.4900, Lon: 103.7962},
	{Adcode: "530400", Province: "云南省", City: "玉溪市", Lat: 24.3520, Lon: 102.5465},
	{Adcode: "530500", Province: "云南省", City: "保山市", Lat: 25.1120, Lon: 99.1618},
	{Adcode: "530600", Province: "云南省", City: "昭通市", Lat: 27.3383, Lon: 103.7175},
	{Adcode: "530700", Province: "云南省", City: "丽江市", Lat: 26.8550, Lon: 100.2278},
	{Adcode: "530800", Province: "云南省", City: "普洱市", Lat: 22.8251, Lon: 100.9665},
	{Adcode: "530900", Province: "云南省", City: "临沧市", Lat: 23.8843, Lon: 100.0869},
	{Adcode: "532300", Province: "云南省", City: "楚雄彝族自治州", Lat: 25.0455, Lon: 101.5280},
	{Adcode: "532500", Province: "云南省", City: "红河哈尼族彝族自治州", Lat: 23.3631, Lon: 103.3748},
	{Adcode: "532600", Province: "云南省", City: "文山壮族苗族自治州", Lat: 23.4003, Lon: 104.2155},
	{Adcode: "532800", Province: "云南省", City: "西双版纳傣族自治州", Lat: 22.0080, Lon: 100.7974},
	{Adcode: "532900", Province: "云南省", City: "大理白族自治州", Lat: 25.6065, Lon: 100.2676},
	{Adcode: "533100", Province: "云南省", City: "德宏傣族景颇族自治州", Lat: 24.4320, Lon: 98.5849},
	{Adcode: "533300", Province: "云南省", City: "怒江傈僳族自治州", Lat: 25.8175, Lon: 98.8567},
	{Adcode: "533400", Province: "云南省", City: "迪庆藏族自治州", Lat: 27.8189, Lon: 99.7022},

	// Tibet (7)
	{Adcode: "540100", Province: "西藏自治区", City: "拉萨市", Lat: 29.6525, Lon: 91.1721},
	{Adcode: "540200", Province: "西藏自治区", City: "日喀则市", Lat: 29.2669, Lon: 88.8806},
	{Adcode: "540300", Province: "西藏自治区", City: "昌都市", Lat: 31.1409, Lon: 97.1720},
	{Adcode: "540400", Province: "西藏自治区", City: "林芝市", Lat: 29.6491, Lon: 94.3615},
	{Adcode: "540500", Province: "西藏自治区", City: "山南市", Lat: 29.2371, Lon: 91.7731},
	{Adcode: "540600", Province: "西藏自治区", City: "那曲市", Lat: 31.4762, Lon: 92.0512},
	{Adcode: "542500", Province: "西藏自治区", City: "阿里地区", Lat: 32.5011, Lon: 80.1058},

	// Shaanxi (10)
	{Adcode: "610100", Province: "陕西省", City: "西安市", Lat: 34.3416, Lon: 108.9398},
	{Adcode: "610200", Province: "陕西省", City: "铜川市", Lat: 34.8968, Lon: 108.9451},
	{Adcode: "610300", Province: "陕西省", City: "宝鸡市", Lat: 34.3620, Lon: 107.2379},
	{Adcode: "610400", Province: "陕西省", City: "咸阳市", Lat: 34.3296, Lon: 108.7090},
	{Adcode: "610500", Province: "陕西省", City: "渭南市", Lat: 34.4994, Lon: 109.5099},
	{Adcode: "610600", Province: "陕西省", City: "延安市", Lat: 36.5854, Lon: 109.4898},
	{Adcode: "610700", Province: "陕西省", City: "汉中市", Lat: 33.0675, Lon: 107.0238},
	{Adcode: "610800", Province: "陕西省", City: "榆林市", Lat: 38.2853, Lon: 109.7341},
	{Adcode: "610900", Province: "陕西省", City: "安康市", Lat: 32.6848, Lon: 109.0293},
	{Adcode: "611000", Province: "陕西省", City: "商洛市", Lat: 33.8704, Lon: 109.9404},

	// Gansu (14)
	{Adcode: "620100", Province: "甘肃省", City: "兰州市", Lat: 36.0611, Lon: 103.8343},
	{Adcode: "620200", Province: "甘肃省", City: "嘉峪关市", Lat: 39.7731, Lon: 98.2892},
	{Adcode: "620300", Province: "甘肃省", City: "金昌市", Lat: 38.5201, Lon: 102.1879},
	{Adcode: "620400", Province: "甘肃省", City: "白银市", Lat: 36.5448, Lon: 104.1376},
	{Adcode: "620500", Province: "甘肃省", City: "天水市", Lat: 34.5809, Lon: 105.7249},
	{Adcode: "620600", Province: "甘肃省", City: "武威市", Lat: 37.9283, Lon: 102.6380},
	{Adcode: "620700", Province: "甘肃省", City: "张掖市", Lat: 38.9259, Lon: 100.4498},
	{Adcode: "620800", Province: "甘肃省", City: "平凉市", Lat: 35.5427, Lon: 106.6651},
	{Adcode: "620900", Province: "甘肃省", City: "酒泉市", Lat: 39.7325, Lon: 98.4944},
	{Adcode: "621000", Province: "甘肃省", City: "庆阳市", Lat: 35.7091, Lon: 107.6436},
	{Adcode: "621100", Province: "甘肃省", City: "定西市", Lat: 35.5807, Lon: 104.6263},
	{Adcode: "621200", Province: "甘肃省", City: "陇南市", Lat: 33.4008, Lon: 104.9221},
	{Adcode: "622900", Province: "甘肃省", City: "临夏回族自治州", Lat: 35.6012, Lon: 103.2105},
	{Adcode: "623000", Province: "甘肃省", City: "甘南藏族自治州", Lat: 34.9833, Lon: 102.9113},

	// Qinghai (8)
	{Adcode: "630100", Province: "青海省", City: "西宁市", Lat: 36.6171, Lon: 101.7782},
	{Adcode: "630200", Province: "青海省", City: "海东市", Lat: 36.5022, Lon: 102.1040},
	{Adcode: "632200", Province: "青海省", City: "海北藏族自治州", Lat: 36.9544, Lon: 100.9009},
	{Adcode: "632300", Province: "青海省", City: "黄南藏族自治州", Lat: 35.5197, Lon: 102.0152},
	{Adcode: "632500", Province: "青海省", City: "海南藏族自治州", Lat: 36.2864, Lon: 100.6203},
	{Adcode: "632600", Province: "青海省", City: "果洛藏族自治州", Lat: 34.4717, Lon: 100.2450},
	{Adcode: "632700", Province: "青海省", City: "玉树藏族自治州", Lat: 33.0040, Lon: 97.0066},
	{Adcode: "632800", Province: "青海省", City: "海西蒙古族藏族自治州", Lat: 37.3771, Lon: 97.3697},

	// Ningxia (5)
	{Adcode: "640100", Province: "宁夏回族自治区", City: "银川市", Lat: 38.4872, Lon: 106.2309},
	{Adcode: "640200", Province: "宁夏回族自治区", City: "石嘴山市", Lat: 38.9843, Lon: 106.3840},
	{Adcode: "640300", Province: "宁夏回族自治区", City: "吴忠市", Lat: 37.9975, Lon: 106.1982},
	{Adcode: "640400", Province: "宁夏回族自治区", City: "固原市", Lat: 36.0159, Lon: 106.2426},
	{Adcode: "640500", Province: "宁夏回族自治区", City: "中卫市", Lat: 37.5005, Lon: 105.1968},

	// Xinjiang (14)
	{Adcode: "650100", Province: "新疆维吾尔自治区", City: "乌鲁木齐市", Lat: 43.8256, Lon: 87.6168},
	{Adcode: "650200", Province: "新疆维吾尔自治区", City: "克拉玛依市", Lat: 45.5799, Lon: 84.8892},
	{Adcode: "650400", Province: "新疆维吾尔自治区", City: "吐鲁番市", Lat: 42.9513, Lon: 89.1895},
	{Adcode: "650500", Province: "新疆维吾尔自治区", City: "哈密市", Lat: 42.8185, Lon: 93.5152},
	{Adcode: "652300", Province: "新疆维吾尔自治区", City: "昌吉回族自治州", Lat: 44.0112, Lon: 87.3082},
	{Adcode: "652700", Province: "新疆维吾尔自治区", City: "博尔塔拉蒙古自治州", Lat: 44.9060, Lon: 82.0663},
	{Adcode: "652800", Province: "新疆维吾尔自治区", City: "巴音郭楞蒙古自治州", Lat: 41.7641, Lon: 86.1453},
	{Adcode: "652900", Province: "新疆维吾尔自治区", City: "阿克苏地区", Lat: 41.1688, Lon: 80.2606},
	{Adcode: "653000", Province: "新疆维吾尔自治区", City: "克孜勒苏柯尔克孜自治州", Lat: 39.7146, Lon: 76.1678},
	{Adcode: "653100", Province: "新疆维吾尔自治区", City: "喀什地区", Lat: 39.4677, Lon: 75.9897},
	{Adcode: "653200", Province: "新疆维吾尔自治区", City: "和田地区", Lat: 37.1142, Lon: 79.9222},
	{Adcode: "654000", Province: "新疆维吾尔自治区", City: "伊犁哈萨克自治州", Lat: 43.9169, Lon: 81.3242},
	{Adcode: "654200", Province: "新疆维吾尔自治区", City: "塔城地区", Lat: 46.7453, Lon: 82.9803},
	{Adcode: "654300", Province: "新疆维吾尔自治区", City: "阿勒泰地区", Lat: 47.8449, Lon: 88.1413},

	// SARs & Taiwan (4)
	{Adcode: "810000", Province: "香港特别行政区", City: "香港特别行政区", Lat: 22.3193, Lon: 114.1694},
	{Adcode: "820000", Province: "澳门特别行政区", City: "澳门特别行政区", Lat: 22.1987, Lon: 113.5439},
	{Adcode: "710000", Province: "台湾省", City: "台北市", Lat: 25.0330, Lon: 121.5654},
	{Adcode: "710200", Province: "台湾省", City: "高雄市", Lat: 22.6273, Lon: 120.3014},
}

func trimDivisionSuffix(name string) string {
	for _, suf := range []string{
		"特别行政区", "柯尔克孜自治州", "土家族苗族自治州", "哈尼族彝族自治州",
		"傣族景颇族自治州", "布依族苗族自治州", "苗族侗族自治州", "壮族苗族自治州",
		"藏族羌族自治州", "蒙古族藏族自治州", "朝鲜族自治州", "傈僳族自治州",
		"哈萨克自治州", "蒙古自治州", "回族自治州", "藏族自治州",
		"白族自治州", "傣族自治州", "彝族自治州", "自治州",
		"地区", "盟", "市",
	} {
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
