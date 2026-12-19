package circuit

// Custom extension: load management sheds loads by priority when a circuit's
// power limit is exceeded, so over power is expected and handled, not a fault.
// It is logged at INFO, which keeps it in the log without popping up as a ui
// notification (only WARN and ERROR are captured for the ui, see util/log.go).
// Over current (fuses) stays a warning.
//
// ControlMaxPower is the limit ValidatePower goes by, for the priorities (core/lm).

import "log"

// overPowerLog is the logger for an exceeded power limit
func (c *Circuit) overPowerLog() *log.Logger {
	return c.log.INFO
}

// ControlMaxPower returns the power limit ValidatePower goes by: EffectiveMaxPower capped by
// the running quarter hour's budget of evcc's grid peak
func (c *Circuit) ControlMaxPower() float64 {
	return c.validateMaxPower()
}
