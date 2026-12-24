package core

// Custom extension: the optimizer's planned grid export as a forecast in a Home
// Assistant entity (`forecast` attribute, list of {start, end, value}, value the
// mean power in W), read by a second evcc instance via the tariff type
// homeassistant-forecast. Only available in the Home Assistant add-on. The entity
// is set in the ui under Lastmanagement-Details → Erweitert.
// Why: wiki fork/optimizer.md, Einspeise-Prognose an Home Assistant.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/tariff"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/homeassistant"
	"github.com/evcc-io/evcc/util/machine"
	"github.com/evcc-io/evcc/util/request"
	optimizer "github.com/evcc-io/optimizer/client"
)

var exportForecastEntityRe = regexp.MustCompile(`^sensor\.[a-z0-9_]+$`)

// exportForecastState is the runtime state of the export forecast
type exportForecastState struct {
	mu      sync.Mutex     // held while a list is written, guards conn
	written atomic.Value   // entity of the last successful write, read without waiting for a running one
	cause   util.CauseLog  // a failed write is logged once per cause
	wg      sync.WaitGroup // turning off the old entity, for tests

	// kept until a write fails: each new connection adds the token to the
	// redaction list of the log once more
	conn *homeassistant.Connection

	// connect returns the Home Assistant connection, nil = the supervisor
	connect func() (*homeassistant.Connection, error)
}

// exportFc returns the export forecast state
func (site *Site) exportFc() *exportForecastState {
	return &site.custom.export
}

// exportForecast returns the planned grid export as a forecast (Wh per step become
// mean power in W). Full-hour steps at 0 W are merged into one entry, none spans
// more than a full hour. A result that does not fit the request gives nil.
func exportForecast(details requestDetails, req optimizer.OptimizationInput, res optimizer.OptimizationResult) api.Rates {
	n := len(res.GridExport)
	if n == 0 || len(details.Timestamps) != n || len(req.TimeSeries.Dt) != n {
		return nil
	}

	steps := make([]api.Rate, 0, n)
	for i, wh := range res.GridExport {
		dt := time.Duration(req.TimeSeries.Dt[i]) * time.Second
		if dt <= 0 {
			return nil
		}

		// solver noise below zero is no export
		w := math.Round(math.Max(float64(wh), 0) * 3600 / dt.Seconds())

		start := details.Timestamps[i]
		end := start.Add(dt)

		// the first step starts at the time of the run, the quarter hour it is in
		// is meant: a reader takes the value for that slot
		if q := start.Truncate(tariff.SlotDuration); end.Sub(q) <= tariff.SlotDuration {
			start = q
		}

		steps = append(steps, api.Rate{Start: start, End: end, Value: w})
	}

	res2 := make(api.Rates, 0, n)
	for i := 0; i < len(steps); {
		if j := zeroHourEnd(steps, i); j > i+1 {
			res2 = append(res2, api.Rate{Start: steps[i].Start, End: steps[j-1].End})
			i = j
			continue
		}

		res2 = append(res2, steps[i])
		i++
	}

	return res2
}

// zeroHourEnd returns the index after the steps from i that make up a full hour
// at 0 W, i if they are not
func zeroHourEnd(steps []api.Rate, i int) int {
	start := steps[i].Start
	if start.Minute() != 0 || start.Second() != 0 || start.Nanosecond() != 0 {
		return i
	}

	end := start.Add(time.Hour)

	for j := i; j < len(steps); j++ {
		s := steps[j]
		if s.Value != 0 || j > i && !s.Start.Equal(steps[j-1].End) {
			return i
		}
		if s.End.Equal(end) {
			return j + 1
		}
		if s.End.After(end) {
			return i
		}
	}

	return i
}

// lmOptimizerResult runs the passes after the solve and then hands a usable
// result on to the export forecast
func (site *Site) lmOptimizerResult(client *optimizer.ClientWithResponses, req *optimizer.OptimizationInput, details requestDetails, res *optimizer.OptimizationResult) {
	site.lmOptimizerPasses(client, req, details, res)

	if usableResult(res) {
		site.publishExportForecast(details, *req, *res)
	}
}

// publishExportForecast writes the forecast to the entity. It runs in the
// goroutine of the optimizer run, not in the control cycle, and takes the
// request timeout at most.
func (site *Site) publishExportForecast(details requestDetails, req optimizer.OptimizationInput, res optimizer.OptimizationResult) {
	f := site.exportFc()
	f.mu.Lock()
	defer f.mu.Unlock()

	entity := site.exportForecastEntity()
	rates := exportForecast(details, req, res)
	if entity == "" || rates == nil {
		return
	}

	err := site.writeExportForecast(entity, rates)
	if err == nil {
		f.written.Store(entity)
	}
	f.cause.Report(site.log, "export forecast", err)
}

