package core

// Custom extension: the energy community (EEG) as one setting of two pairs.
//
// Import and export of the community each have a Home Assistant energy counter
// and a fixed price. A pair counts only with both: with a counter alone or a
// price alone evcc calculates as without the community. Everybody enters only
// the pair that applies to the plant, there is no role switch. The counters are
// recorded per 15 minute slot (core/site_feedin_eeg.go, core/site_import_eeg.go),
// the prices of a complete pair per slot in tariffs_eeg, so a later change of the
// price does not change past slots.
//
// Only counters and stored prices are involved, pv control, load management and
// peak shaving are untouched. Without a pair nothing here runs.

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/tariff"
)

// restoreEegPrices reads the persisted prices and publishes the setting
func (site *Site) restoreEegPrices() {
	for _, p := range []struct {
		key string
		s   *feedInEegState
	}{
		{keys.EegExportPrice, site.eeg()},
		{keys.EegImportPrice, site.importEeg()},
	} {
		var price *float64
		if v, err := settings.Float(p.key); err == nil && v >= 0 && !math.IsInf(v, 0) {
			price = &v
		}

		p.s.mu.Lock()
		p.s.price = price
		p.s.mu.Unlock()
	}

	site.publishEeg()
}

// GetEeg returns the counters and prices of the energy community
func (site *Site) GetEeg() (res site.Eeg) {
	res.ExportEntity, res.ExportPrice = eegPair(site.eeg())
	res.ImportEntity, res.ImportPrice = eegPair(site.importEeg())
	res.BatteryPriceEntity, res.BatteryPrice = site.batteryPriceState()
	return res
}

func eegPair(s *feedInEegState) (string, *float64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var price *float64
	if s.price != nil {
		v := *s.price
		price = &v
	}

	return s.entity, price
}

// eegPairPrice returns the price of a pair with counter and price, else nil
func eegPairPrice(s *feedInEegState) *float64 {
	entity, price := eegPair(s)
	if entity == "" {
		return nil
	}
	return price
}

// checkEegPair checks one pair: counter and price belong together, the price is
// a number of at least 0
func checkEegPair(name, entity string, price *float64) error {
	if (entity == "") != (price == nil) {
		return fmt.Errorf("%s: meter and price go together", name)
	}
	if price != nil && (math.IsNaN(*price) || math.IsInf(*price, 0) || *price < 0) {
		return fmt.Errorf("%s: invalid price", name)
	}
	return nil
}

// SetEeg sets both pairs and the battery price entity. A pair needs counter and price or none of them, the
// changed counters are checked against Home Assistant; nothing is applied if a check fails.
func (site *Site) SetEeg(cfg site.Eeg) error {
	cfg.ExportEntity = strings.TrimSpace(cfg.ExportEntity)
	cfg.ImportEntity = strings.TrimSpace(cfg.ImportEntity)
	cfg.BatteryPriceEntity = strings.TrimSpace(cfg.BatteryPriceEntity)

	if err := checkEegPair("export", cfg.ExportEntity, cfg.ExportPrice); err != nil {
		return err
	}
	if err := checkEegPair("import", cfg.ImportEntity, cfg.ImportPrice); err != nil {
		return err
	}

	// only a changed counter is checked against Home Assistant: a price can be
	// changed while Home Assistant is down. Both before anything is stored.
	cur := site.GetEeg()
	for _, e := range []struct{ entity, current string }{
		{cfg.ExportEntity, cur.ExportEntity},
		{cfg.ImportEntity, cur.ImportEntity},
	} {
		if e.entity != e.current {
			if err := site.checkEegEntity(e.entity); err != nil {
				return err
			}
		}
	}
	if cfg.BatteryPriceEntity != cur.BatteryPriceEntity {
		if err := site.checkBatteryPriceEntity(cfg.BatteryPriceEntity); err != nil {
			return err
		}
	}

	// the same state is published whichever way this ends
	defer site.publishEeg()

	if err := site.SetFeedInEegEntity(cfg.ExportEntity); err != nil {
		return err
	}
	if err := site.SetImportEegEntity(cfg.ImportEntity); err != nil {
		return err
	}
	if err := site.SetBatteryPriceEntity(cfg.BatteryPriceEntity); err != nil {
		return err
	}

	site.setEegPrice(site.eeg(), keys.EegExportPrice, cfg.ExportPrice)
	site.setEegPrice(site.importEeg(), keys.EegImportPrice, cfg.ImportPrice)

	return nil
}

// setEegPrice stores the price of a pair, nil removes it. A new price is written
// to the running slot again, a price of that slot stored before stays.
func (site *Site) setEegPrice(s *feedInEegState, key string, price *float64) {
	s.mu.Lock()
	same := (s.price == nil && price == nil) || (s.price != nil && price != nil && *s.price == *price)
	s.price = price
	s.mu.Unlock()

	if !same {
		e := site.eeg()
		e.mu.Lock()
		e.priceSlot = time.Time{}
		e.mu.Unlock()
	}

	if price != nil {
		settings.SetFloat(key, *price)
	} else {
		_ = settings.Delete(key)
	}
}

// publishEeg publishes the setting
func (site *Site) publishEeg() {
	site.publish(keys.Eeg, site.GetEeg())
}

// persistEegPrices stores the price of each complete pair for the slot of now,
// once per slot. A price of a slot is never changed by a later one.
func (site *Site) persistEegPrices(now time.Time) {
	export := eegPairPrice(site.eeg())
	imp := eegPairPrice(site.importEeg())

	if export == nil && imp == nil {
		return
	}

	slot := now.Truncate(tariff.SlotDuration)

	s := site.eeg()

	s.mu.Lock()
	done := !slot.After(s.priceSlot)
	s.mu.Unlock()

	if done {
		return
	}

	if err := metrics.PersistEegPrices(slot, export, imp); err != nil {
		site.log.ERROR.Printf("eeg: persist price: %v", err)
		return
	}

	s.mu.Lock()
	s.priceSlot = slot
	s.mu.Unlock()
}
