package core

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var peakAt1200 = time.Date(2026, 10, 24, 12, 0, 0, 0, time.Local)

// ownPeakCleared leaves the own measurement without a peak, so what shows is the metrics'
func ownPeakCleared(s *peakState) {
	s.months[0].Peak, s.months[0].PeakAt = 0, time.Time{}
}

// TestMonthPeakFromMetrics: the month's peak is the higher of the own and the
// metrics' highest completed quarter hour, with its start; the running quarter hour
// does not move it, demand and interventions stay the own measurement
func TestMonthPeakFromMetrics(t *testing.T) {
	site, col, clk := resetSite(t)
	s := site.peak()
	ownPeakCleared(s)
	site.updatePeakLimit()

	m := s.months[0].effective()
	assert.Equal(t, 12000.0, m.Peak)
	assert.True(t, m.PeakAt.Equal(peakAt1200), "start of the slot: %v", m.PeakAt)
	assert.Equal(t, 12000.0, site.GetPeakShavingLimit())
	assert.Equal(t, 12000.0, m.Demand)
	assert.Equal(t, 2, m.Interventions)

	// the running quarter hour draws 60 kW: evcc's days have it, the peak does not
	require.NoError(t, col.AddEnergy(nil, nil, 60000))
	days, err := col.DailyPeakEnergy()
	require.NoError(t, err)
	assert.InDelta(t, 5.0, *days[len(days)-1], 1e-9)

	site.updatePeakLimit()
	assert.Equal(t, 12000.0, site.GetPeakShavingLimit(), "the running slot is left out")

	// the own measurement raises it as before, the demand with it
	s.recordPeakWindow(time.Date(2026, 10, 24, 12, 30, 0, 0, time.Local), 15000*900, 15000*900)
	assert.Equal(t, 15000.0, s.months[0].effective().Peak)
	assert.Equal(t, 15000.0, s.months[0].Demand)
	site.updatePeakLimit()
	assert.Equal(t, 15000.0, site.GetPeakShavingLimit())

	// the slot completes: the metrics' number is the higher one now, in the statistics and the limit
	clk.Add(15 * time.Minute)
	require.NoError(t, col.AddEnergy(nil, nil, 4000))
	site.updatePeakLimit()
	assert.Equal(t, maxPeakLimit, site.GetPeakShavingLimit(), "capped")
	m = s.months[0].effective()
	assert.Equal(t, 24000.0, m.Peak, "6 kWh: the 5 kWh and 10 minutes of 4 kW")
	assert.True(t, m.PeakAt.Equal(time.Date(2026, 10, 24, 13, 0, 0, 0, time.Local)))
	assert.Zero(t, m.MetricsPeak, "the shown month has one number")
}

// TestMonthPeakRoundsLimit: the statistics keep the metrics' number, the limit is
// rounded down to 10 W
func TestMonthPeakRoundsLimit(t *testing.T) {
	site, col, clk := resetSite(t)
	s := site.peak()

	clk.Set(time.Date(2026, 10, 24, 13, 0, 0, 0, time.Local))
	require.NoError(t, col.AddEnergy(nil, nil, 0))
	clk.Add(15 * time.Minute)
	require.NoError(t, col.AddEnergy(nil, nil, 12049.2))
	clk.Add(15 * time.Minute)
	require.NoError(t, col.AddEnergy(nil, nil, 0))
	site.updatePeakLimit()

	assert.InDelta(t, 12049.2, s.months[0].effective().Peak, 1)
	assert.Equal(t, 12040.0, site.GetPeakShavingLimit())
}

// TestMonthPeakAfterReset: the statistics keep the real peak of the month, the
// battery's limit takes the peak since the reset, from the metrics and the own
// measurement; a reset of an earlier month has no effect
func TestMonthPeakAfterReset(t *testing.T) {
	site, col, clk := resetSite(t)
	s := site.peak()
	ownPeakCleared(s)
	site.updatePeakLimit()

	require.NoError(t, site.ResetMonthPeak())
	site.updatePeakLimit()
	assert.Equal(t, 8000.0, site.GetPeakShavingLimit(), "evcc's limit only, nothing since the reset")
	m := s.months[0].effective()
	assert.Equal(t, 12000.0, m.Peak, "the real peak")
	assert.True(t, m.PeakAt.Equal(peakAt1200))

	// a quarter hour of 9 kW after the reset
	for range 3 {
		require.NoError(t, col.AddEnergy(nil, nil, 9000))
		clk.Add(15 * time.Minute)
	}
	site.updatePeakLimit()
	assert.Equal(t, 9000.0, site.GetPeakShavingLimit(), "the metrics' peak since the reset")
	assert.Equal(t, 12000.0, s.months[0].effective().Peak)

	// the own one since the reset is higher
	s.recordPeakWindow(clk.Now().Add(-time.Minute), 9300*900, 9300*900)
	site.updatePeakLimit()
	assert.Equal(t, 9300.0, site.GetPeakShavingLimit())
	assert.Equal(t, 12000.0, s.months[0].effective().Peak)

	s.resetAt = time.Date(2026, 9, 30, 12, 0, 0, 0, time.Local)
	site.updatePeakLimit()
	assert.Equal(t, 12000.0, site.GetPeakShavingLimit(), "a reset of an earlier month")
}

