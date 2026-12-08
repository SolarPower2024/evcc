package core

// Custom extension: the optimizer's planned grid export as a forecast in a Home
// Assistant entity (`forecast` attribute, list of {start, end, value}, value the
// mean power in W), read by a second evcc instance via the tariff type
// homeassistant-forecast. Only available in the Home Assistant add-on. The entity
// is set in the ui under Lastmanagement-Details → Erweitert.
// Why: wiki fork/optimizer.md, Einspeise-Prognose an Home Assistant.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"sync"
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

const (
	exportForecastTimeout = 10 * time.Second
	exportForecastRefresh = 10 * time.Minute // an unchanged list is written again after this time
)

var exportForecastEntityRe = regexp.MustCompile(`^sensor\.[a-z0-9_]+$`)

// exportWrite is a list for an entity
type exportWrite struct {
	entity string
	rates  []api.Rate
}

// same reports whether both are the same list for the same entity
func (w *exportWrite) same(o *exportWrite) bool {
	return w != nil && o != nil && w.entity == o.entity && slices.EqualFunc(w.rates, o.rates, func(a, b api.Rate) bool {
		return a.Start.Equal(b.Start) && a.End.Equal(b.End) && a.Value == b.Value
	})
}

// exportForecastState is the runtime state of the export forecast
type exportForecastState struct {
	mu        sync.Mutex
	last      *exportWrite // last list written, with its entity
	lastWrite time.Time
	inflight  *exportWrite // list being written
	pending   *exportWrite // newest list that came in while writing
	writing   bool
	cause     util.CauseLog             // a failed write is logged once per cause
	offCause  util.CauseLog             // the same for turning the old entity off
	idMu      sync.Mutex                // creates the writer id once
	conn      *homeassistant.Connection // kept until a write fails or the entity changes
	wg        sync.WaitGroup            // writer running, for tests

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
func exportForecast(details requestDetails, req optimizer.OptimizationInput, res optimizer.OptimizationResult) []api.Rate {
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

	res2 := make([]api.Rate, 0, n)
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

// exportCurrent is the power of the step covering now, 0 if none does
func exportCurrent(rates []api.Rate, now time.Time) float64 {
	for _, r := range rates {
		if !now.Before(r.Start) && now.Before(r.End) {
			return r.Value
		}
	}
	return 0
}

// lmOptimizerResult runs the passes after the solve and then hands a usable
// result on to the export forecast
func (site *Site) lmOptimizerResult(client *optimizer.ClientWithResponses, req *optimizer.OptimizationInput, details requestDetails, res *optimizer.OptimizationResult) {
	site.lmOptimizerPasses(client, req, details, res)

	if usableResult(res) {
		site.publishExportForecast(details, *req, *res)
	}
}

// publishExportForecast writes the forecast to the entity in the background. An
// unchanged list is written again after exportForecastRefresh; while a write
// runs, the newest list waits for its end.
func (site *Site) publishExportForecast(details requestDetails, req optimizer.OptimizationInput, res optimizer.OptimizationResult) {
	entity := site.exportForecastEntity()
	if entity == "" {
		return
	}

	rates := exportForecast(details, req, res)
	if rates == nil {
		return
	}

	w := &exportWrite{entity, rates}
	s := site.exportFc()

	s.mu.Lock()
	defer s.mu.Unlock()

	// compared with the newest list queued or written, not the last one written:
	// Z written, A running, Z again must not be dropped as unchanged
	latest := s.pending
	if latest == nil {
		latest = s.inflight
	}
	if latest == nil {
		latest = s.last
	}
	if latest.same(w) && (latest != s.last || time.Since(s.lastWrite) < exportForecastRefresh) {
		return
	}

	s.pending = w

	if s.writing {
		return
	}

	s.writing = true
	s.wg.Add(1)
	go site.exportForecastWriter()
}

// exportForecastWriter writes the pending list, then the one that arrived
// meanwhile, until none is left
func (site *Site) exportForecastWriter() {
	s := site.exportFc()
	defer s.wg.Done()

	for {
		s.mu.Lock()
		w := s.pending
		s.pending = nil
		s.inflight = w
		if w == nil {
			s.writing = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()

		// the entity was changed or turned off meanwhile
		var err error
		current := w.entity == site.exportForecastEntity()
		if current {
			err = site.writeExportForecast(w)
		}

		s.mu.Lock()
		s.inflight = nil
		if err == nil {
			s.last, s.lastWrite = w, time.Now()
		}
		s.mu.Unlock()

		if current {
			s.cause.Report(site.log, "export forecast", err)
		}
	}
}

// writeExportForecast writes one list. The connection is kept, a failed write
// builds a new one the next time.
func (site *Site) writeExportForecast(w *exportWrite) error {
	s := site.exportFc()

	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()

	if conn == nil {
		var err error
		if conn, err = site.exportForecastConnection(); err != nil {
			return err
		}

		s.mu.Lock()
		s.conn = conn
		s.mu.Unlock()
	}

	now := time.Now()
	attrs := map[string]any{
		"unit_of_measurement": "W",
		"device_class":        "power",
		"friendly_name":       "evcc Einspeiseprognose",
		"forecast":            w.rates,
		"updated":             now.Format(time.RFC3339),
		"writer":              site.exportWriterID(),
	}

	size, err := writeHAState(conn, w.entity, exportCurrent(w.rates, now), attrs)
	if err != nil {
		s.mu.Lock()
		s.conn = nil
		s.mu.Unlock()
		return err
	}

	// Home Assistant's recorder keeps the attributes of an entity only up to
	// 16 KB, the entity is to be excluded from it, so the size is only logged
	site.log.DEBUG.Printf("export forecast: %s, %d entries, %d bytes", w.entity, len(w.rates), size)

	return nil
}

// exportForecastConnection builds the Home Assistant connection
func (site *Site) exportForecastConnection() (*homeassistant.Connection, error) {
	if s := site.exportFc(); s.connect != nil {
		return s.connect()
	}

	uri, err := site.peakURI()
	if err != nil {
		return nil, err
	}

	return homeassistant.NewConnection(util.NewLogger("exportforecast"), uri, "", false)
}

// writeHAState sets the state of an entity, creating it if needed. It returns
// the size of the request body.
func writeHAState(conn *homeassistant.Connection, entity string, state float64, attrs map[string]any) (int, error) {
	return writeHAStateText(conn, entity, strconv.FormatFloat(state, 'f', -1, 64), attrs)
}

// writeHAStateText is writeHAState for a state that is text, e.g. unavailable
func writeHAStateText(conn *homeassistant.Connection, entity, state string, attrs map[string]any) (int, error) {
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

	ctx, cancel := context.WithTimeout(context.Background(), exportForecastTimeout)
	defer cancel()

	_, err = conn.DoBody(req.WithContext(ctx))
	return len(body), err
}

// exportWriterID returns the id this instance writes into the entity, so a reader
// on the same instance can tell it reads its own list. Created once per database.
func (site *Site) exportWriterID() string {
	f := site.exportFc()

	f.idMu.Lock()
	defer f.idMu.Unlock()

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

	// a changed entity gets the forecast on the next run, with a new connection
	f := site.exportFc()
	f.mu.Lock()
	wrote := f.last != nil && f.last.entity == old
	f.last, f.lastWrite, f.conn = nil, time.Time{}, nil
	f.mu.Unlock()

	if err := settings.SetJson(keys.LmAdvanced, adv); err != nil {
		return err
	}

	site.publishLmAdvanced()

	// the reading instance would keep the old list until it is stale; an entity
	// evcc never wrote to may be a foreign sensor and is left alone
	if wrote && old != entity {
		f.wg.Add(1)
		go site.exportForecastOff(old)
	}

	return nil
}

// exportForecastOff sets the state of the entity that is no longer written to
// unavailable, once, in the background, so a reading instance drops its list.
func (site *Site) exportForecastOff(entity string) {
	f := site.exportFc()
	defer f.wg.Done()

	err := func() error {
		conn, err := site.exportForecastConnection()
		if err != nil {
			return err
		}

		_, err = writeHAStateText(conn, entity, "unavailable", map[string]any{"friendly_name": "evcc Einspeiseprognose"})
		return err
	}()

	f.offCause.Report(site.log, "export forecast off "+entity, err)
}
