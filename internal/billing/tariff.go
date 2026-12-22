package billing

import (
	"errors"
	"math"
	"sort"
	"time"
)

var (
	ErrInvalidTariff  = errors.New("billing: invalid tariff configuration")
	ErrNoPowerSamples = errors.New("billing: no usable power samples or duration to bill")
)

// TariffPeriod represents a recurring time-of-use electricity rate.
// StartMinute and EndMinute are minutes from local midnight [0..1440].
// Cross-midnight periods are supported when StartMinute > EndMinute (e.g. 1320..360 for 22:00..06:00).
// DayMask is a bitmask Mon=1<<0 .. Sun=1<<6; 0 or 127 means every day.
type TariffPeriod struct {
	Label       string
	DayMask     uint8
	StartMinute int
	EndMinute   int
	PricePerKWh float64
}

// PowerSample represents an instantaneous charging power measurement.
type PowerSample struct {
	Timestamp time.Time
	PowerKW   float64
}

// CostSlice aggregates integrated energy and cost for one tariff period label.
type CostSlice struct {
	Label       string  `json:"label"`
	EnergyKWh   float64 `json:"energy_kwh"`
	PricePerKWh float64 `json:"price_per_kwh"`
	Cost        float64 `json:"cost"`
}

// AnnualTier defines one calendar-year cumulative kWh bracket.
// PriceMode is "surcharge" (adds Rate on top of TOU base price) or "override" (replaces unit price with Rate).
type AnnualTier struct {
	TierIndex int
	Label     string
	MinKWh    float64
	MaxKWh    *float64 // nil means unlimited upper bound
	PriceMode string   // "surcharge" or "override"
	Rate      float64
}

// TierSlice records how much energy of a charging session fell into one annual tier.
type TierSlice struct {
	Label          string  `json:"label"`
	EnergyKWh      float64 `json:"energy_kwh"`
	PriceMode      string  `json:"price_mode"`
	Rate           float64 `json:"rate"`
	EffectivePrice float64 `json:"effective_price_per_kwh"`
	Cost           float64 `json:"cost"`
}

// CostBreakdown contains the piecewise time-of-use and optional annual tiered calculation result.
type CostBreakdown struct {
	TotalEnergyKWh          float64     `json:"total_energy_kwh"`
	TotalCost               float64     `json:"total_cost"`
	ScaledToMeter           bool        `json:"scaled_to_meter"`
	CostSource              string      `json:"cost_source,omitempty"`
	Slices                  []CostSlice `json:"slices"`
	AnnualTierUsedKWhBefore float64     `json:"annual_tier_used_kwh_before,omitempty"`
	AnnualTierSlices        []TierSlice `json:"annual_tier_slices,omitempty"`
}

// HasUsablePowerSamples reports whether samples contain at least one strictly
// increasing time interval with positive integrated energy (> 0).
func HasUsablePowerSamples(samples []PowerSample) bool {
	for i := 0; i < len(samples)-1; i++ {
		if !samples[i+1].Timestamp.After(samples[i].Timestamp) {
			continue
		}
		if math.Max(0, samples[i].PowerKW)+math.Max(0, samples[i+1].PowerKW) > 0 {
			return true
		}
	}
	return false
}

func sampleTimeSpan(samples []PowerSample) (time.Time, time.Time, bool) {
	if len(samples) < 2 {
		return time.Time{}, time.Time{}, false
	}
	minT, maxT := samples[0].Timestamp, samples[0].Timestamp
	for _, s := range samples[1:] {
		if s.Timestamp.Before(minT) {
			minT = s.Timestamp
		}
		if s.Timestamp.After(maxT) {
			maxT = s.Timestamp
		}
	}
	return minT, maxT, maxT.After(minT)
}

func uniformPeriodRate(periods []TariffPeriod) (float64, bool) {
	if len(periods) == 0 {
		return 0, false
	}
	rate := periods[0].PricePerKWh
	for _, p := range periods[1:] {
		if math.Abs(p.PricePerKWh-rate) > 1e-9 {
			return 0, false
		}
	}
	return rate, true
}

func sortPeriodsDeterministic(periods []TariffPeriod) []TariffPeriod {
	sorted := make([]TariffPeriod, len(periods))
	copy(sorted, periods)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].StartMinute != sorted[j].StartMinute {
			return sorted[i].StartMinute < sorted[j].StartMinute
		}
		if sorted[i].EndMinute != sorted[j].EndMinute {
			return sorted[i].EndMinute < sorted[j].EndMinute
		}
		if sorted[i].DayMask != sorted[j].DayMask {
			return sorted[i].DayMask < sorted[j].DayMask
		}
		if sorted[i].Label != sorted[j].Label {
			return sorted[i].Label < sorted[j].Label
		}
		return sorted[i].PricePerKWh < sorted[j].PricePerKWh
	})
	return sorted
}

