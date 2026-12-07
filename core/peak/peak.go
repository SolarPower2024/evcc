// Package peak is the core of battery peak shaving for a demand charge: the 15 minute
// window, the grid power it allows, the battery setpoint and the reserve hysteresis.
// It knows nothing about the site, see core/site_peakshaving.go.
package peak

import (
	"math"
	"time"
)

const (
	// Window is the metering interval a demand charge is billed on
	Window = 15 * time.Minute

	// Cycle is how long a setpoint stays in place; at the end of a window it
	// reaches into the next one
	Cycle = 30 * time.Second

	// MaxGap is how old a sample may be to carry over into a new window
	MaxGap = 2 * time.Minute

	// DefaultFreeze is the minute of the window from which the allowed power no longer grows
	DefaultFreeze = 12 * time.Minute

	// DefaultCap is the allowed power at most as a multiple of the limit
	DefaultCap = 2.0

	// DefaultHysteresis is the soc band in % keeping a fluctuating soc from
	// flapping across the reserve
	DefaultHysteresis = 2.0

	// DefaultFreeValue signals the discharge controller that the battery may be
	// used without restriction, i.e. the soc is above the reserve
	DefaultFreeValue = 10000.0

	// an energy counter standing still while the grid power says this much was
	// drawn over MaxGap has stopped updating
	staleWs = 20 * 3600.0 // 20Wh

	// no grid connection draws more: a counter advancing faster is no measurement
	maxGridPower = 100e3 // W
)

// Where the energy drawn in the window comes from
const (
	SourceMeter   = "meter"   // grid meter's import counter
	SourceCircuit = "circuit" // energy counter of the main circuit's meter
	SourcePower   = "power"   // grid power of each cycle
)

// Setpoint returns the battery power needed to keep the grid draw at or below the allowed
// power. Grid and battery power are added so the result does not depend on the battery's
// own output (why: wiki fork/peak-shaving.md, Das 15-Minuten-Fenster).
func Setpoint(gridPower, batteryPower, allowed float64) float64 {
	return math.Max(0, math.Round(gridPower+batteryPower-allowed))
}

// Allowed returns the grid power that may be drawn for the rest of the window with the
// window average still ending at the limit.
func Allowed(limit, usedWs float64, elapsed time.Duration) float64 {
	budget := limit*Window.Seconds() - usedWs
	remaining := Window - elapsed

	// the part of the cycle reaching into the next window gets that window's budget
	if remaining < Cycle {
		budget += limit * (Cycle - remaining).Seconds()
		remaining = Cycle
	}

	return max(0, budget/remaining.Seconds())
}

// Reserved reports whether the battery is held back for peaks: at or below the reserve
// soc, not from reserve + hysteresis on, in between the previous state
func Reserved(prev bool, soc, reserve, hysteresis float64) bool {
	switch {
	case soc <= reserve:
		return true
	case soc >= reserve+hysteresis:
		return false
	}
	return prev
}

// Range is what a number entity accepts: values from Min to Max in steps of Step
// counted from Min. A zero Step or a Max not above Min leaves that part out.
type Range struct {
	Min, Max, Step float64
}

// Fit moves a value onto the entity's range; up rounds to the next step above (discharge
// setpoint), else below (charge power).
func (r Range) Fit(value float64, up bool) float64 {
	if r.Step > 0 {
		// the tolerance keeps float noise from moving a value already on a step
		steps := (value - r.Min) / r.Step
		if up {
			steps = math.Ceil(steps - 1e-9)
		} else {
			steps = math.Floor(steps + 1e-9)
		}
		value = r.Min + steps*r.Step
	}

	if r.Max > r.Min {
		value = min(max(value, r.Min), r.Max)
	}

	return value
}

// Unchanged reports whether writing target can be skipped because the entity already
// holds current (half a step counts as unchanged).
func (r Range) Unchanged(current, target float64) bool {
	return current == target || math.Abs(target-current) < r.Step/2
}
