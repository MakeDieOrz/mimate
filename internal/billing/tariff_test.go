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
