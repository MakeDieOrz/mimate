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

func TestZeroPowerWithMeterEnergy(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, loc)
	end := start.Add(time.Hour)
	plan := TariffPlanRecord{
		ID:       1,
		Name:     "Flat",
		Currency: "CNY",
		Periods: []TariffPeriodRecord{
			{Label: "all_day", DayMask: 127, StartMinute: 0, EndMinute: 1440, PricePerKWh: 1.0},
		},
	}
	zeroSamples := []billing.PowerSample{
		{Timestamp: start, PowerKW: 0},
		{Timestamp: end, PowerKW: 0},
	}
	bd, priced := ComputeChargeCost(start, end, 3600, 10.0, zeroSamples, plan, 0, loc)
	if !priced || math.Abs(bd.TotalEnergyKWh-10.0) > 1e-3 || math.Abs(bd.TotalCost-10.0) > 1e-3 {
		t.Fatalf("expected priced=true 10 kWh / 10 CNY for zero-power samples with meter energy, got priced=%v bd=%+v", priced, bd)
	}

	// Duplicate timestamps with zero duration and multi-rate TOU stay unpriced.
	multiPlan := TariffPlanRecord{
		ID:       2,
		Name:     "TOU",
		Currency: "CNY",
		Periods: []TariffPeriodRecord{
			{Label: "peak", DayMask: 127, StartMinute: 420, EndMinute: 1380, PricePerKWh: 0.90},
			{Label: "valley", DayMask: 127, StartMinute: 1380, EndMinute: 420, PricePerKWh: 0.30},
		},
	}
	dupSamples := []billing.PowerSample{
		{Timestamp: start, PowerKW: 7},
		{Timestamp: start, PowerKW: 7},
	}
	if _, ok := ComputeChargeCost(start, time.Time{}, 0, 10.0, dupSamples, multiPlan, 0, loc); ok {
		t.Fatal("expected priced=false for multi-rate TOU with no usable duration/samples")
	}
}

func TestComputeChargeCostAcrossYears(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	max1 := 100.0
	plan := TariffPlanRecord{
		ID:                1,
		Name:              "Tiered",
		Currency:          "CNY",
		AnnualTierBaseKWh: 95.0,
		Periods: []TariffPeriodRecord{
			{Label: "flat", DayMask: 127, StartMinute: 0, EndMinute: 1440, PricePerKWh: 0.50},
		},
		AnnualTiers: []TariffAnnualTierRecord{
			{TierIndex: 1, Label: "T1", MinKWh: 0, MaxKWh: &max1, PriceMode: "surcharge", Rate: 0.00},
			{TierIndex: 2, Label: "T2", MinKWh: 100, MaxKWh: nil, PriceMode: "surcharge", Rate: 0.20},
		},
	}
	// 2026-12-31 23:00 -> 2027-01-01 01:00 CST (2h = 20 kWh total -> 10 kWh in 2026, 10 kWh in 2027)
	// 2026: before=95 -> 5 kWh @ 0.50 + 5 kWh @ 0.70 = 6.00 (end cum 2026 = 105)
	// 2027: resets to before=0 -> 10 kWh @ 0.50 = 5.00 (end cum 2027 = 10)
	// Total = 11.00
	start := time.Date(2026, 12, 31, 23, 0, 0, 0, loc)
	end := time.Date(2027, 1, 1, 1, 0, 0, 0, loc)
	cumByYear := make(map[int]float64)
	bd, ok := ComputeChargeCostAcrossYears(start, end, 7200, 20.0, nil, plan, cumByYear, loc)
	if !ok || math.Abs(bd.TotalCost-11.0) > 1e-3 || math.Abs(bd.TotalEnergyKWh-20.0) > 1e-3 {
		t.Fatalf("unexpected cross-year result: ok=%v bd=%+v", ok, bd)
	}
	if math.Abs(cumByYear[2026]-105.0) > 1e-3 || math.Abs(cumByYear[2027]-10.0) > 1e-3 {
		t.Fatalf("unexpected year cumulative map: %+v", cumByYear)
	}
}

