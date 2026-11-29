package core

// Custom extension: the price of the charging sessions with the energy community
// (EEG) and the battery price.
//
// evcc prices what the loadpoints draw per cycle as grid share × grid tariff +
// green share × feed-in tariff (effectivePrice), which gives the price and the
// average price of a session. The green part is split here:
//   - EEG import that reaches the loadpoints counts at the EEG import price,
//   - the discharge of the home battery that reaches them at the battery price,
//   - the rest (own pv) at the feed-in tariff as before.
//
// The EEG import covers the home first, then the loadpoints, the rest charges the
// battery (as the energy page does, core/metrics/eeg_summary_custom.go). Its power
// is the counter's, see importEegPower. The green power of the loadpoints is pv
// (own and EEG) and the discharge of the battery, split as the energy page does
// (metrics.LoadpointSources: pv goes to the home first, the battery covers the rest).
//
// Without a complete EEG import pair and without a battery price this is evcc's
// effectivePrice.

import (
	"math"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/tariff"
)

// eegPriceInput is what the split of the loadpoints' price needs
type eegPriceInput struct {
	grid, feedIn float64  // tariffs now
	eegImport    *float64 // EEG import price, nil = no complete pair
	battery      *float64 // battery price, nil = none
	eegPower     float64  // power from the energy community, W
}

// eegBlend is the price of the energy of the loadpoints. greenShare is evcc's
// share of the loadpoints' power that is green, homePower what the home draws,
// pvPower, batteryPower (discharge positive) and gridPower (import positive) what the
// sources deliver.
func eegBlend(greenShare, homePower, totalChargePower, pvPower, batteryPower, gridPower float64, in eegPriceInput) float64 {
	evcc := in.grid*(1-greenShare) + in.feedIn*greenShare

	pv, discharge := math.Max(0, pvPower), math.Max(0, batteryPower)
	if totalChargePower <= 0 || greenShare <= 0 || pv+discharge <= 0 {
		return evcc
	}

	// evcc's green share says how much is green, the energy page how it splits: pv
	// goes to the home first, the battery covers what is left
	green := greenShare * totalChargePower
	fromPv, fromBattery := metrics.LoadpointSources(
		pv, discharge, math.Max(0, gridPower), math.Max(0, -gridPower),
		math.Max(0, -batteryPower), homePower, totalChargePower)
	batPart := green * fromBattery / (fromPv + fromBattery)
	if fromPv+fromBattery <= 0 {
		batPart = green * discharge / (pv + discharge)
	}
	pvPart := green - batPart

	// the community covers the home first, then the loadpoints
	var eegPart float64
	if in.eegImport != nil {
		eegPart = math.Max(0, math.Min(in.eegPower, pv)-homePower)
		eegPart = math.Min(eegPart, pvPart)
	}

	batPrice := in.feedIn
	if in.battery != nil {
		batPrice = *in.battery
	}
	var eegPrice float64
	if in.eegImport != nil {
		eegPrice = *in.eegImport
	}

	cost := in.grid*(totalChargePower-green) + eegPart*eegPrice + batPart*batPrice + (pvPart-eegPart)*in.feedIn
	return cost / totalChargePower
}

// eegEffectivePrice is evcc's effectivePrice for the loadpoints with the EEG
// import and the battery priced as described above. Without them it is evcc's.
func (site *Site) eegEffectivePrice(greenShare, homePower, totalChargePower float64, state siteState) *float64 {
	res := site.effectivePrice(greenShare)
	if res == nil {
		return nil
	}

	in := eegPriceInput{
		eegImport: eegPairPrice(site.importEeg()),
		battery:   site.GetBatteryPrice(),
	}
	if in.eegImport != nil {
		in.eegPower = site.importEegPower()
	}

	if (in.eegImport == nil || in.eegPower <= 0) && in.battery == nil {
		return res
	}

	grid, err := tariff.Now(site.GetTariff(api.TariffUsageGrid))
	if err != nil {
		return res
	}
	in.grid = grid

	// as evcc: no feed-in tariff is no feed-in revenue
	if feedIn, err := tariff.Now(site.GetTariff(api.TariffUsageFeedIn)); err == nil {
		in.feedIn = feedIn
	}

	price := eegBlend(greenShare, homePower, totalChargePower, state.pvPower, state.battery.Power, state.gridPower, in)
	return &price
}
