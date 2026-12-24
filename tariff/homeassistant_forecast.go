package tariff

// Custom extension: a solar forecast read from the attribute of a Home Assistant
// entity, a list of {start, end, value} with value in W, e.g. what another
// instance of this fork writes as export forecast (core/site_lm_export_forecast.go).
// An entry longer than a slot is divided into slots of equal value. This forecast
// never breaks the sum of the solar tariffs: a missing entity, a wrong attribute
// or stale data give no rates and no error. Each cause is logged once (util.CauseLog).
// Why: wiki fork/optimizer.md, „Einspeise-Prognose an Home Assistant“.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/homeassistant"
)

const (
	// the forecast counts as stale when its `updated` attribute is older, a
	// forecast without that attribute (another source) is taken as current
	haForecastStale = time.Hour

	// entries are taken from this window around now
	haForecastPast   = 24 * time.Hour
	haForecastFuture = 7 * 24 * time.Hour
)

// after a failed read the next one follows this soon, a variable for the tests
var haForecastRetry = time.Minute

// HAForecast is a solar forecast from the attribute of a Home Assistant entity
type HAForecast struct {
	*homeassistant.Connection
	log       *util.Logger
	entity    string
	attribute string
	data      *util.Monitor[api.Rates]
	cause     util.CauseLog // each cause is logged once
}

var _ api.Tariff = (*HAForecast)(nil)

// HAForecastWriterID returns the id this instance writes into the export forecast
// entity, empty if it has none. The entity of that id is not read: it is this
// instance's own list. nil = no check, tests set it like HAForecastConnection.
var HAForecastWriterID func() string

// HAForecastConnection creates the connection; tests replace it to reach a local server instead of Home Assistant
var HAForecastConnection = func(log *util.Logger, c homeassistant.Config) (*homeassistant.Connection, error) {
	return c.NewConnection(log)
}

func init() {
	registry.Add("homeassistant-forecast", NewHAForecastFromConfig)
}

func NewHAForecastFromConfig(other map[string]any) (api.Tariff, error) {
	cc := struct {
		homeassistant.Config `mapstructure:",squash"`
		Entity               string
		Attribute            string
		Interval             time.Duration
	}{
		Attribute: "forecast",
		Interval:  15 * time.Minute,
	}

	if err := util.DecodeOther(other, &cc); err != nil {
		return nil, err
	}

	if cc.Entity == "" {
		return nil, errors.New("missing entity")
	}
	if cc.Attribute == "" {
		return nil, errors.New("missing attribute")
	}
	if cc.Interval <= 0 {
		return nil, errors.New("interval: must be positive")
	}

	log := util.NewLogger("ha-forecast")

	conn, err := HAForecastConnection(log, cc.Config)
	if err != nil {
		return nil, err
	}

	t := &HAForecast{
		Connection: conn,
		log:        log,
		entity:     cc.Entity,
		attribute:  cc.Attribute,
		data:       util.NewMonitor[api.Rates](2 * cc.Interval),
	}

	// the first read may fail, the instance that writes the entity may start later.
	// It takes the request timeout at most. Set first: Rates would wait for it.
	t.data.Set(nil)
	err = t.update()
	go t.run(cc.Interval, min(haForecastRetry, cc.Interval), err)

	return t, nil
}

// run reads again after interval, after a failed read after retry
func (t *HAForecast) run(interval, retry time.Duration, err error) {
	for {
		wait := interval
		if err != nil {
			wait = retry
		}
		time.Sleep(wait)
		err = t.update()
	}
}

// haForecastState is the state of the entity as Home Assistant returns it
type haForecastState struct {
	State      string                     `json:"state"`
	Attributes map[string]json.RawMessage `json:"attributes"`
}

// update reads once and reports the result. What Home Assistant answers counts,
// also "no forecast". Without an answer (not reached, entity missing as after a
// restart of Home Assistant) the data stay until they are outdated.
func (t *HAForecast) update() error {
	var res haForecastState

	err := t.GetJSON(fmt.Sprintf("%s/api/states/%s", t.URI(), url.PathEscape(t.entity)), &res)
	if err == nil {
		var data api.Rates
		data, err = t.forecast(res, time.Now()) // nil on error
		t.data.Set(data)
	}

	t.cause.Report(t.log, t.entity, err)

	return err
}

// forecast takes the list from the state of the entity and divides it into slots
func (t *HAForecast) forecast(res haForecastState, now time.Time) (api.Rates, error) {
	if res.State == "unknown" || res.State == "unavailable" {
		return nil, fmt.Errorf("entity %s", res.State)
	}

	if own := HAForecastWriterID; own != nil {
		if id := own(); id != "" {
			// a missing attribute (another source, an old list) is a foreign entity
			var writer string
			if raw, ok := res.Attributes["writer"]; ok && json.Unmarshal(raw, &writer) == nil && writer == id {
				return nil, errors.New("written by this instance")
			}
		}
	}

	raw, ok := res.Attributes[t.attribute]
	if !ok {
		return nil, fmt.Errorf("missing attribute %s", t.attribute)
	}

	if raw, ok := res.Attributes["updated"]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if updated, err := time.Parse(time.RFC3339, s); err == nil && now.Sub(updated) > haForecastStale {
				return nil, fmt.Errorf("not updated since %s", updated.Local().Format("02.01. 15:04"))
			}
		}
	}

	var rates api.Rates
	if err := json.Unmarshal(raw, &rates); err != nil {
		return nil, fmt.Errorf("attribute %s is not a list of start, end and value: %w", t.attribute, err)
	}

	slots, err := haForecastSlots(rates, now)
	if err != nil {
		return nil, fmt.Errorf("attribute %s: %w", t.attribute, err)
	}

	return slots, nil
}

// haForecastSlots divides each entry into slots of SlotDuration with the value of
// the entry. An entry starts at the slot it begins in. Only the time from a day
// ago to a week ahead is taken, before dividing.
func haForecastSlots(rates api.Rates, now time.Time) (api.Rates, error) {
	from, to := now.Add(-haForecastPast), now.Add(haForecastFuture)

	res := make(api.Rates, 0, len(rates))

	for _, r := range rates {
		if r.Start.IsZero() || !r.End.After(r.Start) {
			return nil, fmt.Errorf("invalid entry from %v to %v", r.Start, r.End)
		}

		start, end := r.Start, r.End
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if !end.After(start) {
			continue
		}

		// in the local zone like the slots of every other tariff: combined adds the
		// rates of equal start as map keys, which also compare the zone, and the entity
		// holds the times in the zone of the instance that wrote it
		for s := start.Local().Truncate(SlotDuration); s.Before(end); s = s.Add(SlotDuration) {
			res = append(res, api.Rate{
				Start: s,
				End:   s.Add(SlotDuration),
				Value: r.Value,
			})
		}
	}

	// entries that overlap leave a slot once, the first one stays
	slices.SortStableFunc(res, func(a, b api.Rate) int { return cmp.Compare(a.Start.UnixNano(), b.Start.UnixNano()) })
	res = slices.CompactFunc(res, func(a, b api.Rate) bool { return a.Start.Equal(b.Start) })

	return res, nil
}

// Rates implements the api.Tariff interface. Without a current forecast there
// are no rates and no error, see above.
func (t *HAForecast) Rates() (api.Rates, error) {
	var res api.Rates
	if err := t.data.GetFunc(func(val api.Rates) {
		res = slices.Clone(val)
	}); err != nil {
		return nil, nil
	}

	return res, nil
}

// Type implements the api.Tariff interface
func (t *HAForecast) Type() api.TariffType {
	return api.TariffTypeSolar
}
