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

// GeofenceSpec describes a circle or polygon geofence for matching.
type GeofenceSpec struct {
	ID           int64
	Kind         string // "circle" or "polygon"
	CenterLat    float64
	CenterLon    float64
	RadiusMeters float64
	Polygon      []Point
}

// MatchGeofence returns the most specific matching geofence ID for (lat, lon).
// When multiple geofences overlap, the smallest-radius circle wins; polygons
// act as a fallback when no circle matches.
func MatchGeofence(lat, lon float64, fences []GeofenceSpec) (int64, bool) {
	var bestCircleID int64
	bestRadius := math.Inf(1)
	var polygonID int64
	hasPolygon := false

	for _, f := range fences {
		switch f.Kind {
		case "circle", "":
			if f.RadiusMeters > 0 && PointInCircle(lat, lon, f.CenterLat, f.CenterLon, f.RadiusMeters) {
				if f.RadiusMeters < bestRadius {
					bestRadius = f.RadiusMeters
					bestCircleID = f.ID
				}
			}
		case "polygon":
			if !hasPolygon && PointInPolygon(lat, lon, f.Polygon) {
				polygonID = f.ID
				hasPolygon = true
			}
		}
	}
	if bestCircleID != 0 {
		return bestCircleID, true
	}
	if hasPolygon {
		return polygonID, true
	}
	return 0, false
}
