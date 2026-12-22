package storage

import (
	"math"
	"testing"
	"time"

	"github.com/mimate/mimate/internal/billing"
)

func TestComputeChargeTOUCostCrossMidnightAndMeterScale(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	periods := []TariffPeriodRecord{
		{Label: "peak", DayMask: 127, StartMinute: 420, EndMinute: 1380, PricePerKWh: 0.90},   // 07:00 - 23:00
		{Label: "valley", DayMask: 127, StartMinute: 1380, EndMinute: 420, PricePerKWh: 0.30}, // 23:00 - 07:00
	}

	// 22:00 to 00:00 CST (1h peak + 1h valley), 7 kW constant => 7 kWh peak + 7 kWh valley.
	start := time.Date(2026, 12, 20, 22, 0, 0, 0, loc)
	end := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)

	// 1. Live power samples scaled to authoritative wallbox meter (16.0 kWh).
	samples := []billing.PowerSample{
		{Timestamp: start, PowerKW: 7.0},
		{Timestamp: end, PowerKW: 7.0},
	}
	bd, ok := ComputeChargeTOUCost(start, end, 7200, 16.0, samples, periods, loc)
	if !ok || !bd.ScaledToMeter {
		t.Fatalf("expected scaled breakdown, got ok=%v bd=%+v", ok, bd)
	}
	// 8 kWh * 0.90 + 8 kWh * 0.30 = 9.60
	if math.Abs(bd.TotalCost-9.60) > 0.01 || math.Abs(bd.TotalEnergyKWh-16.0) > 0.01 {
		t.Fatalf("unexpected live-scaled TOU cost: %+v", bd)
	}

	// 2. Cloud-history fallback without live power samples (synthetic constant power).
	bd2, ok := ComputeChargeTOUCost(start, time.Time{}, 7200, 14.0, nil, periods, loc)
	if !ok {
		t.Fatal("expected synthetic fallback TOU calculation to succeed")
	}
	// 7 kWh * 0.90 + 7 kWh * 0.30 = 8.40
	if math.Abs(bd2.TotalCost-8.40) > 0.01 || len(bd2.Slices) != 2 {
		t.Fatalf("unexpected synthetic TOU cost: %+v", bd2)
	}

	// 3. Zero energy or empty periods returns false.
	if _, ok := ComputeChargeTOUCost(start, end, 7200, 0, nil, periods, loc); ok {
		t.Fatal("expected false for zero energy")
	}
	if _, ok := ComputeChargeTOUCost(start, end, 7200, 10, nil, nil, loc); ok {
		t.Fatal("expected false for empty periods")
	}
}

func TestMatchGeofenceIDSpecificity(t *testing.T) {
	fences := []GeofenceRecord{
		{ID: 10, Kind: "circle", CenterLat: 39.9042, CenterLon: 116.4074, RadiusMeters: 500},
		{ID: 20, Kind: "circle", CenterLat: 39.9042, CenterLon: 116.4074, RadiusMeters: 80},
	}
	got := matchGeofenceID(39.90421, 116.40741, fences)
	if got == nil || *got != 20 {
		t.Fatalf("expected inner fence 20, got %v", got)
	}
	if got := matchGeofenceID(31.23, 121.47, fences); got != nil {
		t.Fatalf("expected nil outside fences, got %v", *got)
	}
}

func TestComputeChargeCostAnnualTiers(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	max1 := 100.0
	plan := TariffPlanRecord{
		ID:       1,
		Name:     "Home",
		Currency: "CNY",
		Periods: []TariffPeriodRecord{
			{Label: "valley", DayMask: 127, StartMinute: 0, EndMinute: 1440, PricePerKWh: 0.30},
		},
		AnnualTiers: []TariffAnnualTierRecord{
			{TierIndex: 1, Label: "第一档", MinKWh: 0, MaxKWh: &max1, PriceMode: "surcharge", Rate: 0.00},
			{TierIndex: 2, Label: "第二档", MinKWh: 100, MaxKWh: nil, PriceMode: "surcharge", Rate: 0.10},
		},
	}
	start := time.Date(2026, 5, 1, 1, 0, 0, 0, loc)
	// Before = 90 kWh, session = 20 kWh -> 10 kWh @ 0.30 + 10 kWh @ 0.40 = 7.00
	bd, ok := ComputeChargeCost(start, start.Add(3*time.Hour), 10800, 20.0, nil, plan, 90.0, loc)
	if !ok || math.Abs(bd.TotalCost-7.00) > 1e-3 || len(bd.AnnualTierSlices) != 2 {
		t.Fatalf("unexpected annual tiered cost: ok=%v bd=%+v", ok, bd)
	}
}

func TestNominatimBreakerOpensAfterConsecutiveErrors(t *testing.T) {
	br := newNominatimBreaker(10, 2)
	if !br.canCall() {
		t.Fatal("breaker should start closed with budget")
	}
	// First error keeps breaker closed.
	br.consume()
	if opened := br.recordError(); opened || !br.canCall() {
		t.Fatalf("breaker opened too early: opened=%v canCall=%v", opened, br.canCall())
	}
	// A success resets consecutive error count.
	br.consume()
	br.recordSuccess()
	br.consume()
	if opened := br.recordError(); opened || !br.canCall() {
		t.Fatalf("success should reset streak: opened=%v canCall=%v", opened, br.canCall())
	}
	// Second consecutive error opens breaker and blocks remaining budget.
	br.consume()
	if opened := br.recordError(); !opened || br.canCall() {
		t.Fatalf("expected breaker to open on 2nd consecutive error: opened=%v canCall=%v", opened, br.canCall())
	}
}
