package core

import (
	"errors"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// socBattery is a battery whose soc read can fail
type socBattery struct {
	soc float64
	err error
}

func (b *socBattery) CurrentPower() (float64, error) { return 0, nil }
func (b *socBattery) Soc() (float64, error)          { return b.soc, b.err }

// ageSocFailure moves the start of the failing soc reads back
func ageSocFailure(site *Site, d time.Duration) {
	s := site.lms()
	for name, since := range s.socFailing {
		s.socFailing[name] = since.Add(-d)
	}
}

// evcc keeps the last soc when a read fails. Contract of the hook in
// updateBatteryMeters: the failure is noted, and the next good read ends it.
func TestBatterySocStale(t *testing.T) {
	a, b := &socBattery{soc: 50}, &socBattery{soc: 50}
	site := &Site{
		log: util.NewLogger("test"),
		batteryMeters: []config.Device[api.Meter]{
			config.NewStaticDevice(config.Named{Name: "a"}, api.Meter(a)),
			config.NewStaticDevice(config.Named{Name: "b"}, api.Meter(b)),
		},
	}

	site.updateBatteryMeters()
	assert.False(t, site.batterySocStale())

	// one of two batteries fails: evcc carries on with its last soc
	b.err = errors.New("timeout")
	site.updateBatteryMeters()
	soc, known := site.batterySocRead()
	require.True(t, known)
	require.Equal(t, 50.0, soc)
	assert.False(t, site.batterySocStale(), "a short failure is no reason to stop")

	// the start of the failure counts, not the last failed read
	ageSocFailure(site, batterySocMaxAge)
	site.updateBatteryMeters()
	assert.True(t, site.batterySocStale())

	b.err = nil
	site.updateBatteryMeters()
	assert.False(t, site.batterySocStale(), "read again")

	// a removed battery no longer counts
	b.err = errors.New("timeout")
	site.updateBatteryMeters()
	ageSocFailure(site, batterySocMaxAge)
	require.True(t, site.batterySocStale())
	site.batteryMeters = site.batteryMeters[:1]
	assert.False(t, site.batterySocStale())
}

// Grid charging up to a soc pauses while there is no current one and goes on afterwards.
func TestGridChargePausesWithoutCurrentSoc(t *testing.T) {
	for _, once := range []bool{false, true} {
		sc := newScenario(t)
		if once {
			sc.site.lms().socChargeEnabled = false
			sc.site.lms().gridOnce = gridChargeOnce{Target: 80, Active: true}
		}

		require.True(t, sc.cycle(20, 1000, 0), "once %v", once)

		sc.site.trackBatterySoc(0, errors.New("timeout"))
		assert.True(t, sc.cycle(20, 1000, 0), "once %v: a short failure", once)

		ageSocFailure(sc.site, batterySocMaxAge)
		assert.False(t, sc.cycle(20, 1000, 0), "once %v: paused", once)
		_, b := sc.blocked()
		assert.Equal(t, gridChargeBlocked{Soc: !once, Reason: gridBlockedSoc}, b)
		if once {
			assert.Equal(t, 80.0, sc.site.gridChargeOnce().Target, "the order stays")
		}

		sc.site.trackBatterySoc(0, nil)
		assert.True(t, sc.cycle(21, 1000, 0), "once %v: goes on", once)
	}
}

// The optimizer plans up to a soc too: its charging becomes hold meanwhile.
func TestOptimizerChargeHoldsWithoutCurrentSoc(t *testing.T) {
	sc := gateScenario(t, api.BatteryCharge.String())
	sc.withDynamicCharge()

	sc.cycle(20, 3000, 0)
	require.Equal(t, api.BatteryCharge, sc.mode())

	sc.site.trackBatterySoc(0, errors.New("timeout"))
	ageSocFailure(sc.site, batterySocMaxAge)
	sc.cycle(20, 3000, 0)
	assert.Equal(t, api.BatteryHoldDischarge, sc.mode())
	assert.Equal(t, 0.0, val(sc.charge))
	_, b := sc.blocked()
	assert.Equal(t, gridBlockedSoc, b.Reason)

	sc.site.trackBatterySoc(0, nil)
	sc.cycle(20, 3000, 0)
	assert.Equal(t, api.BatteryCharge, sc.mode())
}

// evcc's price limit does not stop at a soc and stays as in evcc
func TestPriceGridChargeIgnoresStaleSoc(t *testing.T) {
	sc := newScenario(t)
	limit := 0.10
	sc.site.batteryGridChargeLimit = &limit
	now := time.Now()
	sc.rate = api.Rate{Start: now.Add(-time.Minute), End: now.Add(time.Hour), Value: 0.05}

	sc.site.trackBatterySoc(0, errors.New("timeout"))
	ageSocFailure(sc.site, batterySocMaxAge)
	assert.True(t, sc.cycle(50, 1000, 0))
}
