package core

// Custom extension: the monthly peak from the meter of the main circuit. If the main circuit
// has a meter of its own with an energy counter, it is read every cycle: the peak window
// (peakEnergy) takes it before the grid meter's counter, and the collector "grid-peak"
// records it per 15 minute slot in a group of its own (for evcc's monthly peak, read
// through gridPeakCollector). Without such a meter nothing here runs.
// Why: wiki fork/peak-shaving.md, Energiequelle.

import (
	"errors"
	"math"
	"sync"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/circuit"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util/config"
	"github.com/spf13/cast"
)

type peakCircuitState struct {
	mu        sync.Mutex
	ref       string             // meter of the main circuit the collector records, empty = none
	collector *metrics.Collector // records the counter per slot
	reading   *float64           // counter read this cycle, valid until peakEnergy takes it
	power     *float64           // the meter's power of the same cycle, see peakGridPower
	failing   bool               // a failing read was logged
	still     standstill         // of the meter's power, see dropFrozenPeakCircuit
	stillFrom float64            // the counter when the standstill began
	frozen    bool               // the standstill was logged
	clock     clock.Clock        // for tests, nil = real time
}

func (site *Site) peakCircuit() *peakCircuitState {
	return &site.custom.peakCircuit
}

// rootCircuitMeter returns the name and the energy counter of the main circuit's
// own meter, empty and nil if the circuit has none or it has no energy
func rootCircuitMeter() (string, api.Meter) {
	root := circuit.Root()
	if root == nil {
		return "", nil
	}

	for _, dev := range config.Circuits().Devices() {
		if dev.Instance() != root {
			continue
		}

		ref := cast.ToString(dev.Config().Property("meter"))
		if ref == "" {
			return "", nil
		}

		md, err := config.Meters().ByName(ref)
		if err != nil || md.Instance() == nil {
			return "", nil
		}

		if api.HasCap[api.MeterEnergy](md.Instance()) {
			return ref, md.Instance()
		}
		return "", nil
	}

	return "", nil
}

// updatePeakCircuit reads the main circuit meter's counter and records it. Called
// every cycle before peak shaving, does nothing without such a meter.
func (site *Site) updatePeakCircuit() {
	s := site.peakCircuit()

	ref, meter := rootCircuitMeter()

	// the grid meter itself: nothing new to read, its counter is the source anyway
	if ref != "" && ref == site.Meters.GridMeterRef {
		ref, meter = "", nil
	}

	s.mu.Lock()
	s.reading, s.power = nil, nil
	prev, c := s.ref, s.collector
	s.mu.Unlock()

	if meter == nil {
		if prev != "" {
			s.mu.Lock()
			s.ref, s.collector, s.failing = "", nil, false
			s.still, s.frozen = standstill{}, false
			s.mu.Unlock()
		}
		return
	}

	// once per meter: a failing start is logged once, not every cycle
	if ref != prev {
		var err error
		if c, err = site.applyPeakCircuit(ref, prev); err != nil {
			site.log.ERROR.Printf("peak circuit: %v", err)
		}
	}

	energy, _ := api.Cap[api.MeterEnergy](meter)
	v, err := nonZeroEnergy(energy.TotalEnergy())

	// the window is metered with the circuit meter's counter and power together: the
	// grid meter's power leaves out what the counter has (an energy community)
	var power float64
	powerErr := err
	if err == nil {
		power, powerErr = meter.CurrentPower()
	}

	s.mu.Lock()
	warn, recovered := err != nil && !errors.Is(err, api.ErrNotAvailable) && !s.failing, err == nil && s.failing
	s.failing = err != nil && !errors.Is(err, api.ErrNotAvailable)
	if err == nil && powerErr == nil {
		s.reading, s.power = &v, &power
	}
	s.mu.Unlock()

	switch {
	case warn:
		site.log.WARN.Printf("peak circuit: meter %s: %v", ref, err)
	case recovered:
		site.log.INFO.Printf("peak circuit: meter %s readable again", ref)
	}

	if err != nil || c == nil {
		return
	}

	if err := c.SetEnergyMeterTotal(v); err != nil {
		site.log.ERROR.Printf("peak circuit: %v", err)
	}
}

