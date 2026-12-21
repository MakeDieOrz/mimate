package geo

import "math"

const (
	// Standard Krasovsky 1940 ellipsoid parameters for GCJ-02 <-> WGS-84 conversion.
	earthAxis  = 6378245.0
	earthEccSq = 0.00669342162296594323

	// Xiaomi coordinateType (IID 13.1.8) documented values.
	CoordTypeWGS84 = 0
	CoordTypeGCJ02 = 2
)

// OutOfChina reports whether a coordinate falls outside the bounding box
// where GCJ-02 offset applies.
func OutOfChina(lat, lon float64) bool {
	return lon < 72.004 || lon > 137.8347 || lat < 0.8293 || lat > 55.8271
}

// WGS84ToGCJ02 converts WGS-84 coordinates to GCJ-02 coordinates.
func WGS84ToGCJ02(lat, lon float64) (float64, float64) {
	if OutOfChina(lat, lon) {
		return lat, lon
	}
	dLat, dLon := delta(lat, lon)
	return lat + dLat, lon + dLon
}

// GCJ02ToWGS84 converts GCJ-02 coordinates back to WGS-84 coordinates.
// Uses two-step fixed-point refinement for sub-meter accuracy.
func GCJ02ToWGS84(lat, lon float64) (float64, float64) {
	if OutOfChina(lat, lon) {
		return lat, lon
	}
	gLat, gLon := WGS84ToGCJ02(lat, lon)
	wLat := lat - (gLat - lat)
	wLon := lon - (gLon - lon)
	// Second refinement iteration keeps error well under 1e-6 deg.
	gLat2, gLon2 := WGS84ToGCJ02(wLat, wLon)
	wLat -= gLat2 - lat
	wLon -= gLon2 - lon
	return wLat, wLon
}

// NormalizeCoord normalizes raw Xiaomi coordinates into WGS-84 based on
// coordinateType (IID 13.1.8): 2 = GCJ-02, 0 or unknown = returned as-is.
func NormalizeCoord(lat, lon float64, coordType int) (float64, float64) {
	if coordType == CoordTypeGCJ02 {
		return GCJ02ToWGS84(lat, lon)
	}
	return lat, lon
}

func delta(lat, lon float64) (float64, float64) {
	dLat := transformLat(lon-105.0, lat-35.0)
	dLon := transformLon(lon-105.0, lat-35.0)
	radLat := lat / 180.0 * math.Pi
	magic := math.Sin(radLat)
	magic = 1 - earthEccSq*magic*magic
	sqrtMagic := math.Sqrt(magic)
	dLat = (dLat * 180.0) / ((earthAxis * (1 - earthEccSq)) / (magic * sqrtMagic) * math.Pi)
	dLon = (dLon * 180.0) / (earthAxis / sqrtMagic * math.Cos(radLat) * math.Pi)
	return dLat, dLon
}

func transformLat(x, y float64) float64 {
	ret := -100.0 + 2.0*x + 3.0*y + 0.2*y*y + 0.1*x*y + 0.2*math.Sqrt(math.Abs(x))
	ret += (20.0*math.Sin(6.0*x*math.Pi) + 20.0*math.Sin(2.0*x*math.Pi)) * 2.0 / 3.0
	ret += (20.0*math.Sin(y*math.Pi) + 40.0*math.Sin(y/3.0*math.Pi)) * 2.0 / 3.0
	ret += (160.0*math.Sin(y/12.0*math.Pi) + 320.0*math.Sin(y*math.Pi/30.0)) * 2.0 / 3.0
	return ret
}

func transformLon(x, y float64) float64 {
	ret := 300.0 + x + 2.0*y + 0.1*x*x + 0.1*x*y + 0.1*math.Sqrt(math.Abs(x))
	ret += (20.0*math.Sin(6.0*x*math.Pi) + 20.0*math.Sin(2.0*x*math.Pi)) * 2.0 / 3.0
	ret += (20.0*math.Sin(x*math.Pi) + 40.0*math.Sin(x/3.0*math.Pi)) * 2.0 / 3.0
	ret += (150.0*math.Sin(x/12.0*math.Pi) + 300.0*math.Sin(x/30.0*math.Pi)) * 2.0 / 3.0
	return ret
}
