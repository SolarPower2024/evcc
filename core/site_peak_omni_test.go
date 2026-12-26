package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/peak"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/homeassistant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	haChargeNum  = "number.charge"
	haProtSwitch = "switch.prot"
	haProtLimit  = "number.prot_limit"
	haProtSoc    = "number.prot_soc"
)

// fakeHA is a Home Assistant answering state reads and service calls, and
// recording the calls as "service entity [value]". A failing service answers
// with the status in fail, e.g. "switch/turn_on". A call to an entity that is
// unavailable, unknown or missing is answered with success and does nothing, as
// Home Assistant does; so is a call to an entity in stuck (a template switch that
// does not follow).
type fakeHA struct {
	mu     sync.Mutex
	states map[string]*haEntity
	calls  []string
	fail   map[string]int
	stuck  map[string]bool
}

type haEntity struct {
	state string
	attrs map[string]any
}

func newFakeHA() *fakeHA {
	number := func(state string, lower, upper, step float64) *haEntity {
		return &haEntity{state, map[string]any{"min": lower, "max": upper, "step": step}}
	}

	return &fakeHA{
		fail: make(map[string]int),
		states: map[string]*haEntity{
			haChargeNum: number("0", 0, 6250, 10),
			// as on the live system
			haProtSwitch: {"off", map[string]any{}},
			haProtLimit:  number("20000", 500, 20000, 100),
			haProtSoc:    number("20", 20, 100, 1),
		},
	}
}

// fakeConnection returns a guarded connection to the fake Home Assistant
func fakeConnection(ha *fakeHA) *homeassistant.Connection {
	conn, err := homeassistant.NewConnection(util.NewLogger("test"), homeassistant.SupervisorURI, "", false)
	if err != nil {
		panic(err)
	}
	conn.Client.Transport = ha
	guardHA(conn, util.NewLogger("test"))

	return conn
}

func (f *fakeHA) set(entity, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.states[entity].state = state
}

func (f *fakeHA) get(entity string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.states[entity].state
}

// take returns the calls since the last take
func (f *fakeHA) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	calls := f.calls
	f.calls = nil

	return calls
}

func (f *fakeHA) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	reply := func(code int, body string) (*http.Response, error) {
		return &http.Response{
			StatusCode: code,
			Status:     fmt.Sprintf("%d %s", code, http.StatusText(code)),
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}

	path := strings.TrimPrefix(req.URL.Path, "/core")

	if id, ok := strings.CutPrefix(path, "/api/states/"); ok && req.Method == http.MethodGet {
		e, ok := f.states[id]
		if !ok {
			return reply(http.StatusNotFound, `{"message":"Entity not found."}`)
		}

		b, _ := json.Marshal(map[string]any{"entity_id": id, "state": e.state, "attributes": e.attrs})

		return reply(http.StatusOK, string(b))
	}

	service, ok := strings.CutPrefix(path, "/api/services/")
	if !ok || req.Method != http.MethodPost {
		return reply(http.StatusNotFound, "")
	}

	domain, name, _ := strings.Cut(service, "/")

	var data map[string]any
	if err := json.NewDecoder(req.Body).Decode(&data); err != nil {
		return reply(http.StatusBadRequest, err.Error())
	}

	id, _ := data["entity_id"].(string)
	call := name + " " + id
	if v, ok := data["value"]; ok {
		call += " " + fmt.Sprint(v)
	}
	f.calls = append(f.calls, call)

	if code := f.fail[domain+"/"+name]; code != 0 {
		return reply(code, "500 Internal Server Error\n\nServer got itself in trouble")
	}

	e, ok := f.states[id]
	if !ok || e.state == "unavailable" || e.state == "unknown" || f.stuck[id] {
		return reply(http.StatusOK, "[]")
	}

	switch name {
	case "turn_on":
		e.state = "on"
	case "turn_off":
		e.state = "off"
	case "set_value":
		e.state = strconv.FormatFloat(data["value"].(float64), 'f', -1, 64)
	}

	return reply(http.StatusOK, "[]")
}

// newOmni returns a scenario with the battery type Marstek set up against a fake
// Home Assistant: the grid charge power a number, the peak shaving of Omnibattery a
// switch and two numbers. The clock stands still at the start of a window, so the
// allowed power is the limit until a test moves it.
func newOmni(t *testing.T) (*scenario, *fakeHA) {
	t.Helper()

	sc := newScenario(t)
	sc.site.lms().socChargeEnabled = false // discharge only, tests of charging turn it on

	s := sc.site.peak()
	s.batteryType = batteryTypeMarstek
	s.chargeEntity = haChargeNum

	return sc, sc.ha
}

// newBattery is newOmni or newByd
func newBattery(t *testing.T, typ string) (*scenario, *fakeHA) {
	t.Helper()

	if typ == batteryTypeBYD {
		return newByd(t)
	}

	return newOmni(t)
}

// forBatteryTypes runs the test for both battery types
func forBatteryTypes(t *testing.T, test func(t *testing.T, typ string)) {
	t.Helper()

	for _, typ := range []string{batteryTypeMarstek, batteryTypeBYD} {
		t.Run(typ, func(t *testing.T) { test(t, typ) })
	}
}

func otherType(typ string) string {
	if typ == batteryTypeBYD {
		return batteryTypeMarstek
	}

	return batteryTypeBYD
}

// mockClock returns the clock of the scenario
func mockClock(sc *scenario) *clock.Mock {
	return sc.site.peak().clock.(*clock.Mock)
}

// protOn are the calls turning Omnibattery's peak shaving on
func protOn(soc, limit string) []string {
	return []string{
		"set_value " + haProtLimit + " " + limit,
		"set_value " + haProtSoc + " " + soc,
		"turn_on " + haProtSwitch,
	}
}

// withoutProt returns the calls not meant for Omnibattery's peak shaving
func withoutProt(calls []string) []string {
	var res []string
	for _, c := range calls {
		if !strings.Contains(c, "prot") {
			res = append(res, c)
		}
	}

	return res
}

// charging runs the first cycle of grid charging: the power, evcc's battery mode, then
// the peak shaving
func charging(t *testing.T, typ string) (*scenario, *fakeHA) {
	t.Helper()

	sc, ha := newBattery(t, typ)
	sc.site.lms().socChargeEnabled = true

	require.True(t, sc.cycle(20, 1000, 0))
	require.Equal(t, append([]string{
		"set_value " + haChargeNum + " 4000",
	}, protOn("30", "5000")...), ha.take())
	require.Equal(t, api.BatteryCharge, sc.mode())
	require.True(t, sc.site.peak().protOwned)

	return sc, ha
}