// CalculateCostWithAnnualTiers supports:
//   - TOU only (len(periods) > 0, len(tiers) == 0)
//   - Standalone annual tiered pricing (len(periods) == 0, len(tiers) > 0, typically PriceMode="override")
//   - Combined TOU + annual tiered pricing (both non-empty, typically PriceMode="surcharge" add-on)
func CalculateCostWithAnnualTiers(
	samples []PowerSample,
	periods []TariffPeriod,
	tiers []AnnualTier,
	annualCumulativeKWhBefore float64,
	authoritativeKWh float64,
	loc *time.Location,
) (CostBreakdown, error) {
	if len(periods) == 0 && len(tiers) == 0 {
		return CostBreakdown{}, ErrInvalidTariff
	}
	for _, tr := range tiers {
		if tr.MinKWh < 0 || (tr.MaxKWh != nil && *tr.MaxKWh <= tr.MinKWh) {
			return CostBreakdown{}, ErrInvalidTariff
		}
		if tr.PriceMode != "surcharge" && tr.PriceMode != "override" {
			return CostBreakdown{}, ErrInvalidTariff
		}
	}

	var base CostBreakdown
	if len(periods) > 0 {
		var err error
		base, err = CalculateCost(samples, periods, authoritativeKWh, loc)
		if err != nil {
			return CostBreakdown{}, err
		}
	} else {
		totalE := authoritativeKWh
		scaled := authoritativeKWh > 0
		if totalE <= 0 {
			for i := 0; i < len(samples)-1; i++ {
				t0 := samples[i].Timestamp
				t1 := samples[i+1].Timestamp
				if !t1.After(t0) {
					continue
				}
				avgKW := (math.Max(0, samples[i].PowerKW) + math.Max(0, samples[i+1].PowerKW)) / 2.0
				totalE += avgKW * t1.Sub(t0).Hours()
			}
		}
		base = CostBreakdown{
			TotalEnergyKWh: round4(totalE),
			ScaledToMeter:  scaled,
			CostSource:     "annual_tiers_only",
		}
	}

	if authoritativeKWh > 0 && base.TotalEnergyKWh <= 0 {
		return CostBreakdown{}, ErrNoPowerSamples
	}
	if len(tiers) == 0 || base.TotalEnergyKWh <= 0 {
		return base, nil
	}

	sorted := make([]AnnualTier, len(tiers))
	copy(sorted, tiers)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].MinKWh != sorted[j].MinKWh {
			return sorted[i].MinKWh < sorted[j].MinKWh
		}
		return sorted[i].TierIndex < sorted[j].TierIndex
	})

	baseAvgRate := 0.0
	if len(periods) > 0 && base.TotalEnergyKWh > 0 {
		baseAvgRate = base.TotalCost / base.TotalEnergyKWh
	}

	pos := math.Max(0, annualCumulativeKWhBefore)
	remaining := base.TotalEnergyKWh
	var tierSlices []TierSlice
	var totalCost float64

	applyTier := func(tr AnnualTier, chunk float64) {
		if chunk <= 1e-9 {
			return
		}
		effPrice := tr.Rate
		if tr.PriceMode == "surcharge" {
			effPrice = baseAvgRate + tr.Rate
		}
		if effPrice < 0 {
			effPrice = 0
		}
		tierSlices = append(tierSlices, TierSlice{
			Label:          tr.Label,
			EnergyKWh:      round4(chunk),
			PriceMode:      tr.PriceMode,
			Rate:           tr.Rate,
			EffectivePrice: round4(effPrice),
			Cost:           round4(chunk * effPrice),
		})
		totalCost += chunk * effPrice
	}

	for _, tr := range sorted {
		if remaining <= 1e-9 {
			break
		}
		end := math.Inf(1)
		if tr.MaxKWh != nil {
			end = *tr.MaxKWh
		}
		if pos >= end {
			continue
		}
		if pos < tr.MinKWh {
			gap := math.Min(remaining, tr.MinKWh-pos)
			tierSlices = append(tierSlices, TierSlice{
				Label:          "base",
				EnergyKWh:      round4(gap),
				PriceMode:      "surcharge",
				Rate:           0,
				EffectivePrice: round4(baseAvgRate),
				Cost:           round4(gap * baseAvgRate),
			})
			totalCost += gap * baseAvgRate
			pos += gap
			remaining -= gap
		}
		if remaining <= 1e-9 {
			break
		}
		chunk := math.Min(remaining, end-pos)
		applyTier(tr, chunk)
		pos += chunk
		remaining -= chunk
	}
	if remaining > 1e-9 {
		applyTier(sorted[len(sorted)-1], remaining)
	}

	base.TotalCost = round4(totalCost)
	base.AnnualTierUsedKWhBefore = round4(math.Max(0, annualCumulativeKWhBefore))
	base.AnnualTierSlices = tierSlices
	return base, nil
}

