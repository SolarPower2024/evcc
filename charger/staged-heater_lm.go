package charger

// Custom extension: what load management, pv control and the config page need of
// evcc's StagedHeater on top, see core/loadpoint_stages.go and server/http_config_custom.go.
// Why: wiki fork/switch-and-stages.md, „Heizstab in Stufen (Abschnitt 4)“.

import (
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/api/implement"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/grid"
)

// startRelay counts as off if it cannot be read at the start of evcc, which would
// else keep the whole site from running until evcc's next restart
type startRelay struct {
	api.Charger
	stage int
	read  atomic.Bool // the first reading is over, the constructor makes it
}

// Delegate implements the api.Delegator interface
func (r *startRelay) Delegate() any {
	return r.Charger
}

// Enabled implements the api.Charger interface
func (r *startRelay) Enabled() (bool, error) {
	on, err := r.Charger.Enabled()
	if first := !r.read.Swap(true); first && err != nil {
		util.NewLogger("staged-heater").WARN.Printf("stage %d: not readable at start, assumed off: %v", r.stage, err)
		return false, nil
	}
	return on, err
}

// staticPower reports that the switch does not measure, its power when on is configured
func (c *switchSocket) staticPower() bool {
	return c.standbypower < 0
}

// PowerEstimated reports that the power is an assumption, as a relay does not
// measure: the heater's own thermostat may have cut out
func (wb *StagedHeater) PowerEstimated() bool {
	return slices.ContainsFunc(wb.relays, func(r api.Charger) bool {
		s, ok := api.Cap[interface{ staticPower() bool }](r)
		return ok && s.staticPower()
	})
}

// StageStates returns each stage's switch, lowest first
func (wb *StagedHeater) StageStates() ([]bool, error) {
	res := make([]bool, len(wb.relays))
	for i, r := range wb.relays {
		on, err := r.Enabled()
		if err != nil {
			return nil, fmt.Errorf("stage %d: %w", i+1, err)
		}
		res[i] = on
	}
	return res, nil
}

// StageCurrents returns the current the stages that are on stand for on the given
// phases, and that of one stage
func (wb *StagedHeater) StageCurrents(phases int) (float64, float64) {
	wb.mu.Lock()
	defer wb.mu.Unlock()

	stage := grid.PowerToCurrent(wb.stepPower, phases)
	return float64(wb.stages()) * stage, stage
}

// StagePhaseCurrent returns the current one stage draws on its phase, if the
// heater has one stage per phase of the loadpoint
func (wb *StagedHeater) StagePhaseCurrent() (float64, bool) {
	wb.mu.Lock()
	defer wb.mu.Unlock()

	if wb.lp != nil && wb.lp.ActivePhases() != len(wb.relays) {
		return 0, false
	}
	return grid.PowerToCurrent(wb.stepPower, 1), true
}

// addStageCurrents reports the current of one stage on every phase as soon as one
// is on, if the relays do not measure currents. On every phase: evcc would take the
// phases with a current for the active ones and convert the heater's power with them.
func (wb *StagedHeater) addStageCurrents() {
	if api.HasCap[api.PhaseCurrents](wb) || !api.HasCap[api.Meter](wb) {
		return
	}

	implement.Has(wb, implement.PhaseCurrents(func() (float64, float64, float64, error) {
		current, ok := wb.StagePhaseCurrent()
		if !ok {
			return 0, 0, 0, api.ErrNotAvailable
		}

		on, err := wb.Enabled()
		switch {
		case err != nil || !on:
			return 0, 0, 0, err
		case len(wb.relays) == 1:
			return current, 0, 0, nil
		default:
			return current, current, current, nil
		}
	}))
}