// protecting runs the first cycle of a peak below the reserve, only the
// controller's peak shaving is on afterwards
func protecting(t *testing.T, typ string) (*scenario, *fakeHA) {
	t.Helper()

	sc, ha := newBattery(t, typ)

	sc.cycle(25, 8000, 0)
	require.Equal(t, protOn("30", "5000"), ha.take())
	require.True(t, sc.site.peak().protOwned)

	return sc, ha
}

// TestOmniProtectionOn verifies the table row "normal": peak shaving on turns the
// peak shaving of the controller on with the reserve as threshold and the allowed
// power of the window as limit, and nothing else
func TestOmniProtectionOn(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		sc, ha := protecting(t, typ)

		assert.Equal(t, "on", ha.get(haProtSwitch))
		assert.Equal(t, "30", ha.get(haProtSoc))
		assert.Equal(t, "5000", ha.get(haProtLimit))
		assert.Equal(t, api.BatteryNormal, sc.mode())
		assert.Equal(t, 3000.0, val(sc.peak), "the setpoint is shown, not written")

		// stored, so a restart still knows evcc turned it on
		owned, err := settings.Bool(keys.PeakShavingProtOwned)
		require.NoError(t, err)
		assert.True(t, owned)

		// the next cycles write nothing while Home Assistant shows the values,
		// also above the reserve
		for _, soc := range []float64{25, 25, 25, 50} {
			sc.cycle(soc, 8000, 0)
			assert.Empty(t, ha.take(), "soc %.0f", soc)
		}
		assert.Equal(t, "on", ha.get(haProtSwitch))
	})
}

// TestOmniProtectionLimitFollowsWindow verifies that the limit is the allowed
// power of the window, rounded down to the step of the entity, written right away
// when it falls and only from minOmniLimitRise when it rises
func TestOmniProtectionLimitFollowsWindow(t *testing.T) {
	sc, ha := protecting(t, batteryTypeMarstek)
	clk := mockClock(sc)

	// a draw above the limit lowers the allowed power
	for range 10 {
		clk.Add(30 * time.Second)
		sc.cycle(25, 8000, 0)
	}

	allowed := sc.site.peak().window.Allowed
	require.Less(t, allowed, 4900.0)

	want := math.Floor(allowed/100) * 100
	assert.Equal(t, strconv.FormatFloat(want, 'f', -1, 64), ha.get(haProtLimit))

	for _, c := range ha.take() {
		assert.Contains(t, c, "set_value "+haProtLimit)
	}

	// a limit in the entity above the allowed power is corrected right away, the
	// peak has to stay covered
	ha.set(haProtLimit, strconv.FormatFloat(want+100, 'f', -1, 64))
	sc.cycle(25, 8000, 0)
	assert.Equal(t, []string{"set_value " + haProtLimit + " " + strconv.FormatFloat(want, 'f', -1, 64)}, ha.take())

	// one below it only once the allowed power is minOmniLimitRise higher
	ha.set(haProtLimit, strconv.FormatFloat(want-400, 'f', -1, 64))
	sc.cycle(25, 8000, 0)
	assert.Empty(t, ha.take())

	ha.set(haProtLimit, strconv.FormatFloat(want-600, 'f', -1, 64))
	sc.cycle(25, 8000, 0)
	assert.Equal(t, []string{"set_value " + haProtLimit + " " + strconv.FormatFloat(want, 'f', -1, 64)}, ha.take())
}

// TestOmniProtectionLimitRounding verifies the limit written for an entity: an
// allowed power below the entity's minimum writes the minimum (Omnibattery takes
// no lower limit), an entity without a step gets whole watts, rounded down
func TestOmniProtectionLimitRounding(t *testing.T) {
	tc := []struct {
		name   string
		entity string
		attrs  map[string]any // nil: the entity of the scenario
		watts  float64
		want   string
	}{
		{"below the minimum", haProtLimit, nil, 120, "500"},
		{"never 0", "number.limit_min0", map[string]any{"min": 0.0, "max": 20000.0, "step": 1.0}, 0, "100"},
		{"without a step", "number.limit_nostep", map[string]any{"min": 500.0, "max": 20000.0, "step": 0.0}, 4733.8, "4733"},
	}

	for _, tc := range tc {
		t.Run(tc.name, func(t *testing.T) {
			sc, ha := newOmni(t)
			conn := sc.site.peak().conn

			if tc.attrs != nil {
				ha.mu.Lock()
				ha.states[tc.entity] = &haEntity{"20000", tc.attrs}
				ha.mu.Unlock()
			}

			require.True(t, sc.site.omniWriteLimit(conn, tc.entity, tc.watts, "", true, false))
			assert.Equal(t, []string{"set_value " + tc.entity + " " + tc.want}, ha.take())
			assert.Equal(t, tc.want, ha.get(tc.entity), "the entity follows")
		})
	}
}

// TestOmniLimitRiseNeedsDemand verifies that a rising limit is only written once
// the demand comes within omniRiseMargin of the limit in the entity, a falling
// one right away, for both battery types
func TestOmniLimitRiseNeedsDemand(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		sc, ha := newBattery(t, typ)
		s := sc.site.peak()
		conn := s.conn

		// the sign of life of the quarter hour is written (BYD), not part of this
		require.True(t, sc.site.omniWriteLimit(conn, haProtLimit, 3000, "", true, false))
		ha.take()

		demand := func(w float64, lost bool) {
			s.mu.Lock()
			s.demand, s.metersLost = w, lost
			s.mu.Unlock()
		}

		// far below the limit in the entity: the rise changes nothing, not written
		demand(500, false)
		require.True(t, sc.site.omniWriteLimit(conn, haProtLimit, 5000, "", true, false))
		assert.Empty(t, ha.take())
		assert.Equal(t, "3000", ha.get(haProtLimit))

		// written without the gate (shutdown) and without meter values
		require.True(t, sc.site.omniWriteLimit(conn, haProtLimit, 5000, "", false, false))
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
		ha.set(haProtLimit, "3000")
		demand(500, true)
		require.True(t, sc.site.omniWriteLimit(conn, haProtLimit, 5000, "", true, false))
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())

		// near the limit in the entity: written
		ha.set(haProtLimit, "3000")
		demand(1000, false)
		require.True(t, sc.site.omniWriteLimit(conn, haProtLimit, 5000, "", true, false))
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())

		// a falling limit right away, whatever the demand
		demand(0, false)
		require.True(t, sc.site.omniWriteLimit(conn, haProtLimit, 4000, "", true, false))
		assert.Equal(t, []string{"set_value " + haProtLimit + " 4000"}, ha.take())
	})
}

