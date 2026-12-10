package core

// Custom extension: the price of the charging sessions with the energy community
// (EEG) and the battery price. evcc prices the loadpoints from its pv and battery
// shares (effectivePrice): pv at the feed-in tariff, the battery at the price of
// the stored energy. The fork puts the price of the Home Assistant entity
// (site_battery_price.go) before evcc's battery price and prices the part of the
// pv share that the energy community delivers at the EEG import price. Without
// both this is evcc's effectivePrice.
// Why: wiki fork/eeg-feedin.md, „EEG-Preise in allen Rechnungen (Fork-PR 148, 2026-11-29)“.

import (
	"cmp"
	"math"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/tariff"
)

// eegPriceInput is what the EEG part of the loadpoints' price needs
type eegPriceInput struct {
	feedIn    float64  // feed-in tariff now
	eegImport *float64 // EEG import price, nil = no complete pair
	eegPower  float64  // power from the energy community, W
}

// eegBlend moves the community's part of the pv share from the feed-in tariff to
// the EEG import price. price is evcc's price of the loadpoints, pvShare evcc's pv
// share of their power. The community covers the home first, then the loadpoints,
// never more than the pv.
func eegBlend(price, pvShare, homePower, totalChargePower, pvPower float64, in eegPriceInput) float64 {
	if in.eegImport == nil || totalChargePower <= 0 {
		return price
	}

	eegPart := math.Max(0, math.Min(in.eegPower, math.Max(0, pvPower))-homePower)
	eegPart = math.Min(eegPart, pvShare*totalChargePower)

	return price + eegPart/totalChargePower*(*in.eegImport-in.feedIn)
}

// eegEffectivePrice is evcc's effectivePrice for the loadpoints with the battery
// price of the entity and the EEG import priced as described above.
func (site *Site) eegEffectivePrice(pvShare, batteryShare, homePower, totalChargePower float64, state siteState) *float64 {
	res := site.effectivePrice(pvShare, batteryShare, cmp.Or(site.GetBatteryPrice(), state.battery.Price))
	if res == nil {
		return nil
	}

	in := eegPriceInput{eegImport: eegPairPrice(site.importEeg())}
	if in.eegImport == nil {
		return res
	}
	if in.eegPower = site.importEegPower(); in.eegPower <= 0 {
		return res
	}

	// as evcc: no feed-in tariff is no feed-in revenue
	if feedIn, err := tariff.Now(site.GetTariff(api.TariffUsageFeedIn)); err == nil {
		in.feedIn = feedIn
	}

	price := eegBlend(*res, pvShare, homePower, totalChargePower, state.pvPower, in)
	return &price
}