// TestMonthPeakFallback: without a collector, or before the metrics hold a
// completed slot of the month, the own measurement is the source as before
func TestMonthPeakFallback(t *testing.T) {
	site, _, clk := resetSite(t)
	s := site.peak()

	s.months = []peakMonth{{Month: clk.Now().Local().Format("2006-01"), Peak: 10234.5}}
	site.collectors = nil
	site.updatePeakLimit()
	assert.Equal(t, 10230.0, site.GetPeakShavingLimit(), "no collector")
	assert.Equal(t, 10234.5, s.months[0].effective().Peak)

	// a month without a completed slot in the metrics
	clk.Set(time.Date(2026, 11, 2, 0, 5, 0, 0, time.Local))
	col, err := metrics.NewCollector(metrics.Grid, "grid", "grid", metrics.WithClock(clk))
	require.NoError(t, err)
	site.collectors = map[string]*metrics.Collector{"grid": col}
	s.months = []peakMonth{{Month: "2026-11", Peak: 9876.5}}
	site.updatePeakLimit()
	assert.Equal(t, 9870.0, site.GetPeakShavingLimit(), "the own peak until the metrics have one")
	assert.Equal(t, 9876.5, s.months[0].effective().Peak)

	s.recordPeakWindow(clk.Now().Add(-time.Hour), 11000*900, 11000*900)
	assert.Equal(t, 11000.0, s.months[0].effective().Peak)
}

// TestMonthPeakSourceSwitch: a source that starts mid-month knows less than the
// own measurement: the peak of the month does not go down
func TestMonthPeakSourceSwitch(t *testing.T) {
	site, _, clk := resetSite(t)
	s := site.peak()
	assert.Equal(t, 12000.0, s.months[0].effective().Peak)

	// a circuit meter set up now: its collector has no earlier slot of the month
	other, err := metrics.NewCollector(metrics.GridPeak, metrics.GridPeakName, metrics.GridPeakName, metrics.WithClock(clk))
	require.NoError(t, err)
	site.collectors = map[string]*metrics.Collector{"grid": other}
	for range 3 {
		require.NoError(t, other.AddEnergy(nil, nil, 3000))
		clk.Add(15 * time.Minute)
	}

	site.updatePeakLimit()
	assert.Equal(t, 12000.0, s.months[0].effective().Peak, "the own peak stays")
	assert.Equal(t, 12000.0, site.GetPeakShavingLimit(), "and the limit with it")

	// a higher one of the new source raises it
	for range 3 {
		require.NoError(t, other.AddEnergy(nil, nil, 14000))
		clk.Add(15 * time.Minute)
	}
	site.updatePeakLimit()
	assert.Equal(t, 14000.0, s.months[0].effective().Peak)
	assert.Equal(t, 14000.0, site.GetPeakShavingLimit())

	// a reset: the limit since is the metrics' and the own measurement's
	require.NoError(t, site.ResetMonthPeak())
	s.recordPeakWindow(clk.Now().Add(time.Minute), 9300*900, 9300*900)
	site.updatePeakLimit()
	assert.Equal(t, 14000.0, s.months[0].effective().Peak, "the statistics keep the real peak")
	assert.Equal(t, 9300.0, site.GetPeakShavingLimit(), "the own window since the reset counts")
}

// TestMonthPeakCorrection: a corrected value in the metrics lowers their part, the
// month's peak goes back to the own one
func TestMonthPeakCorrection(t *testing.T) {
	site, col, clk := resetSite(t)
	s := site.peak()
	s.months[0].Peak, s.months[0].PeakAt = 6000, time.Date(2026, 10, 24, 12, 30, 0, 0, time.Local)

	site.updatePeakLimit()
	assert.Equal(t, 12000.0, s.months[0].MetricsPeak)
	assert.Equal(t, 12000.0, s.months[0].effective().Peak, "an outlier of the metrics")
	assert.Equal(t, 12000.0, site.GetPeakShavingLimit())

	// repaired by hand in the database: the 12 kW slots become 1 kWh, 4 kW
	require.NoError(t, db.Instance.Exec("UPDATE meters SET energy = 1.0 WHERE energy >= 3").Error)

	// the slot's answer is kept until the next one
	clk.Add(15 * time.Minute)
	require.NoError(t, col.AddEnergy(nil, nil, 4000))
	site.updatePeakLimit()

	assert.InDelta(t, 5333.3, s.months[0].MetricsPeak, 1, "the 13:00 slot: 1.33 kWh, no longer 12 kW")
	assert.Equal(t, 6000.0, s.months[0].effective().Peak, "the own peak again")
	assert.True(t, s.months[0].effective().PeakAt.Equal(time.Date(2026, 10, 24, 12, 30, 0, 0, time.Local)))
	assert.Equal(t, 8000.0, site.GetPeakShavingLimit(), "evcc's limit")
}
