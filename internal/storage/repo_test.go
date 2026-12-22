package storage

import (
	"testing"

	"github.com/mimate/mimate/internal/provider"
)

func TestExtractTripEnergyBreakdown(t *testing.T) {
	cases := []struct {
		name                                    string
		items                                   []provider.TripScoreItem
		wantDrive, wantTemp, wantDev, wantOther float64
	}{
		{
			name: "chinese labels",
			items: []provider.TripScoreItem{
				{Item: "驱动", Score: 80},
				{Item: "温控", Score: 14},
				{Item: "设备", Score: 4},
				{Item: "其他", Score: 2},
			},
			wantDrive: 80, wantTemp: 14, wantDev: 4, wantOther: 2,
		},
		{
			name: "english and alias labels",
			items: []provider.TripScoreItem{
				{Item: " Driving ", Score: 75.5},
				{Item: "HVAC", Score: 12.5},
				{Item: "Devices", Score: 7},
				{Item: "other", Score: 5},
			},
			wantDrive: 75.5, wantTemp: 12.5, wantDev: 7, wantOther: 5,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, tcPtr, dev, o := extractTripEnergyBreakdown(tc.items)
			if d == nil || *d != tc.wantDrive {
				t.Fatalf("driving = %v, want %v", d, tc.wantDrive)
			}
			if tcPtr == nil || *tcPtr != tc.wantTemp {
				t.Fatalf("tempCtrl = %v, want %v", tcPtr, tc.wantTemp)
			}
			if dev == nil || *dev != tc.wantDev {
				t.Fatalf("device = %v, want %v", dev, tc.wantDev)
			}
			if o == nil || *o != tc.wantOther {
				t.Fatalf("other = %v, want %v", o, tc.wantOther)
			}
		})
	}
}