// writeExportForecast writes one list, with the export forecast locked
func (site *Site) writeExportForecast(entity string, rates api.Rates) error {
	conn, err := site.exportForecastConnection()
	if err != nil {
		return err
	}

	now := time.Now()
	cur, _ := rates.At(now) // 0 if no step covers now
	attrs := map[string]any{
		"unit_of_measurement": "W",
		"device_class":        "power",
		"friendly_name":       "evcc Einspeiseprognose",
		"forecast":            rates,
		"updated":             now.Format(time.RFC3339),
		"writer":              site.exportWriterID(),
	}

	size, err := writeHAState(conn, entity, strconv.FormatFloat(cur.Value, 'f', -1, 64), attrs)
	if err != nil {
		site.exportFc().conn = nil
		return err
	}

	// Home Assistant's recorder keeps the attributes of an entity only up to
	// 16 KB, the entity is to be excluded from it, so the size is only logged
	site.log.DEBUG.Printf("export forecast: %s, %d entries, %d bytes", entity, len(rates), size)

	return nil
}

// exportForecastConnection returns the Home Assistant connection, built on first
// use. Called with the export forecast locked.
func (site *Site) exportForecastConnection() (conn *homeassistant.Connection, err error) {
	f := site.exportFc()

	switch {
	case f.conn != nil:
	case f.connect != nil:
		f.conn, err = f.connect()
	default:
		var uri string
		if uri, err = site.peakURI(); err == nil {
			f.conn, err = homeassistant.NewConnection(util.NewLogger("exportforecast"), uri, "", false)
		}
	}

	return f.conn, err
}

// writeHAState sets the state of an entity, creating it if needed. It returns
// the size of the request body.
func writeHAState(conn *homeassistant.Connection, entity, state string, attrs map[string]any) (int, error) {
	uri := fmt.Sprintf("%s/api/states/%s", conn.URI(), url.PathEscape(entity))

	body, err := json.Marshal(map[string]any{
		"state":      state,
		"attributes": attrs,
	})
	if err != nil {
		return 0, err
	}

	req, err := request.New(http.MethodPost, uri, bytes.NewReader(body), request.JSONEncoding)
	if err != nil {
		return 0, err
	}

	_, err = conn.DoBody(req)
	return len(body), err
}

// exportWriterID returns the id this instance writes into the entity, so a reader
// on the same instance can tell it reads its own list. Created once per database,
// by the one write at a time.
func (site *Site) exportWriterID() string {
	if id, err := settings.String(keys.LmExportForecastID); err == nil && id != "" {
		return id
	}

	id := machine.RandomID()
	settings.SetString(keys.LmExportForecastID, id)
	if err := settings.Persist(); err != nil {
		site.log.ERROR.Printf("export forecast: %v", err)
	}

	return id
}

// the reader of this instance rejects an entity with this id, it only reads and
// never creates the id: without one this instance has written nothing
func init() {
	tariff.HAForecastWriterID = func() string {
		id, _ := settings.String(keys.LmExportForecastID)
		return id
	}
}

// exportForecastEntity is the entity set in the ui, empty = off
func (site *Site) exportForecastEntity() string {
	return site.advanced().ExportForecastEntity
}

// GetLmExportForecast returns the entity the export forecast is written to
func (site *Site) GetLmExportForecast() string {
	return site.exportForecastEntity()
}

// SetLmExportForecast sets the entity the export forecast is written to, empty
// turns it off
func (site *Site) SetLmExportForecast(entity string) error {
	if entity != "" {
		if !exportForecastEntityRe.MatchString(entity) {
			return errors.New("entity: sensor. followed by a–z, 0–9 or _")
		}
		if _, err := site.peakURI(); err != nil {
			return err
		}
	}

	s := site.lms()

	s.advMu.Lock()
	old := s.adv.ExportForecastEntity
	s.adv.ExportForecastEntity = entity
	adv := s.adv
	s.advMu.Unlock()

	site.log.DEBUG.Printf("set export forecast entity: %s", entity)

	if err := settings.SetJson(keys.LmAdvanced, adv); err != nil {
		return err
	}

	site.publishLmAdvanced()

	// the reading instance would keep the old list until it is stale; an entity
	// evcc never wrote to may be a foreign sensor and is left alone
	if f := site.exportFc(); old != "" && old != entity && f.written.CompareAndSwap(old, "") {
		f.wg.Go(func() { site.exportForecastOff(old) })
	}

	return nil
}

// exportForecastOff sets the state of the entity that is no longer written to
// unavailable, once, so a reading instance drops its list.
func (site *Site) exportForecastOff(entity string) {
	// after a running write, which would fill the old entity again
	f := site.exportFc()
	f.mu.Lock()
	conn, err := site.exportForecastConnection()
	f.mu.Unlock()

	if err == nil {
		_, err = writeHAState(conn, entity, "unavailable", map[string]any{"friendly_name": "evcc Einspeiseprognose"})
	}
	if err != nil {
		site.log.WARN.Printf("export forecast off %s: %v", entity, err)
	}
}