// TestOmniLimitBasis verifies the log explains a limit that differs from the
// peak limit set
func TestOmniLimitBasis(t *testing.T) {
	for _, tc := range []struct {
		basis limitBasis
		want  string
	}{
		{limitBasisWindow, "allowed for the rest of the 15 min window, peak limit 3000W"},
		{limitBasisNoWindow, "no window, peak limit 3000W"},
		{limitBasisHA, "15 min window in Home Assistant, peak limit 3000W"},
		{limitBasisSwitch, "window switch not as set, peak limit 3000W"},
	} {
		assert.Equal(t, tc.want, omniLimitBasis(tc.basis, 3000))
	}
}

// TestOmniProtectionLimitNotReadable verifies that a limit entity that cannot be
// read (gone, unavailable, unknown) is not written, its minimum is unknown: the
// step fails, the switch waits and the next cycle tries again
func TestOmniProtectionLimitNotReadable(t *testing.T) {
	tc := []struct {
		name    string
		lose    func(ha *fakeHA)
		restore func(ha *fakeHA)
	}{
		{"gone", func(ha *fakeHA) {
			ha.mu.Lock()
			defer ha.mu.Unlock()
			delete(ha.states, haProtLimit)
		}, func(ha *fakeHA) {
			ha.mu.Lock()
			defer ha.mu.Unlock()
			ha.states[haProtLimit] = &haEntity{"20000", map[string]any{"min": 500.0, "max": 20000.0, "step": 100.0}}
		}},
		{"unavailable", func(ha *fakeHA) { ha.set(haProtLimit, "unavailable") }, func(ha *fakeHA) { ha.set(haProtLimit, "20000") }},
		{"unknown", func(ha *fakeHA) { ha.set(haProtLimit, "unknown") }, func(ha *fakeHA) { ha.set(haProtLimit, "20000") }},
	}

	for _, tc := range tc {
		t.Run(tc.name, func(t *testing.T) {
			sc, ha := newOmni(t)
			tc.lose(ha)

			sc.cycle(25, 8000, 0)
			assert.Equal(t, []string{"set_value " + haProtSoc + " 30"}, ha.take(), "the threshold only, no limit and no switch")
			assert.False(t, sc.site.peak().protOwned)

			tc.restore(ha)

			sc.cycle(25, 8000, 0)
			assert.Equal(t, []string{"set_value " + haProtLimit + " 5000", "turn_on " + haProtSwitch}, ha.take())
			assert.True(t, sc.site.peak().protOwned)
		})
	}
}

// TestOmniEffectiveReserve verifies that a reserve below Omnibattery's lowest
// threshold, e.g. from a battery profile, counts as that threshold everywhere:
// evcc's state of the reserve, the optimizer, Omnibattery and the ui agree; the
// value set stays stored for BYD
func TestOmniEffectiveReserve(t *testing.T) {
	sc, ha := newOmni(t)
	sc.site.peak().reserve = 15

	sc.cycle(18, 3000, 0)
	assert.True(t, sc.site.peakShavingActive(), "18 % is below the effective 20 %")
	assert.Equal(t, "20", ha.get(haProtSoc))

	on, _, reserve := sc.site.peakShavingConfigured()
	assert.True(t, on)
	assert.Equal(t, 20.0, reserve)

	// the ui and the api show the reserve in effect, the value set stays stored
	pub := make(chan util.Param, 1000)
	sc.site.valueChan = pub
	reservePublished := func() any {
		var v any
		for {
			select {
			case p := <-pub:
				if p.Key == keys.PeakShavingReserve {
					v = p.Val
				}
			default:
				return v
			}
		}
	}

	assert.Equal(t, 20.0, sc.site.GetPeakShavingReserve())
	sc.site.publishPeakSettings()
	assert.Equal(t, 20.0, reservePublished())

	require.NoError(t, sc.site.SetPeakShavingReserve(12))
	assert.Equal(t, 20.0, reservePublished())
	assert.Equal(t, 20.0, sc.site.GetPeakShavingReserve())

	// BYD keeps the reserve as set
	require.NoError(t, sc.site.SetPeakShavingBatteryType(batteryTypeBYD))
	assert.Equal(t, 12.0, reservePublished(), "published again with the type")
	assert.Equal(t, 12.0, sc.site.GetPeakShavingReserve())
}

// TestOmniProtectionThreshold verifies the soc threshold: the reserve, rounded up to
// the step of the entity, for Marstek at least 20 %
func TestOmniProtectionThreshold(t *testing.T) {
	for _, tc := range []struct {
		typ     string
		reserve float64
		want    string
	}{
		{batteryTypeMarstek, 15, "20"},
		{batteryTypeMarstek, 11, "20"},
		{batteryTypeMarstek, 20, "20"},
		{batteryTypeMarstek, 45, "45"},
		{batteryTypeMarstek, 32.5, "33"},
		{batteryTypeBYD, 10, "10"},
		{batteryTypeBYD, 32.5, "33"},
	} {
		t.Run(fmt.Sprint(tc.typ, " ", tc.reserve), func(t *testing.T) {
			sc, ha := newBattery(t, tc.typ)
			sc.site.peak().reserve = tc.reserve

			sc.cycle(50, 3000, 0)
			assert.Equal(t, tc.want, ha.get(haProtSoc))
		})
	}
}

// TestOmniProtectionOrder verifies that limit and threshold are written before the
// switch, which waits until both landed
func TestOmniProtectionOrder(t *testing.T) {
	sc, ha := newOmni(t)

	// both fail: no switch
	ha.fail["number/set_value"] = http.StatusInternalServerError
	sc.cycle(25, 8000, 0)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000", "set_value " + haProtSoc + " 30"}, ha.take())
	assert.False(t, sc.site.peak().protOwned)

	// the next cycle starts again
	delete(ha.fail, "number/set_value")
	sc.cycle(25, 8000, 0)
	assert.Equal(t, protOn("30", "5000"), ha.take())

	// the limit fails: no switch, an already running one stays
	ha.set(haProtSwitch, "off")
	ha.set(haProtLimit, "20000")
	ha.fail["number/set_value"] = http.StatusInternalServerError
	sc.cycle(25, 8000, 0)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
}

