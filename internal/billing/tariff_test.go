package billing

import (
	"math"
	"testing"
	"time"
)

func TestCalculateCostCrossMidnightTOU(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	periods := []TariffPeriod{
		{Label: "peak", DayMask: 127, StartMinute: 8 * 60, EndMinute: 22 * 60, PricePerKWh: 0.90},
		{Label: "valley", DayMask: 127, StartMinute: 22 * 60, EndMinute: 8 * 60, PricePerKWh: 0.30},
	}
	// Constant 7 kW charge from 21:00 to 01:00 (4h = 28 kWh):
	//   1h peak (7 kWh * 0.90 = 6.30)
	//   3h valley (21 kWh * 0.30 = 6.30)
	//   Total = 28 kWh, 12.60 CNY
	start := time.Date(2026, 12, 20, 21, 0, 0, 0, loc)
	samples := []PowerSample{
		{Timestamp: start, PowerKW: 7},
		{Timestamp: start.Add(4 * time.Hour), PowerKW: 7},
	}

	got, err := CalculateCost(samples, periods, 0, loc)
	if err != nil {
		t.Fatalf("CalculateCost: %v", err)
	}
	if math.Abs(got.TotalEnergyKWh-28.0) > 1e-3 {
		t.Fatalf("expected 28 kWh, got %.4f", got.TotalEnergyKWh)
	}
	if math.Abs(got.TotalCost-12.60) > 1e-3 {
		t.Fatalf("expected 12.60 cost, got %.4f", got.TotalCost)
	}
	if got.ScaledToMeter {
		t.Fatal("expected ScaledToMeter=false")
	}
}

func TestCalculateCostScaledToMeter(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	periods := []TariffPeriod{
		{Label: "flat", DayMask: 127, StartMinute: 0, EndMinute: 1440, PricePerKWh: 0.50},
	}
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, loc)
	samples := []PowerSample{
		{Timestamp: start, PowerKW: 7},
		{Timestamp: start.Add(2 * time.Hour), PowerKW: 7}, // 14 kWh integrated
	}
	// Suppose wallbox meter reports 15.5 kWh (includes AC conversion loss).
	got, err := CalculateCost(samples, periods, 15.5, loc)
	if err != nil {
		t.Fatalf("CalculateCost: %v", err)
	}
	if !got.ScaledToMeter {
		t.Fatal("expected ScaledToMeter=true")
	}
	if math.Abs(got.TotalEnergyKWh-15.5) > 1e-3 || math.Abs(got.TotalCost-7.75) > 1e-3 {
		t.Fatalf("unexpected scaled result: %+v", got)
	}
}

func TestCalculateCostWithAnnualTiersOverrideStandalone(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	max1 := 2160.0
	max2 := 4200.0
	tiers := []AnnualTier{
		{TierIndex: 1, Label: "第一档", MinKWh: 0, MaxKWh: &max1, PriceMode: "override", Rate: 0.50},
		{TierIndex: 2, Label: "第二档", MinKWh: 2160, MaxKWh: &max2, PriceMode: "override", Rate: 0.55},
		{TierIndex: 3, Label: "第三档", MinKWh: 4200, MaxKWh: nil, PriceMode: "override", Rate: 0.80},
	}

	// Cumulative before = 2150 kWh; session = 2060 kWh ->
	//   10 kWh in tier 1 @ 0.50 = 5.00
	//   2040 kWh in tier 2 @ 0.55 = 1122.00
	//   10 kWh in tier 3 @ 0.80 = 8.00
	//   Total = 1135.00
	got, err := CalculateCostWithAnnualTiers(nil, nil, tiers, 2150, 2060, loc)
	if err != nil {
		t.Fatalf("CalculateCostWithAnnualTiers: %v", err)
	}
	if math.Abs(got.TotalCost-1135.0) > 1e-3 || len(got.AnnualTierSlices) != 3 {
		t.Fatalf("unexpected standalone annual tier result: %+v", got)
	}
}