// CalculateCost integrates power samples across time-of-use tariff periods
// using 1-minute resolution slicing so charges crossing peak/flat/valley or
// midnight boundaries are billed accurately.
//
// If authoritativeKWh > 0 (e.g. from a wallbox meter or official charge bill),
// each slice's energy is proportionally scaled so the total matches
// authoritativeKWh while preserving the exact TOU ratio.
func CalculateCost(samples []PowerSample, periods []TariffPeriod, authoritativeKWh float64, loc *time.Location) (CostBreakdown, error) {
	if len(periods) == 0 {
		return CostBreakdown{}, ErrInvalidTariff
	}
	for _, p := range periods {
		if p.StartMinute < 0 || p.StartMinute >= 1440 || p.EndMinute < 0 || p.EndMinute > 1440 || p.PricePerKWh < 0 || p.StartMinute == p.EndMinute {
			return CostBreakdown{}, ErrInvalidTariff
		}
	}
	if loc == nil {
		loc = time.Local
	}
	sorted := sortPeriodsDeterministic(periods)
	costSource := "power_samples"
	calcSamples := samples
	if !HasUsablePowerSamples(calcSamples) {
		if authoritativeKWh <= 0 {
			return CostBreakdown{}, nil
		}
		if minT, maxT, ok := sampleTimeSpan(samples); ok {
			avgKW := authoritativeKWh / maxT.Sub(minT).Hours()
			calcSamples = []PowerSample{
				{Timestamp: minT, PowerKW: avgKW},
				{Timestamp: maxT, PowerKW: avgKW},
			}
			costSource = "synthetic_constant_power"
		} else if rate, flat := uniformPeriodRate(sorted); flat {
			return CostBreakdown{
				TotalEnergyKWh: round4(authoritativeKWh),
				TotalCost:      round4(authoritativeKWh * rate),
				ScaledToMeter:  true,
				CostSource:     "flat_fallback",
				Slices: []CostSlice{{
					Label:       sorted[0].Label,
					EnergyKWh:   round4(authoritativeKWh),
					PricePerKWh: rate,
					Cost:        round4(authoritativeKWh * rate),
				}},
			}, nil
		} else {
			return CostBreakdown{}, ErrNoPowerSamples
		}
	}

	type aggKey struct {
		label string
		price float64
	}
	order := make([]aggKey, 0, len(sorted))
	energyByKey := make(map[aggKey]float64)
	var integratedTotal float64

	for i := 0; i < len(calcSamples)-1; i++ {
		t0 := calcSamples[i].Timestamp.In(loc)
		t1 := calcSamples[i+1].Timestamp.In(loc)
		if !t1.After(t0) {
			continue
		}
		avgPower := (math.Max(0, calcSamples[i].PowerKW) + math.Max(0, calcSamples[i+1].PowerKW)) / 2.0
		if avgPower == 0 {
			continue
		}

		// Step in <= 1-minute slices to handle midnight & period transitions cleanly.
		cur := t0
		for cur.Before(t1) {
			next := cur.Truncate(time.Minute).Add(time.Minute)
			if next.After(t1) {
				next = t1
			}
			dtHours := next.Sub(cur).Hours()
			e := avgPower * dtHours
			p, _ := matchPeriod(cur, sorted)
			k := aggKey{label: p.Label, price: p.PricePerKWh}
			if _, seen := energyByKey[k]; !seen {
				order = append(order, k)
			}
			energyByKey[k] += e
			integratedTotal += e
			cur = next
		}
	}

	if integratedTotal <= 0 {
		return CostBreakdown{}, ErrNoPowerSamples
	}

	scale := 1.0
	scaled := false
	if authoritativeKWh > 0 {
		scale = authoritativeKWh / integratedTotal
		scaled = true
	}

	slices := make([]CostSlice, 0, len(order))
	var totalEnergy, totalCost float64
	for _, k := range order {
		e := energyByKey[k] * scale
		c := e * k.price
		totalEnergy += e
		totalCost += c
		slices = append(slices, CostSlice{
			Label:       k.label,
			EnergyKWh:   round4(e),
			PricePerKWh: k.price,
			Cost:        round4(c),
		})
	}

	return CostBreakdown{
		TotalEnergyKWh: round4(totalEnergy),
		TotalCost:      round4(totalCost),
		ScaledToMeter:  scaled,
		CostSource:     costSource,
		Slices:         slices,
	}, nil
}

func matchPeriod(t time.Time, sorted []TariffPeriod) (TariffPeriod, bool) {
	minute := t.Hour()*60 + t.Minute()
	dayBit := uint8(1 << weekdayIndexMon0(t.Weekday()))
	for _, p := range sorted {
		mask := p.DayMask
		if mask == 0 {
			mask = 127
		}
		if mask&dayBit == 0 {
			continue
		}
		if p.StartMinute < p.EndMinute {
			if minute >= p.StartMinute && minute < p.EndMinute {
				return p, true
			}
		} else {
			// Cross-midnight window, e.g. 22:00 (1320) -> 06:00 (360)
			if minute >= p.StartMinute || minute < p.EndMinute {
				return p, true
			}
		}
	}
	// Deterministic gap fallback: first sorted period matching weekday, else sorted[0].
	for _, p := range sorted {
		mask := p.DayMask
		if mask == 0 {
			mask = 127
		}
		if mask&dayBit != 0 {
			return p, false
		}
	}
	return sorted[0], false
}

func weekdayIndexMon0(w time.Weekday) uint {
	if w == time.Sunday {
		return 6
	}
	return uint(w - time.Monday)
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
