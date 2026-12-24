package charger

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/api/implement"
	"github.com/evcc-io/evcc/util/homeassistant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// socket returns the relay as a switch socket: with a configured power, or measuring
func socket(f *fakeRelay, ratedPower float64) api.Charger {
	res := &SwitchSocket{Caps: implement.New(), enable: f.Enable, enabled: f.Enabled}
	res.switchSocket = NewSwitchSocket(&embed{}, f.Enabled, f.CurrentPower, -ratedPower)
	return res
}

func newSocketHeater(t *testing.T, phases int, relays ...api.Charger) *StagedHeater {
	t.Helper()
	wb, err := NewStagedHeater(&embed{}, relays, 2000)
	require.NoError(t, err)
	withPhases(t, wb, phases)
	return wb
}

func TestStagedHeaterPowerEstimated(t *testing.T) {
	// the configured power of a switch is an assumption, one such relay is enough
	fakes := []*fakeRelay{{on: true}, {on: true, power: 1900}}
	wb := newSocketHeater(t, 3, socket(fakes[0], 2000), socket(fakes[1], 0))
	assert.True(t, wb.PowerEstimated())

	power, err := meterOf(wb).CurrentPower()
	require.NoError(t, err)
	assert.Equal(t, 3900.0, power)

	// all relays measure
	assert.False(t, newSocketHeater(t, 3, socket(fakes[1], 0)).PowerEstimated())
	assert.False(t, newTestHeater(t, threeRelays()...).PowerEstimated())

	// a switch device of its own stays as in evcc, its power counts as measured
	assert.False(t, api.HasCap[interface{ PowerEstimated() bool }](socket(fakes[0], 2000)))
}

func TestStagedHeaterStageCurrents(t *testing.T) {
	fakes := threeRelays()
	wb := newTestHeater(t, fakes...)
	withPhases(t, wb, 3)

	stages := func() float64 {
		running, stage := wb.StageCurrents(3)
		assert.InDelta(t, current(1500, 3), stage, 1e-9)
		return running / stage
	}
	assert.Zero(t, stages())

	require.NoError(t, wb.MaxCurrentMillis(current(4500, 3)))
	require.NoError(t, wb.Enable(true))
	assert.InDelta(t, 3, stages(), 1e-9)

	// what is on, not what was asked for, after a failed step down and up
	fakes[2].failSet = true
	require.Error(t, wb.MaxCurrentMillis(current(1500, 3)))
	assert.InDelta(t, 2, stages(), 1e-9)
	fakes[2].failSet = false
	require.NoError(t, wb.MaxCurrentMillis(current(1500, 3)))

	fakes[1].failSet = true
	require.Error(t, wb.MaxCurrentMillis(current(4500, 3)))
	assert.InDelta(t, 1, stages(), 1e-9)
}

func TestStagedHeaterPhaseCurrents(t *testing.T) {
	// one stage per phase: a stage that is on carries its whole current on its phase,
	// reported on every phase, else evcc takes the stages that are on for the active phases
	fakes := threeRelays()
	wb := newSocketHeater(t, 3, socket(fakes[0], 2000), socket(fakes[1], 2000), socket(fakes[2], 2000))

	stage, ok := wb.StagePhaseCurrent()
	require.True(t, ok)
	assert.InDelta(t, 8.7, stage, 0.01)

	for on, want := range []float64{0, 8.7, 8.7, 8.7} {
		if on > 0 {
			fakes[on-1].on = true
		}
		i1, i2, i3, err := currentsOf(wb).Currents()
		require.NoError(t, err)
		assert.InDeltaSlice(t, []float64{want, want, want}, []float64{i1, i2, i3}, 0.01, "%d stages on", on)
	}

	// the stages do not match the phases: evcc keeps the offered current
	wb = newSocketHeater(t, 3, socket(fakes[0], 2000), socket(fakes[1], 2000))
	_, _, _, err := currentsOf(wb).Currents()
	assert.ErrorIs(t, err, api.ErrNotAvailable)
	_, ok = wb.StagePhaseCurrent()
	assert.False(t, ok)

	// one stage on one phase
	i1, i2, i3, err := currentsOf(newSocketHeater(t, 1, socket(fakes[0], 2000))).Currents()
	require.NoError(t, err)
	assert.InDeltaSlice(t, []float64{8.7, 0, 0}, []float64{i1, i2, i3}, 0.01)

	// relays that measure their current: evcc's reading per phase
	wb = newSocketHeater(t, 3, &fakeRelay{on: true, amps: 8}, &fakeRelay{}, &fakeRelay{})
	i1, i2, i3, err = currentsOf(wb).Currents()
	require.NoError(t, err)
	assert.Equal(t, []float64{8, 0, 0}, []float64{i1, i2, i3})
}

