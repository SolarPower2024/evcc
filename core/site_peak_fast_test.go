package core

import (
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGridPeakFastHeater(t *testing.T) {
	t.Cleanup(func() {
		_ = settings.Delete(keys.GridPeakBaseline)
	})

	metricsDB(t)

	clock := clock.NewMock()
	clock.Set(time.Date(2026, 12, 5, 3, 0, 0, 0, time.Local))
	col, err := metrics.NewCollector(metrics.Grid, "grid", "grid", metrics.WithClock(clock))
	require.NoError(t, err)

	heater := &Loadpoint{mode: api.ModeNow, charger: &featureCharger{features: []api.Feature{api.Heating, api.IntegratedDevice}}}
	stages := &Loadpoint{mode: api.ModeNow, charger: newStagesHeater(t, "gridpeakfast")}
	device := &Loadpoint{mode: api.ModePV, charger: &featureCharger{features: []api.Feature{api.IntegratedDevice}}}
	wallbox := &Loadpoint{mode: api.ModePV, charger: &featureCharger{}}
	site := &Site{
		log:        util.NewLogger("foo"),
		loadpoints: []*Loadpoint{heater, stages, device, wallbox},
		Meters:     MetersConfig{GridMeterRef: "grid"},
		collectors: map[string]*metrics.Collector{"grid": col},
	}

	require.NoError(t, site.SetGridPeakBaseline(9000))

	// a heater in fast mode keeps the limit for the house, also the one in stages
	site.updateGridPeak()
	assert.Equal(t, 9000.0, site.GetGridPeakTarget())

	// so does another integrated device
	device.mode = api.ModeNow
	site.updateGridPeak()
	assert.Equal(t, 9000.0, site.GetGridPeakTarget())

	// a vehicle in fast mode lifts it, as in evcc
	wallbox.mode = api.ModeNow
	site.updateGridPeak()
	assert.Equal(t, 0.0, site.GetGridPeakTarget())
}
