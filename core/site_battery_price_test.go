package core

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/homeassistant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func priceState(state, unit string) homeassistant.StateResponse {
	var s homeassistant.StateResponse
	s.State = state
	s.Attributes.UnitOfMeasurement = unit
	return s
}

// ct/kWh is a hundredth of the currency, a currency per kWh is taken as it is,
// everything else is no price. A value that is no number, negative or not finite is none.
func TestBatteryPriceUnits(t *testing.T) {
	// the currency of the plant counts: a franc plant takes CHF and Fr., not EUR
	chf, err := batteryPriceOf(priceState("0.048", "CHF/kWh"), "CHF")
	require.NoError(t, err)
	assert.InDelta(t, 0.048, chf, 1e-12)
	_, err = batteryPriceOf(priceState("0.048", "Fr./kWh"), "CHF")
	assert.NoError(t, err)
	_, err = batteryPriceOf(priceState("0.048", "EUR/kWh"), "CHF")
	assert.Error(t, err)
	_, err = batteryPriceOf(priceState("0.048", "€/kWh"), "EUR")
	assert.NoError(t, err)

	for _, tc := range []struct {
		state, unit string
		want        float64
		ok          bool
	}{
		{"4.7896", "ct/kWh", 0.047896, true},
		{"4.7896", "Cent/kWh", 0.047896, true},
		{"0.048", "EUR/kWh", 0.048, true},
		{"0.048", "€/kWh", 0.048, true},
		{"0.048", "eur/kWh", 0.048, true},
		{"4.8", "Rp./kWh", 0, false},
		{"0.048", "CHF/kWh", 0, false},
		{"0.048", "USD/kWh", 0, false},
		{"0.048", "$/kWh", 0, false},
		{"0.048", "/kWh", 0, false},
		{"0", "ct/kWh", 0, true},
		{"400", "kWh", 0, false},
		{"400", "W", 0, false},
		{"400", "", 0, false},
		{"400", "EUR/MWh", 0, false},
		{"unavailable", "ct/kWh", 0, false},
		{"unknown", "ct/kWh", 0, false},
		{"-1", "ct/kWh", 0, false},
		{"NaN", "ct/kWh", 0, false},
		{"Inf", "EUR/kWh", 0, false},
	} {
		v, err := batteryPriceOf(priceState(tc.state, tc.unit), "EUR")
		if !tc.ok {
			assert.Error(t, err, "%s %s", tc.state, tc.unit)
			continue
		}
		require.NoError(t, err, "%s %s", tc.state, tc.unit)
		assert.InDelta(t, tc.want, v, 1e-12, "%s %s", tc.state, tc.unit)
	}
}

// The entity is checked against Home Assistant, read every cycle (no value while
// Home Assistant has none), kept over a restart and removed with an empty value.
func TestBatteryPriceSetting(t *testing.T) {
	sc, ha := newOmni(t)
	s := sc.site
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })
	t.Cleanup(func() { _ = settings.Delete(keys.BatteryPriceEntity) })

	clk := clock.NewMock()
	clk.Set(time.Date(2026, 9, 10, 12, 5, 0, 0, time.UTC))
	s.batteryPrice().clock = clk

	ha.states["sensor.mix"] = &haEntity{"4.7896", map[string]any{"unit_of_measurement": "ct/kWh"}}
	ha.states["sensor.kwh"] = &haEntity{"4", map[string]any{"unit_of_measurement": "kWh"}}
	ha.states["switch.x"] = &haEntity{"on", map[string]any{"unit_of_measurement": "ct/kWh"}}

	// wrong unit, wrong domain, unknown: refused, nothing changes
	assert.Error(t, s.SetEeg(site.Eeg{BatteryPriceEntity: "sensor.kwh"}), "unit kWh is no price")
	assert.Error(t, s.SetEeg(site.Eeg{BatteryPriceEntity: "switch.x"}))
	assert.Error(t, s.SetEeg(site.Eeg{BatteryPriceEntity: "sensor.missing"}))
	assert.Equal(t, site.Eeg{}, s.GetEeg())

	// the battery price does not need a pair
	require.NoError(t, s.SetEeg(site.Eeg{BatteryPriceEntity: "sensor.mix"}))
	assert.Equal(t, "sensor.mix", s.GetEeg().BatteryPriceEntity)
	assert.Nil(t, s.GetEeg().BatteryPrice, "read from the next cycle")

	s.updateBatteryPrice()
	require.NotNil(t, s.GetEeg().BatteryPrice)
	assert.InDelta(t, 0.047896, *s.GetEeg().BatteryPrice, 1e-12)
	assert.InDelta(t, 0.047896, *s.GetBatteryPrice(), 1e-12)

	// stored once per slot, the first value of the slot stays
	ha.states["sensor.mix"].state = "6"
	clk.Add(time.Minute)
	s.updateBatteryPrice()
	assert.InDelta(t, 0.06, *s.GetBatteryPrice(), 1e-12)

	var rows []struct {
		Ts      int64
		Battery *float64
	}
	require.NoError(t, db.Instance.Table("tariffs_eeg").Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, clk.Now().Truncate(15*time.Minute).Unix(), rows[0].Ts)
	assert.InDelta(t, 0.047896, *rows[0].Battery, 1e-12)

	clk.Add(15 * time.Minute)
	s.updateBatteryPrice()
	require.NoError(t, db.Instance.Table("tariffs_eeg").Order("ts").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.InDelta(t, 0.06, *rows[1].Battery, 1e-12)

	// no value: the feed-in tariff counts, nothing is stored
	ha.states["sensor.mix"].state = "unavailable"
	clk.Add(15 * time.Minute)
	s.updateBatteryPrice()
	assert.Nil(t, s.GetBatteryPrice())
	require.NoError(t, db.Instance.Table("tariffs_eeg").Find(&rows).Error)
	assert.Len(t, rows, 2)

	// and it is back, in the running slot
	ha.states["sensor.mix"].state = "5"
	s.updateBatteryPrice()
	assert.InDelta(t, 0.05, *s.GetBatteryPrice(), 1e-12)
	require.NoError(t, db.Instance.Table("tariffs_eeg").Find(&rows).Error)
	assert.Len(t, rows, 3)

	// after a restart
	again := &Site{log: util.NewLogger("test")}
	again.custom.peak.conn = s.peak().conn
	again.restoreBatteryPrice()
	assert.Equal(t, "sensor.mix", again.GetEeg().BatteryPriceEntity)
	again.updateBatteryPrice()
	assert.NotNil(t, again.GetBatteryPrice())

	// off: entity and price are gone
	require.NoError(t, s.SetEeg(site.Eeg{}))
	assert.Equal(t, site.Eeg{}, s.GetEeg())
	assert.False(t, settings.Exists(keys.BatteryPriceEntity))
}