// applyPeakCircuit starts the recording of the circuit meter ref. A meter other than the one
// recorded before starts afresh, so the difference of the counters is not taken as import.
func (site *Site) applyPeakCircuit(ref, prev string) (*metrics.Collector, error) {
	s := site.peakCircuit()

	stored, _ := settings.String(keys.GridPeakMeter)
	changed := (prev != "" && prev != ref) || (stored != "" && stored != ref)

	// the meter is taken note of whatever follows, so a failure does not repeat
	s.mu.Lock()
	s.ref, s.collector, s.failing = ref, nil, false
	s.still, s.frozen = standstill{}, false
	s.mu.Unlock()

	var c *metrics.Collector

	if db.Instance != nil {
		var opt []func(*metrics.Accumulator)
		if s.clock != nil {
			opt = append(opt, metrics.WithClock(s.clock))
		}

		var err error
		if c, err = metrics.NewCollector(metrics.GridPeak, metrics.GridPeakName, metrics.GridPeakName, opt...); err != nil {
			return nil, err
		}

		// drops the reading restored from the database
		if changed {
			if err := c.SetCapabilities(false, false); err != nil {
				return nil, err
			}
		}
	}

	settings.SetString(keys.GridPeakMeter, ref)

	s.mu.Lock()
	s.ref, s.collector, s.failing = ref, c, false
	s.mu.Unlock()

	return c, nil
}

// peakCircuitEnergy returns the counter read this cycle, ok false without one
func (site *Site) peakCircuitEnergy() (float64, bool) {
	s := site.peakCircuit()

	s.mu.Lock()
	defer s.mu.Unlock()

	v := s.reading
	s.reading = nil // only valid for the cycle it was read in

	if v == nil {
		return 0, false
	}
	return *v, true
}

// peakCircuitTolerance is how far in kWh the counter may be from what a constant power adds up
// to and still confirm it, for a counter that is late or coarse
const peakCircuitTolerance = 0.02

// dropFrozenPeakCircuit drops the circuit meter's reading of the cycle if its power stands
// still while the battery power moves, by the same rule as for the grid power (outage). The
// grid meter takes over, as for a circuit meter that cannot be read. A constant power the
// counter confirms is a reading, e.g. the 0W of an unused circuit.
func (site *Site) dropFrozenPeakCircuit(batteryPower float64) {
	p := site.peak()

	p.mu.Lock()
	now, active := p.clock.Now(), p.enabled && p.configured()
	p.mu.Unlock()

	s := site.peakCircuit()

	s.mu.Lock()
	defer s.mu.Unlock()

	// peak shaving off: nothing to report, the window is metered as before
	if !active {
		s.still, s.frozen = standstill{}, false
		return
	}

	if s.reading == nil || s.power == nil {
		return
	}

	power, energy := *s.power, *s.reading

	// the counter started over: count afresh
	if energy < s.stillFrom {
		s.still = standstill{}
	}

	moved, frozen := s.still.frozen(now, power, batteryPower)
	if s.still.since.Equal(now) {
		s.stillFrom = energy
	}

	// an import counter tells nothing about an export
	if frozen && power >= 0 {
		expected := power / 1e3 * now.Sub(s.still.since).Hours()
		frozen = math.Abs(energy-s.stillFrom-expected) > peakCircuitTolerance
	}

	if frozen {
		s.reading, s.power = nil, nil
	}

	switch {
	case frozen && !s.frozen:
		site.log.WARN.Printf("peak circuit: the power of meter %s stands still while the battery power moves%s, using the grid meter until it moves again", s.ref, standstillDetail(power, s.still.since, moved))
	case !frozen && s.frozen:
		site.log.INFO.Printf("peak circuit: the power of meter %s moves again", s.ref)
	}
	s.frozen = frozen
}

// peakGridPower is the grid power the peak window and the setpoint calculate with: the
// circuit meter's power of the cycle while the window is metered with its counter, else the
// grid power given
func (site *Site) peakGridPower(gridPower float64) float64 {
	s := site.peakCircuit()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.reading != nil && s.power != nil {
		return *s.power
	}
	return gridPower
}

// gridPeakCollector is the collector evcc's monthly peak reads: the circuit
// meter's, else the grid meter's as upstream
func (site *Site) gridPeakCollector() *metrics.Collector {
	s := site.peakCircuit()

	s.mu.Lock()
	c := s.collector
	s.mu.Unlock()

	if c != nil {
		return c
	}

	return site.collectors[site.Meters.GridMeterRef]
}