// TestOmniThresholdFailureKeepsLimit verifies that a soc threshold entity that fails does not
// keep the limit from the controller: it is the sign of life, without it the controller stops
// covering peaks. The failure stays visible, and the switch is not turned on with an old threshold.
func TestOmniThresholdFailureKeepsLimit(t *testing.T) {
	failures := map[string]func(sc *scenario, ha *fakeHA){
		"unavailable": func(_ *scenario, ha *fakeHA) { ha.set(haProtSoc, "unavailable") },
		"no answer": func(sc *scenario, _ *fakeHA) {
			h := hangHA(sc)
			h.entity = haProtSoc
			h.hang.Store(true)
		},
	}

	for name, lose := range failures {
		t.Run(name, func(t *testing.T) {
			forBatteryTypes(t, func(t *testing.T, typ string) {
				// running: the limit is written every quarter hour all the same
				sc, ha := protecting(t, typ)
				lose(sc, ha)

				for range 3 {
					mockClock(sc).Add(peak.Window)
					sc.cycle(25, 5000, 0)
					assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
				}
				assert.Contains(t, sc.site.peak().writeErr, "peak shaving soc threshold")
				assert.False(t, sc.site.peakStatusNow().StorageOk, "shown in the status")
				assert.True(t, sc.site.peak().protOwned)

				// starting: the switch waits for the threshold
				sc, ha = newBattery(t, typ)
				lose(sc, ha)

				sc.cycle(25, 8000, 0)
				assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
				assert.False(t, sc.site.peak().protOwned)
			})
		})
	}
}

// TestOmniBelowReserveStaysAutomatic is the regression test for the failure of
// 10 October: below the reserve evcc held the battery, so it stood still and did not
// even charge from the pv surplus. The battery mode stays normal and no power is written,
// whatever the soc and the grid power are.
func TestOmniBelowReserveStaysAutomatic(t *testing.T) {
	sc, ha := newOmni(t)

	var all []string
	for _, soc := range []float64{29, 25, 10, 5} {
		for _, grid := range []float64{8000, 3000, 0, -2000} {
			sc.cycle(soc, grid, 0)
			all = append(all, ha.take()...)
		}
	}

	assert.NotEmpty(t, all)
	assert.Empty(t, withoutProt(all), "only the peak shaving is written")

	assert.Equal(t, "on", ha.get(haProtSwitch))
	assert.Equal(t, api.BatteryNormal, sc.mode())
}

// TestOmniBatteryModes verifies that grid charging and holding are evcc's battery mode, as
// with BYD: the mode reaches the battery (there its scripts set the request of the
// controller), the fork writes the charge power only, before the mode
func TestOmniBatteryModes(t *testing.T) {
	sc, ha := charging(t, batteryTypeMarstek)
	assert.Equal(t, []api.BatteryMode{api.BatteryCharge}, sc.applied())

	for range 3 {
		sc.cycle(20, 1000, 0)
	}
	assert.Empty(t, ha.take(), "written once while Home Assistant shows it")

	// the room below the peak limit changes
	require.True(t, sc.cycle(20, 2000, 0))
	assert.Equal(t, []string{"set_value " + haChargeNum + " 3000"}, ha.take())

	require.False(t, sc.cycle(90, 1000, 0))
	assert.Equal(t, []string{"set_value " + haChargeNum + " 0"}, withoutProt(ha.take()))
	assert.Equal(t, []api.BatteryMode{api.BatteryCharge, api.BatteryNormal}, sc.applied())
}

// TestBatteryModeOnStart verifies that the first cycle after a start requests normal, for both
// types: a request left by a crash would otherwise stay until evcc's next change of the mode
func TestBatteryModeOnStart(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		sc, _ := newBattery(t, typ)
		sc.site.batteryMode = api.BatteryUnknown

		sc.cycle(50, 1000, 0) // above the reserve, nothing to charge
		assert.Equal(t, []api.BatteryMode{api.BatteryNormal}, sc.applied())
		assert.Equal(t, api.BatteryNormal, sc.mode())

		sc.cycle(50, 1000, 0)
		assert.Len(t, sc.applied(), 1, "once")
	})

	t.Run("write fails", func(t *testing.T) {
		sc, _ := newOmni(t)
		sc.site.batteryMode = api.BatteryUnknown
		bat := sc.site.batteryMeters[0].Instance().(*scenarioBattery)

		bat.err = errors.New("timeout")
		sc.cycle(50, 1000, 0)
		assert.Empty(t, sc.applied())

		bat.err = nil
		sc.cycle(50, 1000, 0)
		assert.Equal(t, []api.BatteryMode{api.BatteryNormal}, sc.applied(), "written again")
	})

	t.Run("no controller", func(t *testing.T) {
		sc, _ := newOmni(t)
		sc.site.peak().enabled = false
		sc.site.peak().protLimit = ""
		sc.site.batteryMode = api.BatteryUnknown

		sc.cycle(50, 1000, 0)
		assert.Empty(t, sc.applied(), "as evcc")
	})
}

// TestOmniOptimizerHoldKeepsThreshold verifies that the optimizer's hold reaches the
// battery as its mode: the threshold stays the reserve, nothing is kept to restore
func TestOmniOptimizerHoldKeepsThreshold(t *testing.T) {
	freshSettings(t)
	sc, ha := newOmni(t)
	holdOptimizer(t, sc.site)
	enableAutomatic(t)
	sc.suggest(api.BatteryHoldDischarge.String())
	ha.set(haProtSoc, "30")

	sc.cycle(50, 3000, 0)
	assert.Equal(t, []api.BatteryMode{api.BatteryHoldDischarge}, sc.applied())
	assert.Equal(t, "30", ha.get(haProtSoc), "no threshold of 100 %")
	assert.Equal(t, "on", ha.get(haProtSwitch))
	assert.Zero(t, sc.site.peak().holdSoc)

	sc.suggest(api.BatteryNormal.String())
	sc.cycle(50, 3000, 0)
	assert.Equal(t, api.BatteryNormal, sc.mode())
	assert.Equal(t, "30", ha.get(haProtSoc))
}

// TestOmniLimitSignOfLife verifies the limit as sign of life of evcc: once per quarter
// hour, also with the same value and without peak shaving. The controller takes the
// time of the last write, not a change of the value.
func TestOmniLimitSignOfLife(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		sc, ha := protecting(t, typ)
		clk := mockClock(sc)

		clk.Add(14 * time.Minute)
		sc.site.updateBatteryModePeakAware(false, false, sc.rate)
		assert.Empty(t, ha.take())

		clk.Add(time.Minute)
		sc.site.updateBatteryModePeakAware(false, false, sc.rate)
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
		sc.site.updateBatteryModePeakAware(false, false, sc.rate)
		assert.Empty(t, ha.take(), "once")

		// without peak shaving as well, the switch goes off
		require.NoError(t, sc.site.SetPeakShaving(false))
		assert.Equal(t, []string{"turn_off " + haProtSwitch}, ha.take())
		clk.Add(peak.Window)
		sc.site.applyOmni()
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
		sc.site.applyOmni()
		assert.Empty(t, ha.take())
	})
}

