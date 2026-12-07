package core

// Custom extension: fast mode lifts evcc's grid import peak target only for a vehicle,
// not for a heater or other integrated device (updateGridPeak).

import "github.com/evcc-io/evcc/api"

// fastLiftsPeak reports whether the loadpoint in fast mode lifts the peak target:
// not for a heating or integrated device
func fastLiftsPeak(lp *Loadpoint) bool {
	return !lp.chargerHasFeature(api.Heating) && !lp.chargerHasFeature(api.IntegratedDevice)
}
