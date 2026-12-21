package geo

import "math"

const earthRadiusMeters = 6371000.0

// Point represents a WGS-84 coordinate.
type Point struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// HaversineMeters calculates great-circle distance in meters between two WGS-84 points.
func HaversineMeters(aLat, aLon, bLat, bLon float64) float64 {
	dLat := (bLat - aLat) * math.Pi / 180.0
	dLon := (bLon - aLon) * math.Pi / 180.0
	lat1 := aLat * math.Pi / 180.0
	lat2 := bLat * math.Pi / 180.0

	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusMeters * math.Asin(math.Sqrt(h))
}

// PointInCircle reports whether (lat, lon) lies within radiusMeters of the center.
func PointInCircle(lat, lon, centerLat, centerLon, radiusMeters float64) bool {
	if radiusMeters < 0 {
		return false
	}
	return HaversineMeters(lat, lon, centerLat, centerLon) <= radiusMeters
}

// PointInPolygon reports whether (lat, lon) lies inside the polygon using ray casting.
func PointInPolygon(lat, lon float64, polygon []Point) bool {
	n := len(polygon)
	if n < 3 {
		return false
	}
	inside := false
	j := n - 1
	for i := 0; i < n; i++ {
		yi, xi := polygon[i].Lat, polygon[i].Lon
		yj, xj := polygon[j].Lat, polygon[j].Lon

		intersect := ((yi > lat) != (yj > lat)) &&
			(lon < (xj-xi)*(lat-yi)/(yj-yi+1e-18)+xi)
		if intersect {
			inside = !inside
		}
		j = i
	}
	return inside
}