// Without an entity nothing is read or stored.
func TestBatteryPriceInertWithoutEntity(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	s := &Site{log: util.NewLogger("test")}
	s.updateBatteryPrice()

	assert.Nil(t, s.GetBatteryPrice())
	var n int64
	require.NoError(t, db.Instance.Table("tariffs_eeg").Count(&n).Error)
	assert.Zero(t, n)
}

// A call refused after a timeout in this cycle keeps the price and logs nothing. A
// read that times out drops it, and there is no read for the retry period.
func TestBatteryPriceRefusedAndTimedOut(t *testing.T) {
	var buf bytes.Buffer
	clk := clock.NewMock()
	clk.Set(time.Date(2026, 9, 10, 12, 5, 0, 0, time.UTC))
	db.Instance = nil

	s := &Site{log: testLogger(&buf)}
	calls, fail := 0, error(nil)
	p := s.batteryPrice()
	p.clock = clk
	p.entity, p.get = "sensor.mix", func() (float64, error) {
		calls++
		return 0.05, fail
	}

	s.updateBatteryPrice()
	require.NotNil(t, s.GetBatteryPrice())

	fail = errHAHung
	s.updateBatteryPrice()
	assert.NotNil(t, s.GetBatteryPrice())
	assert.NotContains(t, buf.String(), "WARN")

	fail = context.DeadlineExceeded
	s.updateBatteryPrice()
	assert.Nil(t, s.GetBatteryPrice())
	assert.Equal(t, 1, strings.Count(buf.String(), "WARN"))

	fail = nil
	clk.Add(eegRetry - time.Second)
	s.updateBatteryPrice()
	assert.Equal(t, 3, calls, "not read during the wait")

	clk.Add(time.Second)
	s.updateBatteryPrice()
	assert.Equal(t, 4, calls)
	assert.NotNil(t, s.GetBatteryPrice())
	assert.Equal(t, 1, strings.Count(buf.String(), "readable again"))
}

// Home Assistant was not reachable at the start: the entity is kept and resolved again
// in a later cycle, for the battery price and for both EEG counters.
func TestEegEntitiesResolvedAfterOfflineStart(t *testing.T) {
	sc, ha := newOmni(t)
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })
	t.Cleanup(func() {
		for _, k := range []string{keys.BatteryPriceEntity, keys.FeedInEegEntity, keys.ImportEegEntity} {
			_ = settings.Delete(k)
		}
	})

	ha.states["sensor.mix"] = &haEntity{"4.7896", map[string]any{"unit_of_measurement": "ct/kWh"}}
	ha.states["sensor.eeg_in"] = &haEntity{"10", map[string]any{"unit_of_measurement": "kWh"}}
	ha.states["sensor.eeg_out"] = &haEntity{"20", map[string]any{"unit_of_measurement": "kWh"}}
	settings.SetString(keys.BatteryPriceEntity, "sensor.mix")
	settings.SetString(keys.ImportEegEntity, "sensor.eeg_in")
	settings.SetString(keys.FeedInEegEntity, "sensor.eeg_out")

	clk := clock.NewMock()
	clk.Set(time.Date(2026, 9, 10, 12, 5, 0, 0, time.UTC))

	s := &Site{log: util.NewLogger("test")}
	s.batteryPrice().clock, s.importEeg().clock, s.eeg().clock = clk, clk, clk
	s.restoreBatteryPrice()
	s.restoreImportEeg()
	s.restoreFeedInEeg()
	require.Equal(t, "sensor.mix", s.GetEeg().BatteryPriceEntity, "the names are kept")

	update := func() {
		s.updateBatteryPrice()
		s.updateImportEeg()
		s.updateFeedInEeg()
	}

	update()
	assert.Nil(t, s.GetBatteryPrice(), "no Home Assistant yet")
	assert.Nil(t, s.importEeg().get)

	// it is reachable now, but the retry period has not passed
	s.custom.peak.conn = sc.site.peak().conn
	clk.Add(10 * time.Second)
	update()
	assert.Nil(t, s.GetBatteryPrice())

	clk.Add(time.Minute)
	update()
	require.NotNil(t, s.GetBatteryPrice())
	assert.InDelta(t, 0.047896, *s.GetBatteryPrice(), 1e-12)
	assert.NotNil(t, s.importEeg().get)
	assert.NotNil(t, s.eeg().get)
	assert.NotNil(t, s.importEeg().collector)
	assert.NotNil(t, s.eeg().collector)
}