// TestOmniGridChargeEndZeroFails verifies that a charge power that cannot be set to
// zero is tried again in the next cycle; the battery mode is normal already
func TestOmniGridChargeEndZeroFails(t *testing.T) {
	sc, ha := charging(t, batteryTypeMarstek)

	ha.fail["number/set_value"] = http.StatusInternalServerError
	assert.False(t, sc.cycle(90, 1000, 0))
	assert.Equal(t, []string{"set_value " + haChargeNum + " 0"}, ha.take())
	assert.Equal(t, "4000", ha.get(haChargeNum))
	assert.Equal(t, api.BatteryNormal, sc.mode())

	delete(ha.fail, "number/set_value")
	assert.False(t, sc.cycle(90, 1000, 0))
	assert.Equal(t, []string{"set_value " + haChargeNum + " 0"}, ha.take())
}

// TestOmniGridChargeWithoutChargeEntity verifies that grid charging without a charge
// power entity is switched on and off by the battery mode alone
func TestOmniGridChargeWithoutChargeEntity(t *testing.T) {
	sc, ha := newOmni(t)
	sc.site.lms().socChargeEnabled = true

	sc.site.peak().chargeEntity = ""

	assert.True(t, sc.cycle(20, 1000, 0))
	assert.True(t, sc.cycle(20, 1000, 0))
	assert.Empty(t, withoutProt(ha.take()))
	assert.Equal(t, []api.BatteryMode{api.BatteryCharge}, sc.applied())
}

// TestOmniCorrectsHandChange verifies that a value changed by hand
// while evcc controls is corrected in the next cycle
func TestOmniCorrectsHandChange(t *testing.T) {
	sc, ha := charging(t, batteryTypeMarstek)

	ha.set(haChargeNum, "100")
	sc.cycle(20, 1000, 0)
	assert.Equal(t, []string{"set_value " + haChargeNum + " 4000"}, ha.take())

	// Omnibattery's peak shaving
	ha.set(haProtSwitch, "off")
	ha.set(haProtSoc, "50")
	ha.set(haProtLimit, "9000")
	sc.cycle(20, 1000, 0)
	assert.Equal(t, protOn("30", "5000"), ha.take())
}

// TestOmniProtectionLeavesSwitchWhenNotOwned verifies that Omnibattery's peak
// shaving switched on by hand is left alone while evcc's peak shaving is off. Once
// evcc drove it with its values, evcc owns it and turns it off afterwards, its
// last limit would otherwise stay in place.
func TestOmniProtectionLeavesSwitchWhenNotOwned(t *testing.T) {
	t.Run("peak shaving off", func(t *testing.T) {
		sc, ha := newOmni(t)
		ha.set(haProtSwitch, "on")
		sc.site.peak().enabled = false

		for range 3 {
			sc.cycle(25, 8000, 0)
		}
		require.NoError(t, sc.site.SetPeakShaving(false))
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take(), "the sign of life only")
		assert.Equal(t, "on", ha.get(haProtSwitch))
	})

	t.Run("peak shaving on, then off", func(t *testing.T) {
		sc, ha := newOmni(t)
		ha.set(haProtSwitch, "on")

		sc.cycle(25, 8000, 0)
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000", "set_value " + haProtSoc + " 30"}, ha.take(), "no turn_on")
		assert.True(t, sc.site.peak().protOwned, "evcc drives it now")

		require.NoError(t, sc.site.SetPeakShaving(false))
		sc.cycle(25, 8000, 0)
		assert.Equal(t, []string{"turn_off " + haProtSwitch}, ha.take())
		assert.Equal(t, "off", ha.get(haProtSwitch))
	})
}

// TestOmniChangeRefusedWhenNotReleased verifies that the peak
// shaving entities and the battery type are kept while what evcc holds
// cannot be released: the battery would otherwise stay held with nothing left to
// release it
func TestOmniChangeRefusedWhenNotReleased(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		for _, tc := range []struct {
			name   string
			setup  func(t *testing.T, typ string) (*scenario, *fakeHA)
			fail   string // the service that fails
			change func(site *Site) error
			kept   func(site *Site) bool
			owned  func(site *Site) bool // what is still held
		}{
			{"peak shaving switch replaced", protecting, "switch/turn_off",
				func(site *Site) error { return site.SetPeakShavingProtSwitch("switch.other") },
				func(site *Site) bool { return site.GetPeakShavingProtSwitch() == haProtSwitch }, protOwned},
			{"peak shaving switch removed", protecting, "switch/turn_off",
				func(site *Site) error { return site.SetPeakShavingProtSwitch("") },
				func(site *Site) bool { return site.GetPeakShavingProtSwitch() == haProtSwitch }, protOwned},
			{"peak shaving limit removed", protecting, "switch/turn_off",
				func(site *Site) error { return site.SetPeakShavingProtLimit("") },
				func(site *Site) bool { return site.GetPeakShavingProtLimit() == haProtLimit }, protOwned},
			{"peak shaving soc removed", protecting, "switch/turn_off",
				func(site *Site) error { return site.SetPeakShavingProtSoc("") },
				func(site *Site) bool { return site.GetPeakShavingProtSoc() == haProtSoc }, protOwned},
			{"battery type changed", protecting, "switch/turn_off",
				func(site *Site) error { return site.SetPeakShavingBatteryType(otherType(typ)) },
				func(site *Site) bool { return site.GetPeakShavingBatteryType() == typ }, protOwned},
			{"charge power replaced", charging, "number/set_value",
				func(site *Site) error { return site.SetPeakShavingChargeEntity("number.charge_other") },
				func(site *Site) bool { return site.GetPeakShavingChargeEntity() == haChargeNum }, chargeHeld},
			{"charge power removed", charging, "number/set_value",
				func(site *Site) error { return site.SetPeakShavingChargeEntity("") },
				func(site *Site) bool { return site.GetPeakShavingChargeEntity() == haChargeNum }, chargeHeld},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sc, ha := tc.setup(t, typ)

				ha.fail[tc.fail] = http.StatusInternalServerError
				require.ErrorIs(t, tc.change(sc.site), errHandBack)
				assert.True(t, tc.kept(sc.site))
				assert.True(t, tc.owned(sc.site))
				assert.True(t, sc.site.GetPeakShaving())

				// once Home Assistant takes it, the change goes through and releases
				delete(ha.fail, tc.fail)
				ha.take()
				require.NoError(t, tc.change(sc.site))
				assert.False(t, tc.owned(sc.site))
			})
		}
	})
}

