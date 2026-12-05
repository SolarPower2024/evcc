package core

// Custom extension: fast mode lifts evcc's grid import peak target only for a
// vehicle. evcc accepts a higher peak while any loadpoint charges in fast mode
// (updateGridPeak). A heater or other integrated device in fast mode is meant to
// run fully but give way at the peak, stage by stage after the lower-priority
// loads, so it keeps the target for the whole house.

import "github.com/evcc-io/evcc/api"

// fastLiftsPeak reports whether the loadpoint in fast mode lifts the peak target:
// not for a heating or integrated device
func fastLiftsPeak(lp *Loadpoint) bool {
	return !lp.chargerHasFeature(api.Heating) && !lp.chargerHasFeature(api.IntegratedDevice)
}
