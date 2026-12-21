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
