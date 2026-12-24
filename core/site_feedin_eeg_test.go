package core

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/require"
)

// eegCounters are the two counters, export and import
var eegCounters = []struct {
	name, meter string
	state       func(*Site) *feedInEegState
	other       func(*Site) *feedInEegState
}{
	{"feed-in", metrics.FeedInEeg, (*Site).eeg, (*Site).importEeg},
	{"import", metrics.ImportEeg, (*Site).importEeg, (*Site).eeg},
}

// Without a counter nothing is read, recorded or persisted: upstream behaviour.
func TestEegCounterInertWithoutCounter(t *testing.T) {
	for _, tc := range eegCounters {
		t.Run(tc.name, func(t *testing.T) {
			db.Instance = nil

			site := &Site{log: util.NewLogger("test")}
			site.updateEegCounter(tc.state(site))

			require.Nil(t, tc.state(site).collector)
			require.Empty(t, tc.state(site).entity)
		})
	}
}

// The counter is recorded per slot as a monitoring meter, in no balance, and does
// not touch the other counter.
func TestEegCounterRecords(t *testing.T) {
	for _, tc := range eegCounters {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.NewInstance("sqlite", ":memory:"))
			t.Cleanup(func() { db.Instance = nil })

			site := &Site{log: util.NewLogger("test")}
			s := tc.state(site)
			require.NoError(t, site.applyEegCounter(s, "", false))

			counter := 100.0
			s.entity, s.get = "sensor.eeg", func() (float64, error) { return counter, nil }

			site.updateEegCounter(s)
			counter += 1.5
			site.updateEegCounter(s)

			// no price, no row
			var count int64
			require.NoError(t, db.Instance.Table("tariffs_eeg").Count(&count).Error)
			require.Zero(t, count)

			// the collector is a monitoring-only meter
			var groups []string
			require.NoError(t, db.Instance.Raw(`SELECT "group" FROM entities WHERE name = ?`, tc.meter).Scan(&groups).Error)
			require.Equal(t, []string{metrics.Meter}, groups)
			require.Nil(t, tc.other(site).collector)
		})
	}
}

// A changed counter must not count the jump between the old and the new one.
func TestEegCounterChangedDropsReading(t *testing.T) {
	for _, tc := range eegCounters {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.NewInstance("sqlite", ":memory:"))
			t.Cleanup(func() { db.Instance = nil })

			clk := clock.NewMock()
			clk.Set(time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC))

			site := &Site{log: util.NewLogger("test")}
			s := tc.state(site)
			s.clock = clk

			read := func(v float64) {
				require.NoError(t, s.collector.SetEnergyMeterTotal(v))
				clk.Add(time.Minute)
			}
			slot := func(minute int) {
				clk.Set(time.Date(2026, 9, 10, 12, minute, 0, 0, time.UTC))
			}
			energy := func() []float64 {
				var res []float64
				require.NoError(t, db.Instance.Table("meters").Order("ts").Pluck("energy", &res).Error)
				return res
			}

			// first counter, one full slot recorded
			require.NoError(t, site.applyEegCounter(s, "", false))
			read(100)
			read(101)
			slot(15)
			read(101)
			read(102)
			slot(30)
			read(102)
			require.Equal(t, []float64{1, 1}, energy())

			// new counter: its first slot is incomplete, the one after is recorded
			require.NoError(t, site.applyEegCounter(s, "", true))
			read(5000)
			read(5000.5)
			slot(45)
			read(5001)
			read(5001.7)
			slot(60)
			read(5001.7)

			e := energy()
			require.Len(t, e, 4)
			require.InDelta(t, 0.85, e[2], 1e-9, "the dropped slot is filled by evcc from its neighbors")
			require.InDelta(t, 0.7, e[3], 1e-9, "no jump between the counters")
		})
	}
}
