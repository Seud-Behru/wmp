package dashboards

import "testing"

func TestDashboardsKPIHelpersTableDriven(t *testing.T) {
	ratioCases := []struct {
		num, den int
		want     float64
	}{
		{0, 0, 0},
		{3, 4, 75},
		{1, 3, 33.33},
	}
	for _, tc := range ratioCases {
		if got := ComputeRatioPercent(tc.num, tc.den); got != tc.want {
			t.Fatalf("ComputeRatioPercent(%d,%d) = %.2f, want %.2f", tc.num, tc.den, got, tc.want)
		}
	}

	medianCases := []struct {
		days []float64
		want float64
	}{
		{nil, 0},
		{[]float64{5, 1, 3}, 3},
		{[]float64{4, 1, 2, 10}, 3},
	}
	for _, tc := range medianCases {
		if got := ComputeMedianCycleDays(tc.days); got != tc.want {
			t.Fatalf("ComputeMedianCycleDays(%v) = %.2f, want %.2f", tc.days, got, tc.want)
		}
	}
}