// chargeHeld: the charge power still goes to the entity evcc charges with
func chargeHeld(site *Site) bool {
	return site.peak().chargeSetpoint > 0 && site.chargePowerControlled()
}

func protOwned(site *Site) bool {
	return site.peak().protOwned
}

// TestOmniTypeNeedsEntitiesWhileOn verifies that running peak shaving cannot be
// moved to a battery type lacking what it needs: it would stay on writing nothing
func TestOmniTypeNeedsEntitiesWhileOn(t *testing.T) {
	tc := []struct {
		name  string
		start string // the type before
		lack  func(s *peakState)
		to    string
	}{
		{"marstek without the peak shaving entities", batteryTypeBYD, func(s *peakState) { s.protLimit = "" }, batteryTypeMarstek},
		{"byd without the peak shaving entities", batteryTypeMarstek, func(s *peakState) { s.protSwitch = "" }, batteryTypeBYD},
	}

	for _, tc := range tc {
		t.Run(tc.name, func(t *testing.T) {
			sc, ha := newOmni(t)
			s := sc.site.peak()
			s.batteryType = tc.start
			tc.lack(s)

			require.ErrorIs(t, sc.site.SetPeakShavingBatteryType(tc.to), errProtMissing)
			assert.Equal(t, tc.start, sc.site.GetPeakShavingBatteryType())
			assert.Empty(t, ha.take())

			// with peak shaving off the type can be chosen first
			require.NoError(t, sc.site.SetPeakShaving(false))
			require.NoError(t, sc.site.SetPeakShavingBatteryType(tc.to))
		})
	}
}

// assertProtReleased checks that only Omnibattery's peak shaving was switched off
func assertProtReleased(t *testing.T, sc *scenario, ha *fakeHA) {
	t.Helper()

	assert.Equal(t, []string{"turn_off " + haProtSwitch}, ha.take())
	assert.False(t, sc.site.peak().protOwned)
	assert.Equal(t, "off", ha.get(haProtSwitch))
	assert.Equal(t, "30", ha.get(haProtSoc), "threshold and limit stay")
	assert.Equal(t, "5000", ha.get(haProtLimit))
}

// TestOmniRelease verifies the release of the controller's peak shaving when peak
// shaving is switched off, the battery type is changed or one of its entities
// goes, and that of the charge power when its entity goes
func TestOmniRelease(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		t.Run("peak shaving off", func(t *testing.T) {
			sc, ha := protecting(t, typ)
			require.NoError(t, sc.site.SetPeakShaving(false))
			assertProtReleased(t, sc, ha)

			// released once
			sc.cycle(25, 8000, 0)
			assert.Empty(t, ha.take())

			// and on again with it
			require.NoError(t, sc.site.SetPeakShaving(true))
			sc.cycle(25, 8000, 0)
			assert.Equal(t, []string{"turn_on " + haProtSwitch}, ha.take())
		})

		for name, end := range map[string]func(site *Site){
			"off in the cycle":                     func(site *Site) { site.peak().enabled = false },
			"peak shaving not configured any more": func(site *Site) { site.batteryMeters = nil },
		} {
			t.Run(name, func(t *testing.T) {
				sc, ha := protecting(t, typ)
				end(sc.site)
				sc.cycle(25, 8000, 0)
				assertProtReleased(t, sc, ha)
				assert.False(t, sc.site.peakShavingActive())
			})
		}

		t.Run("battery type changed", func(t *testing.T) {
			sc, ha := charging(t, typ)

			// the other type drives the same peak shaving through its own integration, and back
			for _, to := range []string{otherType(typ), typ} {
				require.NoError(t, sc.site.SetPeakShavingBatteryType(to))
				assertProtReleased(t, sc, ha)

				// the threshold, the limit and the charge power are still there
				sc.cycle(20, 1000, 0)
				assert.Equal(t, []string{"turn_on " + haProtSwitch}, ha.take(), to)
			}
		})

		for _, tc := range []struct {
			name   string
			remove func(site *Site) error
		}{
			{"switch removed", func(site *Site) error { return site.SetPeakShavingProtSwitch("") }},
			{"limit removed", func(site *Site) error { return site.SetPeakShavingProtLimit("") }},
			{"soc removed", func(site *Site) error { return site.SetPeakShavingProtSoc("") }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sc, ha := charging(t, typ)
				require.NoError(t, tc.remove(sc.site))
				assertProtReleased(t, sc, ha)
				assert.False(t, sc.site.GetPeakShaving(), "cannot run without it")
			})
		}

		t.Run("peak shaving entity swapped", func(t *testing.T) {
			sc, ha := protecting(t, typ)
			require.NoError(t, sc.site.SetPeakShavingProtLimit("number.other_limit"))
			assert.Empty(t, ha.take(), "limit and threshold stay, the switch is not touched")
			assert.True(t, sc.site.GetPeakShaving())
		})

		t.Run("charge power removed", func(t *testing.T) {
			sc, ha := charging(t, typ)
			require.NoError(t, sc.site.SetPeakShavingChargeEntity(""))
			assert.Equal(t, []string{"set_value " + haChargeNum + " 0"}, ha.take())
			assert.False(t, sc.site.chargePowerControlled())
			assert.Zero(t, sc.site.peak().chargeSetpoint, "overview setpoint")
			assert.True(t, sc.site.GetPeakShaving(), "peak shaving does not need it")
			assert.True(t, sc.site.peak().protOwned)
		})
	})
}

