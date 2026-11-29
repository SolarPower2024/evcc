package core

// Custom extension: the price of the home battery's energy, a Home Assistant
// entity with the mixed price per kWh (what the stored energy cost, e.g. a sensor
// of the household that mixes grid and pv charging).
//
// evcc values the energy from the battery like any own energy at the feed-in
// tariff. With the entity set the charging sessions (core/site_eeg_price.go) and
// the costs per consumer on the energy page (core/metrics/eeg_flow_custom.go)
// value it at this price. The price of each 15 minute slot is stored once in
// tariffs_eeg (column battery), so the energy page stays right looking back.
//
// Without an entity, or while it has no valid value, nothing here changes
// evcc's calculation. The entity does not depend on the energy community pairs.

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/benbjohnson/clock"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/tariff"
	"github.com/evcc-io/evcc/util/homeassistant"
)

type batteryPriceState struct {
	mu      sync.Mutex
	entity  string                  // Home Assistant entity, empty = off
	get     func() (float64, error) // resolved from entity, currency per kWh
	price   *float64                // last valid reading, nil = none
	slot    time.Time               // last slot whose price was persisted
	failing bool                    // a failing read was logged
	retryAt time.Time               // no read before, after a timeout
	clock   clock.Clock             // for tests, nil = real time
}

func (site *Site) batteryPrice() *batteryPriceState {
	return &site.lms().batteryPrice
}

// currencySymbols are the signs a price may carry in front of /kWh next to the code
var currencySymbols = map[string]string{"EUR": "€", "USD": "$", "GBP": "£", "CHF": "Fr."}

// currencyCode is the currency of the plant, EUR where none is set
func (site *Site) currencyCode() string {
	site.RLock()
	defer site.RUnlock()

	if site.tariffs != nil {
		if code := site.tariffs.Currency.String(); code != "" && code != "XXX" {
			return code
		}
	}
	return "EUR"
}

// batteryPriceFactor is the factor from the unit of the entity to the currency per
// kWh: cents are a hundredth of the currency, the currency of the plant (code or
// sign) per kWh is the currency itself. Other units are refused: a price in another
// currency or subunit would be taken for a wrong amount.
func batteryPriceFactor(unit, currency string) (float64, error) {
	invalid := fmt.Errorf("must be a price per kWh in ct or %s, not %q", currency, unit)

	cur, ok := strings.CutSuffix(unit, "/kWh")
	if !ok || cur == "" {
		return 0, invalid
	}

	switch strings.ToLower(cur) {
	case "ct", "cent", "cents", "c", "¢":
		return 0.01, nil
	}

	if strings.EqualFold(cur, currency) || (currencySymbols[currency] != "" && cur == currencySymbols[currency]) {
		return 1, nil
	}

	return 0, invalid
}

// batteryPriceOf is the price per kWh in the currency a state says. A state
// that is not a number (unavailable, unknown), not finite or negative is none.
func batteryPriceOf(state homeassistant.StateResponse, currency string) (float64, error) {
	factor, err := batteryPriceFactor(state.Attributes.UnitOfMeasurement, currency)
	if err != nil {
		return 0, err
	}

	v, err := strconv.ParseFloat(state.State, 64)
	if err != nil {
		return 0, fmt.Errorf("no value: %q", state.State)
	}

	v *= factor
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, fmt.Errorf("invalid price: %q", state.State)
	}

	return v, nil
}

// restoreBatteryPrice resolves the persisted entity. It is not validated against
// Home Assistant here, so an unreachable instance at boot does not drop it.
func (site *Site) restoreBatteryPrice() {
	if entity, err := settings.String(keys.BatteryPriceEntity); err == nil && entity != "" {
		if err := site.applyBatteryPriceEntity(entity); err != nil {
			site.log.ERROR.Printf("battery price: %v", err)
		}
	}
}

// batteryPriceState returns the entity and the current price
func (site *Site) batteryPriceState() (string, *float64) {
	s := site.batteryPrice()

	s.mu.Lock()
	defer s.mu.Unlock()

	var price *float64
	if s.price != nil {
		v := *s.price
		price = &v
	}

	return s.entity, price
}

// GetBatteryPrice returns the current price of the battery's energy, currency per kWh
func (site *Site) GetBatteryPrice() *float64 {
	_, price := site.batteryPriceState()
	return price
}

// SetBatteryPriceEntity sets the Home Assistant entity with the mixed price per
// kWh. Empty turns it off.
func (site *Site) SetBatteryPriceEntity(entity string) error {
	if cur, _ := site.batteryPriceState(); entity == cur {
		return nil
	}

	if err := site.applyBatteryPriceEntity(entity); err != nil {
		return err
	}

	site.log.DEBUG.Println("set battery price entity:", entity)
	if entity != "" {
		settings.SetString(keys.BatteryPriceEntity, entity)
	} else {
		_ = settings.Delete(keys.BatteryPriceEntity)
	}

	return nil
}