func TestCalculateCostWithAnnualTiersTOUSurcharge(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	periods := []TariffPeriod{
		{Label: "peak", DayMask: 127, StartMinute: 8 * 60, EndMinute: 22 * 60, PricePerKWh: 0.90},
		{Label: "valley", DayMask: 127, StartMinute: 22 * 60, EndMinute: 8 * 60, PricePerKWh: 0.30},
	}
	max1 := 2000.0
	max2 := 4000.0
	tiers := []AnnualTier{
		{TierIndex: 1, Label: "第一档", MinKWh: 0, MaxKWh: &max1, PriceMode: "surcharge", Rate: 0.00},
		{TierIndex: 2, Label: "第二档", MinKWh: 2000, MaxKWh: &max2, PriceMode: "surcharge", Rate: 0.05},
		{TierIndex: 3, Label: "第三档", MinKWh: 4000, MaxKWh: nil, PriceMode: "surcharge", Rate: 0.30},
	}

	// 21:00 -> 01:00 (28 kWh, base avg = 12.60 / 28 = 0.45 CNY/kWh).
	// Cumulative before = 1990 kWh ->
	//   10 kWh @ 0.45 = 4.50
	//   18 kWh @ 0.50 = 9.00
	//   Total = 13.50
	start := time.Date(2026, 12, 20, 21, 0, 0, 0, loc)
	samples := []PowerSample{
		{Timestamp: start, PowerKW: 7},
		{Timestamp: start.Add(4 * time.Hour), PowerKW: 7},
	}
	got, err := CalculateCostWithAnnualTiers(samples, periods, tiers, 1990, 0, loc)
	if err != nil {
		t.Fatalf("CalculateCostWithAnnualTiers: %v", err)
	}
	if math.Abs(got.TotalCost-13.50) > 1e-3 || len(got.AnnualTierSlices) != 2 {
		t.Fatalf("unexpected combined TOU+tier result: %+v", got)
	}
	if got.AnnualTierUsedKWhBefore != 1990 {
		t.Fatalf("expected AnnualTierUsedKWhBefore=1990, got %v", got.AnnualTierUsedKWhBefore)
	}
}

func TestCalculateCostGapOrderInvarianceAndZeroPower(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// Intentional gap between 12:00 and 14:00.
	pA := []TariffPeriod{
		{Label: "morning", DayMask: 127, StartMinute: 8 * 60, EndMinute: 12 * 60, PricePerKWh: 0.60},
		{Label: "afternoon", DayMask: 127, StartMinute: 14 * 60, EndMinute: 18 * 60, PricePerKWh: 1.20},
	}
	pB := []TariffPeriod{pA[1], pA[0]}

	start := time.Date(2026, 12, 20, 12, 0, 0, 0, loc)
	samples := []PowerSample{
		{Timestamp: start, PowerKW: 10},
		{Timestamp: start.Add(2 * time.Hour), PowerKW: 10},
	}
	gotA, errA := CalculateCost(samples, pA, 0, loc)
	gotB, errB := CalculateCost(samples, pB, 0, loc)
	if errA != nil || errB != nil {
		t.Fatalf("unexpected error: %v / %v", errA, errB)
	}
	if math.Abs(gotA.TotalCost-gotB.TotalCost) > 1e-6 {
		t.Fatalf("gap billing depended on period order: A=%.4f B=%.4f", gotA.TotalCost, gotB.TotalCost)
	}

	// Zero-power samples with positive authoritative meter kWh & time span must NOT bill 0.
	zeroSamples := []PowerSample{
		{Timestamp: start, PowerKW: 0},
		{Timestamp: start.Add(time.Hour), PowerKW: 0},
	}
	gotZ, errZ := CalculateCost(zeroSamples, pA, 10.0, loc)
	if errZ != nil {
		t.Fatalf("zero-power with meter energy returned error: %v", errZ)
	}
	if math.Abs(gotZ.TotalEnergyKWh-10.0) > 1e-3 || gotZ.TotalCost <= 0 || gotZ.CostSource != "synthetic_constant_power" {
		t.Fatalf("unexpected zero-power fallback result: %+v", gotZ)
	}

	// Duplicate timestamps (no span) + multi-rate TOU must return ErrNoPowerSamples.
	dupSamples := []PowerSample{
		{Timestamp: start, PowerKW: 7},
		{Timestamp: start, PowerKW: 7},
	}
	if _, err := CalculateCost(dupSamples, pA, 10.0, loc); err != ErrNoPowerSamples {
		t.Fatalf("expected ErrNoPowerSamples for multi-rate without span, got %v", err)
	}
}