// TestPeakMetersLost verifies that the meters failing end the reserve after
// peak.MaxGap and pause grid charging, until the meters are back. The controller goes
// on with the peak limit (the one following the peak included) instead of the allowed
// power of the window, the limit stays the sign of life.
func TestPeakMetersLost(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		sc, ha := newBattery(t, typ)
		sc.site.lms().socChargeEnabled = true
		clk := mockClock(sc)
		s := sc.site.peak()

		// charging, and a window that allows less than the limit
		sc.cycle(20, 1000, 0)
		for range 3 {
			clk.Add(30 * time.Second)
			sc.cycle(20, 1000, 0)
		}

		// a limit far below the allowed power is raised to it, the demand near it
		ha.set(haProtLimit, "4000")
		clk.Add(30 * time.Second)
		sc.cycle(20, 2500, 0)
		require.Greater(t, s.window.Allowed, 5100.0)
		require.Equal(t, api.BatteryCharge, sc.mode())
		require.NotEqual(t, "5000", ha.get(haProtLimit))
		require.NotEqual(t, "4000", ha.get(haProtLimit))
		ha.take()
		setpoints := len(sc.peaks)

		// the meters fail: updatePeakShaving no longer runs, the rest of the cycle does
		failed := func() bool {
			clk.Add(30 * time.Second)
			charge := sc.site.batteryGridChargeRequested(sc.rate)
			sc.site.updateBatteryModePeakAware(charge, false, sc.rate)
			return charge
		}

		// up to peak.MaxGap nothing changes
		for range 4 {
			assert.True(t, failed())
		}
		assert.Empty(t, ha.take())
		assert.True(t, sc.site.peakShavingActive())
		assert.False(t, s.metersLost)

		// beyond it: no reserve, no grid charging
		assert.False(t, failed())
		assert.Equal(t, []string{"set_value " + haChargeNum + " 0", "set_value " + haProtLimit + " 5000"}, ha.take())
		assert.Equal(t, "on", ha.get(haProtSwitch), "the controller goes on")
		assert.Equal(t, api.BatteryNormal, sc.mode())
		assert.False(t, sc.site.peakShavingActive())
		assert.True(t, s.metersLost)

		assert.False(t, failed())
		assert.Empty(t, ha.take())

		// still the sign of life, not with the allowed power of the window
		ha.set(haProtLimit, "0")
		assert.False(t, failed())
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())

		// the meters are back
		clk.Add(30 * time.Second)
		sc.cycle(20, 1000, 0)
		assert.Contains(t, ha.take(), "set_value "+haChargeNum+" 4000")
		assert.Equal(t, api.BatteryCharge, sc.mode())
		assert.Len(t, sc.peaks, setpoints+1, "no setpoint without meters")
		assert.False(t, s.metersLost)
		assert.True(t, sc.site.peakShavingActive())

		// the window's limit again; a rise is written once it is minOmniLimitRise above
		// and the demand near the limit in the entity, see TestOmniLimitRiseNeedsDemand
		assert.Equal(t, "5000", ha.get(haProtLimit), "1000 W demand, far below")
		clk.Add(30 * time.Second)
		sc.cycle(20, 3500, 0)
		step := ha.states[haProtLimit].attrs["step"].(float64)
		want := math.Floor(s.window.Allowed/step) * step
		if want < 5000+minOmniLimitRise {
			want = 5000
		}
		assert.Equal(t, strconv.FormatFloat(want, 'f', -1, 64), ha.get(haProtLimit))
	})
}

// TestOmniReleaseAfterRestart verifies that a restart in the middle of a control
// still releases: the type, the entities and what evcc turned on are stored
func TestOmniReleaseAfterRestart(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		// the restart reads every stored key: none another test left behind
		freshSettings(t)
		sc, ha := protecting(t, typ) // stores the mark of the switch
		ha.set(haChargeNum, "3000")

		// what the api stored; a new site reads it back
		settings.SetString(keys.PeakShavingBatteryType, typ)
		settings.SetString(keys.PeakShavingChargeEntity, haChargeNum)
		settings.SetString(keys.PeakShavingProtSwitch, haProtSwitch)
		settings.SetString(keys.PeakShavingProtLimit, haProtLimit)
		settings.SetString(keys.PeakShavingProtSoc, haProtSoc)
		settings.SetBool(keys.PeakShaving, false)

		again := newScenario(t)
		again.site.lms().socChargeEnabled = false
		again.site.custom.peak.conn = sc.site.peak().conn
		again.site.restorePeakSettings()

		assert.Equal(t, typ, again.site.GetPeakShavingBatteryType())
		assert.Equal(t, haChargeNum, again.site.GetPeakShavingChargeEntity())
		assert.True(t, again.site.peakConfigured())
		assert.True(t, again.site.peak().protOwned)
		assert.Equal(t, haProtSwitch, again.site.GetPeakShavingProtSwitch())
		assert.Equal(t, haProtLimit, again.site.GetPeakShavingProtLimit())
		assert.Equal(t, haProtSoc, again.site.GetPeakShavingProtSoc())

		for range 3 {
			again.cycle(25, 8000, 0)
		}
		assert.Equal(t, []string{
			"set_value " + haChargeNum + " 0",
			"turn_off " + haProtSwitch,
			"set_value " + haProtLimit + " 5000", // the sign of life
		}, ha.take())
		assert.False(t, again.site.peak().protOwned)
	})
}

// TestOmniEntityChecks verifies that the domain of the entities is checked when set
func TestOmniEntityChecks(t *testing.T) {
	sc, _ := newOmni(t)

	// the switches and the numbers: a wrong domain is refused, the right one taken
	for _, tc := range []struct {
		name  string
		set   func(entity string) error
		bad   string
		want  string // in the error
		good  string
		check func() string // what is stored
	}{
		{"peak shaving switch", sc.site.SetPeakShavingProtSwitch, "sensor.prot", "switch or input_boolean", "input_boolean.prot", sc.site.GetPeakShavingProtSwitch},
		{"peak shaving limit", sc.site.SetPeakShavingProtLimit, "sensor.limit", "number or input_number", "input_number.limit", sc.site.GetPeakShavingProtLimit},
		{"peak shaving soc", sc.site.SetPeakShavingProtSoc, "switch.soc", "number or input_number", "input_number.soc", sc.site.GetPeakShavingProtSoc},
	} {
		require.ErrorContains(t, tc.set(tc.bad), tc.want, tc.name)
		require.NoError(t, tc.set(tc.good), tc.name)
		assert.Equal(t, tc.good, tc.check(), tc.name)
	}
	assert.True(t, sc.site.peakConfigured(), "the swapped entities are there")

	// the battery type
	require.Error(t, sc.site.SetPeakShavingBatteryType("zendure"))
}