// fakeHA is a Home Assistant with the given switches, others are unavailable
func fakeHA(t *testing.T, states map[string]string) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/auth/token" {
			fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_in":3600}`)
			return
		}

		if state, ok := strings.CutPrefix(r.URL.Path, "/api/services/switch/turn_"); ok {
			var req struct {
				Entity string `json:"entity_id"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			states[req.Entity] = state
			fmt.Fprint(w, "[]")
			return
		}

		state := cmp.Or(states[path.Base(r.URL.Path)], "unavailable")
		fmt.Fprintf(w, `{"state":%q}`, state)
	}))
	t.Cleanup(srv.Close)

	ts, err := homeassistant.NewOAuth(srv.URL, false)
	require.NoError(t, err)
	require.NoError(t, ts.(api.AuthProvider).HandleCallback(url.Values{"code": {"c"}}))

	return srv.URL
}

// stagesConfig is a heater in stages as stored by the config page before the
// template moved to evcc's staged heater, with all parameters of that time
func stagesConfig(t *testing.T, uri string, switches ...string) map[string]any {
	t.Helper()

	var res map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{
		"template": "homeassistant-stages", "insecure": false, "stagepower": 2000,
		"power": "", "standbypower": "15", "stagedelay": "1m", "temp": "", "limittemp": ""
	}`), &res))

	res["uri"] = uri
	for i, s := range switches {
		res[fmt.Sprintf("switch%d", i+1)] = s
	}
	return res
}

func TestStagedHeaterStoredConfig(t *testing.T) {
	states := map[string]string{"switch.l1": "off", "switch.l2": "off", "switch.l3": "off"}
	uri := fakeHA(t, states)

	for _, tc := range []struct {
		name     string
		switches []string
		on       []string // in the order of the stages
	}{
		{"three switches", []string{"switch.l1", "switch.l2", "switch.l3"}, []string{"switch.l1", "switch.l2", "switch.l3"}},
		{"one switch", []string{"switch.l1", "", ""}, []string{"switch.l1"}},
		{"gap", []string{"switch.l1", "", "switch.l3"}, []string{"switch.l1", "switch.l3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := NewFromConfig(t.Context(), "template", stagesConfig(t, uri, tc.switches...))
			require.NoError(t, err)

			wb := c.(*StagedHeater)
			withPhases(t, wb, 3)

			assert.Equal(t, []api.Feature{api.Heating, api.IntegratedDevice}, wb.Features())
			assert.Equal(t, "waterheater", wb.Icon())
			assert.True(t, wb.PowerEstimated())

			minP, maxP, err := wb.GetMinMaxPower()
			require.NoError(t, err)
			assert.Equal(t, []float64{2000, 2000 * float64(len(tc.on))}, []float64{minP, maxP})

			for i := range tc.on {
				require.NoError(t, wb.MaxCurrentMillis(current(2000*float64(i+1), 3)))
				require.NoError(t, wb.Enable(true))

				for j, s := range tc.on {
					assert.Equal(t, j <= i, states[s] == "on", "%d stages: %s", i+1, s)
				}
				power, err := meterOf(wb).CurrentPower()
				require.NoError(t, err)
				assert.Equal(t, 2000*float64(i+1), power)
			}

			on, err := wb.StageStates()
			require.NoError(t, err)
			assert.Equal(t, slices.Repeat([]bool{true}, len(tc.on)), on)

			require.NoError(t, wb.Enable(false))
			assert.NotContains(t, slices.Collect(maps.Values(states)), "on")
		})
	}
}

// TestStagedHeaterUnreadableStart: evcc does not start the site at all if a charger
// cannot be created, see runRoot. A switch that is unavailable at that moment, e.g.
// after a restart of Home Assistant, counts as off until it can be read.
func TestStagedHeaterUnreadableStart(t *testing.T) {
	states := map[string]string{"switch.l1": "on"}
	uri := fakeHA(t, states)

	c, err := NewFromConfig(t.Context(), "template", stagesConfig(t, uri, "switch.l1", "switch.l2", "switch.l3"))
	require.NoError(t, err, "two of three unavailable")
	enabled, err := c.Enabled()
	require.NoError(t, err)
	assert.True(t, enabled)
	_, err = c.(*StagedHeater).StageStates()
	assert.ErrorIs(t, err, api.ErrNotAvailable, "the config page shows only what is known")

	delete(states, "switch.l1")
	c, err = NewFromConfig(t.Context(), "template", stagesConfig(t, uri, "switch.l1", "switch.l2", "switch.l3"))
	require.NoError(t, err, "all unavailable")

	// only the start is forgiving, from then on it is an error
	_, err = c.Enabled()
	assert.Error(t, err)

	states["switch.l1"], states["switch.l2"], states["switch.l3"] = "on", "on", "off"
	enabled, err = c.Enabled()
	require.NoError(t, err)
	assert.True(t, enabled, "back again")
}
