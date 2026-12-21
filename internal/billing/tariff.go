package billing

import (
	"errors"
	"math"
	"time"
)

var ErrInvalidTariff = errors.New("billing: invalid tariff configuration")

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

// CostBreakdown contains the piecewise time-of-use calculation result.
type CostBreakdown struct {
	TotalEnergyKWh float64     `json:"total_energy_kwh"`
	TotalCost      float64     `json:"total_cost"`
	ScaledToMeter  bool        `json:"scaled_to_meter"`
	Slices         []CostSlice `json:"slices"`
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
	if len(samples) < 2 {
		if authoritativeKWh > 0 {
			rate := periods[0].PricePerKWh
			return CostBreakdown{
				TotalEnergyKWh: round4(authoritativeKWh),
				TotalCost:      round4(authoritativeKWh * rate),
				ScaledToMeter:  true,
				Slices: []CostSlice{{
					Label:       periods[0].Label,
					EnergyKWh:   round4(authoritativeKWh),
					PricePerKWh: rate,
					Cost:        round4(authoritativeKWh * rate),
				}},
			}, nil
		}
		return CostBreakdown{}, nil
	}

	type aggKey struct {
		label string
		price float64
	}
	order := make([]aggKey, 0, len(periods))
	energyByKey := make(map[aggKey]float64)
	var integratedTotal float64

	for i := 0; i < len(samples)-1; i++ {
		t0 := samples[i].Timestamp.In(loc)
		t1 := samples[i+1].Timestamp.In(loc)
		if !t1.After(t0) {
			continue
		}
		avgPower := (math.Max(0, samples[i].PowerKW) + math.Max(0, samples[i+1].PowerKW)) / 2.0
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
			p := matchPeriod(cur, periods)
			k := aggKey{label: p.Label, price: p.PricePerKWh}
			if _, seen := energyByKey[k]; !seen {
				order = append(order, k)
			}
			energyByKey[k] += e
			integratedTotal += e
			cur = next
		}
	}

	scale := 1.0
	scaled := false
	if authoritativeKWh > 0 && integratedTotal > 0 {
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
		Slices:         slices,
	}, nil
}

func matchPeriod(t time.Time, periods []TariffPeriod) TariffPeriod {
	minute := t.Hour()*60 + t.Minute()
	dayBit := uint8(1 << weekdayIndexMon0(t.Weekday()))
	for _, p := range periods {
		mask := p.DayMask
		if mask == 0 {
			mask = 127
		}
		if mask&dayBit == 0 {
			continue
		}
		if p.StartMinute < p.EndMinute {
			if minute >= p.StartMinute && minute < p.EndMinute {
				return p
			}
		} else {
			// Cross-midnight window, e.g. 22:00 (1320) -> 06:00 (360)
			if minute >= p.StartMinute || minute < p.EndMinute {
				return p
			}
		}
	}
	return periods[0]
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