// TestOmniPeakShavingNeedsEntities verifies that peak shaving cannot be turned on
// without the three entities of the controller's peak shaving, and that the charge
// power is not needed
func TestOmniPeakShavingNeedsEntities(t *testing.T) {
	forBatteryTypes(t, func(t *testing.T, typ string) {
		sc, _ := newBattery(t, typ)
		s := sc.site.peak()
		s.enabled = false
		s.chargeEntity = ""

		for name, entity := range map[string]*string{"switch": &s.protSwitch, "limit": &s.protLimit, "soc": &s.protSoc} {
			before := *entity
			*entity = ""
			require.ErrorIs(t, sc.site.SetPeakShaving(true), errProtMissing, name)
			*entity = before
		}

		require.NoError(t, sc.site.SetPeakShaving(true), "without the charge power")
	})
}

// TestOmniErrorLogged verifies that a rejected write is logged once with the
// answer of Home Assistant and its hint
func TestOmniErrorLogged(t *testing.T) {
	sc, ha := newOmni(t)

	var buf strings.Builder
	sc.site.log = testLogger(&buf)

	ha.fail["switch/turn_on"] = http.StatusInternalServerError
	for range 5 {
		sc.cycle(25, 8000, 0)
	}

	assert.Equal(t, 1, strings.Count(buf.String(), "ERROR"), buf.String())
	assert.Contains(t, buf.String(), "Server got itself in trouble")
	assert.Contains(t, buf.String(), "(details in the Home Assistant log)")
}

// TestOmniNoHysteresis verifies that the reserve has no soc band for the battery
// type Marstek: evcc's state of the reserve changes exactly at the reserve, as
// Omnibattery's threshold does. BYD keeps the 2 % of the integration.
func TestOmniNoHysteresis(t *testing.T) {
	type step struct {
		soc    float64
		active bool
	}

	for typ, steps := range map[string][]step{
		batteryTypeMarstek: {{31, false}, {30, true}, {30.1, false}, {29, true}, {31, false}},
		batteryTypeBYD: {
			{31, false},  // in the band from above: free
			{30, true},   // drops to the reserve
			{31, true},   // within the band
			{31.9, true}, // still inside
			{32, false},  // band left: free again
			{31, false},  // stays free above the reserve
			{29.9, true}, // below again
		},
	} {
		t.Run(typ, func(t *testing.T) {
			sc, _ := newBattery(t, typ)

			for _, st := range steps {
				want := peak.DefaultFreeValue
				if st.active {
					want = 3000
				}

				sc.cycle(st.soc, 8000, 0)
				assert.Equal(t, st.active, sc.site.peakShavingActive(), "soc %.1f", st.soc)
				assert.Equal(t, want, val(sc.peak), "setpoint, soc %.1f", st.soc)
			}
		})
	}
}

// TestOmniNotAvailableKeepsHold verifies that nothing is written to an entity that
// is not available or unknown and that what evcc holds stays held: Home Assistant
// answers such a call with success and does nothing, the battery would stay in
// grid charging with nothing left to release it.
func TestOmniNotAvailableKeepsHold(t *testing.T) {
	for _, state := range []string{"unavailable", "unknown"} {
		t.Run("charge power "+state, func(t *testing.T) {
			sc, ha := charging(t, batteryTypeMarstek)
			ha.set(haChargeNum, state)

			// the charge ends: the power cannot be read
			for range 2 {
				assert.False(t, sc.cycle(90, 1000, 0))
				assert.Empty(t, ha.take(), "no call")
				assert.Equal(t, api.BatteryNormal, sc.mode())
			}

			// back: released
			ha.set(haChargeNum, "4000")
			assert.False(t, sc.cycle(90, 1000, 0))
			assert.Equal(t, []string{"set_value " + haChargeNum + " 0"}, ha.take())
		})

		t.Run("peak shaving switch "+state, func(t *testing.T) {
			sc, ha := protecting(t, batteryTypeMarstek)
			ha.set(haProtSwitch, state)

			require.NoError(t, sc.site.SetPeakShaving(false))
			assert.Empty(t, ha.take(), "no call to the switch")
			assert.True(t, sc.site.peak().protOwned, "still held")

			ha.set(haProtSwitch, "on")
			sc.cycle(25, 8000, 0)
			assertProtReleased(t, sc, ha)
		})

		t.Run("number "+state, func(t *testing.T) {
			sc, ha := newOmni(t)
			ha.set(haChargeNum, state)

			set, err := sc.site.numberSetter(haChargeNum, true)
			require.NoError(t, err)

			assert.ErrorIs(t, set(1000), api.ErrNotAvailable)
			assert.Empty(t, ha.take(), "nothing written")
		})
	}
}

// forget drops the entities from Home Assistant: it answers a read with 404
func (f *fakeHA) forget(entities ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, e := range entities {
		delete(f.states, e)
	}
}

// TestOmniReleaseEntityGone verifies that a charge power entity Home Assistant does not
// know any more (deleted, renamed) counts as handed back: the read answered with 404,
// nothing is left to write. It would otherwise block the hand back on stopping.
func TestOmniReleaseEntityGone(t *testing.T) {
	t.Run("stopping", func(t *testing.T) {
		sc, ha := charging(t, batteryTypeMarstek)
		ha.set(haProtLimit, "6700")
		ha.forget(haChargeNum)

		sc.site.releasePeakOnShutdown()
		assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take(), "the limit all the same")
	})

	t.Run("battery type changed", func(t *testing.T) {
		sc, ha := charging(t, batteryTypeMarstek)
		ha.forget(haChargeNum)

		require.NoError(t, sc.site.SetPeakShavingBatteryType(batteryTypeBYD))
		assertProtReleased(t, sc, ha)
	})
}

// TestOmniWindowEnded verifies that the allowed power is that of the running
// window only: a meter failing at the end of a window leaves the window of the
// last cycle behind, and its allowed power, up to twice the limit, must not go on
// into the next one before the meters count as lost.
func TestOmniWindowEnded(t *testing.T) {
	sc, ha := newOmni(t)
	clk := mockClock(sc)

	// the last cycle of a window with little drawn: it allows more than the limit;
	// the demand near the limit, so a rise is written
	clk.Add(peak.Window - 30*time.Second)
	sc.cycle(25, 3500, 0)
	ha.take()

	s := sc.site.peak()
	s.mu.Lock()
	s.window.Allowed = 7000
	s.mu.Unlock()

	sc.site.updateBatteryModePeakAware(false, false, sc.rate)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 7000"}, ha.take(), "the running window")

	// the next window, the meters failed: the peak limit, not the old window
	clk.Add(40 * time.Second)
	sc.site.updateBatteryModePeakAware(false, false, sc.rate)
	assert.Equal(t, []string{"set_value " + haProtLimit + " 5000"}, ha.take())
	assert.Equal(t, "5000", ha.get(haProtLimit))
}