// checkBatteryPriceEntity checks the entity: a sensor or input_number that Home
// Assistant knows, with a price per kWh as its unit. Empty is fine, it turns the
// setting off. The value may be missing now, it is read every cycle.
func (site *Site) checkBatteryPriceEntity(entity string) error {
	if entity == "" {
		return nil
	}

	if !strings.HasPrefix(entity, "sensor.") && !strings.HasPrefix(entity, "input_number.") {
		return fmt.Errorf("must be a sensor or input_number entity: %s", entity)
	}

	conn, err := site.haConnection()
	if err != nil {
		return err
	}
	state, err := conn.GetState(entity)
	if err != nil {
		return fmt.Errorf("%s: %w", entity, err)
	}
	if _, err := batteryPriceFactor(state.Attributes.UnitOfMeasurement, site.currencyCode()); err != nil {
		return fmt.Errorf("%s %w", entity, err)
	}

	return nil
}

// applyBatteryPriceEntity resolves the entity, the price is read from the next cycle on
func (site *Site) applyBatteryPriceEntity(entity string) error {
	s := site.batteryPrice()

	var get func() (float64, error)
	if entity != "" {
		conn, err := site.haConnection()
		if err != nil {
			// keep the name, so the ui shows what is configured
			s.mu.Lock()
			s.entity, s.get, s.price = entity, nil, nil
			s.mu.Unlock()
			return err
		}
		get = func() (float64, error) {
			state, err := conn.GetState(entity)
			if err != nil {
				return 0, err
			}
			return batteryPriceOf(state, site.currencyCode())
		}
	}

	s.mu.Lock()
	s.entity, s.get, s.price, s.failing = entity, get, nil, false
	s.mu.Unlock()

	return nil
}

// updateBatteryPrice reads the price and stores it for the slot, once per slot
// and as soon as there is a value. Called every cycle, does nothing without an
// entity. A read that fails leaves no price (the feed-in tariff counts then).
func (site *Site) updateBatteryPrice() {
	s := site.batteryPrice()

	now := time.Now()
	if s.clock != nil {
		now = s.clock.Now()
	}

	s.mu.Lock()
	entity, get, wait := s.entity, s.get, now.Before(s.retryAt)
	s.mu.Unlock()

	if wait {
		return
	}

	// Home Assistant was not reachable when the entity was resolved: resolve again, at
	// most once per retry period
	if entity != "" && get == nil {
		if err := site.applyBatteryPriceEntity(entity); err != nil {
			s.mu.Lock()
			warn := !s.failing
			s.failing, s.retryAt = true, now.Add(eegRetry)
			s.mu.Unlock()
			if warn {
				site.log.WARN.Printf("battery price: %s: %v", entity, err)
			}
			return
		}
		s.mu.Lock()
		get = s.get
		s.mu.Unlock()
	}

	if get == nil {
		return
	}

	v, err := get()

	// refused after a call timed out in this cycle, that call logged the cause
	if errors.Is(err, errHAHung) {
		return
	}

	s.mu.Lock()
	warn, recovered := err != nil && !s.failing, err == nil && s.failing
	s.failing = err != nil
	if err != nil && isTimeout(err) {
		s.retryAt = now.Add(eegRetry)
	}
	changed := (s.price == nil) != (err != nil) || (s.price != nil && err == nil && *s.price != v)
	if err != nil {
		s.price = nil
	} else {
		s.price = &v
	}
	s.mu.Unlock()

	switch {
	case warn:
		site.log.WARN.Printf("battery price: %s: %v", entity, err)
	case recovered:
		site.log.INFO.Printf("battery price: %s readable again", entity)
	}

	if changed {
		site.publishEeg()
	}

	if err == nil {
		site.persistBatteryPrice(now, v)
	}
}

// persistBatteryPrice stores the price for the slot of now, the first one of the slot
func (site *Site) persistBatteryPrice(now time.Time, price float64) {
	if db.Instance == nil {
		return
	}

	slot := now.Truncate(tariff.SlotDuration)

	s := site.batteryPrice()

	s.mu.Lock()
	done := !slot.After(s.slot)
	s.mu.Unlock()

	if done {
		return
	}

	if err := metrics.PersistBatteryPrice(slot, price); err != nil {
		site.log.ERROR.Printf("battery price: persist: %v", err)
		return
	}

	s.mu.Lock()
	s.slot = slot
	s.mu.Unlock()
}