func TestComputeChargeCostAcrossYearsPowerWeighted(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// Old year (2025): 23:00-00:00 @ 7 kW -> 7 kWh @ 1.00 = 7.00
	// New year (2026): 00:00-01:00 @ 3 kW -> 3 kWh @ 2.00 = 6.00
	// Total = 10 kWh, 13.00 (time-proportional 5/5 would wrongly yield 15.00).
	plan := TariffPlanRecord{
		ID:       2,
		Name:     "YearBoundaryTOU",
		Currency: "CNY",
		Periods: []TariffPeriodRecord{
			{Label: "late_peak", DayMask: 127, StartMinute: 1380, EndMinute: 1440, PricePerKWh: 1.00}, // 23:00-24:00
			{Label: "early_new", DayMask: 127, StartMinute: 0, EndMinute: 60, PricePerKWh: 2.00},      // 00:00-01:00
		},
	}
	start := time.Date(2025, 12, 31, 23, 0, 0, 0, loc)
	midnight := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 1, 1, 1, 0, 0, 0, loc)

	// 1. Step transition right at midnight (7 kW -> 3 kW).
	stepSamples := []billing.PowerSample{
		{Timestamp: start, PowerKW: 7.0},
		{Timestamp: midnight, PowerKW: 7.0},
		{Timestamp: midnight, PowerKW: 3.0},
		{Timestamp: end, PowerKW: 3.0},
	}
	cumStep := make(map[int]float64)
	bd, ok := ComputeChargeCostAcrossYears(start, end, 7200, 10.0, stepSamples, plan, cumStep, loc)
	if !ok {
		t.Fatal("expected step cross-year billing to succeed")
	}
	if math.Abs(cumStep[2025]-7.0) > 1e-3 || math.Abs(cumStep[2026]-3.0) > 1e-3 {
		t.Fatalf("expected 2025=7 kWh, 2026=3 kWh, got %+v", cumStep)
	}
	if math.Abs(bd.TotalEnergyKWh-10.0) > 1e-3 || math.Abs(bd.TotalCost-13.0) > 1e-3 {
		t.Fatalf("expected total 10 kWh / 13.00 CNY, got %+v", bd)
	}

	// 2. Straddling interval crossing midnight (linear interpolation splits at 00:00).
	// Constant 10 kW over 23:30-00:30, then 0 kW? Use 23:00 (10 kW) -> 00:00 (4 kW) -> 01:00 (2 kW):
	// 2025: avg(10,4)*1h = 7 kWh; 2026: avg(4,2)*1h = 3 kWh; total = 10 kWh, cost = 13.00.
	rampSamples := []billing.PowerSample{
		{Timestamp: start, PowerKW: 10.0},
		{Timestamp: midnight, PowerKW: 4.0},
		{Timestamp: end, PowerKW: 2.0},
	}
	cumRamp := make(map[int]float64)
	bdRamp, ok := ComputeChargeCostAcrossYears(start, end, 7200, 10.0, rampSamples, plan, cumRamp, loc)
	if !ok || math.Abs(cumRamp[2025]-7.0) > 1e-3 || math.Abs(cumRamp[2026]-3.0) > 1e-3 || math.Abs(bdRamp.TotalCost-13.0) > 1e-3 {
		t.Fatalf("unexpected ramp cross-year billing: ok=%v cum=%+v bd=%+v", ok, cumRamp, bdRamp)
	}

	// 3. Zero power in the new year allocates all 10 kWh to 2025 and 0 to 2026.
	zeroNewSamples := []billing.PowerSample{
		{Timestamp: start, PowerKW: 7.0},
		{Timestamp: midnight, PowerKW: 7.0},
		{Timestamp: midnight, PowerKW: 0.0},
		{Timestamp: end, PowerKW: 0.0},
	}
	cumZero := make(map[int]float64)
	bdZero, ok := ComputeChargeCostAcrossYears(start, end, 7200, 10.0, zeroNewSamples, plan, cumZero, loc)
	if !ok || math.Abs(cumZero[2025]-10.0) > 1e-3 || cumZero[2026] != 0 || math.Abs(bdZero.TotalCost-10.0) > 1e-3 {
		t.Fatalf("unexpected zero-new-year cross-year billing: ok=%v cum=%+v bd=%+v", ok, cumZero, bdZero)
	}
}
