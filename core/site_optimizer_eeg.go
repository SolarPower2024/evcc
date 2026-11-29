package core

// Custom extension: the value of the export for the optimizer with the energy
// community (EEG).
//
// The optimizer gets a feed-in price per slot (PE). A plant that sells part of its
// export to the energy community at a fixed price and the rest at the feed-in
// tariff has a price in between, which depends on the hour: the sun that is
// exported at noon is mostly EEG, the evening export is not. With a complete
// export pair (counter and price) the feed-in price of each slot is the blend of
// the EEG share of the export of that hour of the day over the last 28 days at
// the EEG price and the rest at the feed-in tariff of the slot (also for a
// dynamic tariff). An hour with the export of fewer than 7 days keeps the
// feed-in tariff. The blend never exceeds the grid price of the slot, else the
// optimizer would buy from the grid to sell to the community. Without an export
// pair the rates are evcc's.
//
// The share is read from the persisted slots (the EEG counter and the grid
// meter's export, QueryFeedInSplit), once per hour. The blend is published as
// `eegOptimizerFeedIn` for the note on the optimizer page, nil while it is not used.

import (
	"sync"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/db"
)

const (
	// eegFeedInDays is how far back the EEG share of the export is taken
	eegFeedInDays = 28
	// eegFeedInMinDays is how many days with export an hour of the day needs
	eegFeedInMinDays = 7
)

// eegOptimizerFeedIn is what the note on the optimizer page says: the share of the
// export that is EEG (0..1) on average, the EEG price and the mean feed-in tariff
// of the plan, both per kWh
type eegOptimizerFeedIn struct {
	Share      float64 `json:"share"`
	EegPrice   float64 `json:"eegPrice"`
	FeedInRate float64 `json:"feedInPrice"`
}

// eegHour is the export of one hour of the day over the days looked at
type eegHour struct {
	export, eeg float64 // kWh
	days        int     // days with export in this hour
}

type eegOptimizerState struct {
	mu      sync.Mutex
	at      time.Time // the hour the data was read in
	hours   [24]eegHour
	read    bool
	failing bool // the last read failed and was warned about
	// history returns the export in [from,to) per hour, QueryFeedInSplit
	history func(from, to time.Time, aggregate string) ([]metrics.FeedInSplit, error)
}

func (site *Site) eegOptimizer() *eegOptimizerState {
	return &site.custom.eegOptimizer
}

// eegHours returns the export by hour of the day of the last 28 days, read once
// per hour
func (site *Site) eegHours(now time.Time) ([24]eegHour, error) {
	s := site.eegOptimizer()

	s.mu.Lock()
	defer s.mu.Unlock()

	hour := now.Truncate(time.Hour)
	if s.read && s.at.Equal(hour) {
		return s.hours, nil
	}

	history := s.history
	if history == nil {
		if db.Instance == nil {
			return [24]eegHour{}, nil
		}
		history = metrics.QueryFeedInSplit
	}

	rows, err := history(hour.AddDate(0, 0, -eegFeedInDays), hour, "hour")
	if err != nil {
		// the old values stay, the next try is in the next hour, warned once
		s.at, s.read = hour, true
		if !s.failing {
			s.failing = true
			site.log.WARN.Printf("eeg: optimizer feed-in: %v", err)
		}
		return s.hours, nil
	}
	s.failing = false

	var hours [24]eegHour
	for _, r := range rows {
		// only slots with a row of the EEG counter: before it was recorded the share is unknown
		if r.ExportCounted <= 0 {
			continue
		}
		h := &hours[r.Start.Local().Hour()]
		h.export += r.ExportCounted
		h.eeg += r.Eeg
		h.days++
	}

	s.hours, s.at, s.read = hours, hour, true
	return hours, nil
}

// eegFeedInRates returns the feed-in rates with the EEG share of the export at the
// EEG price. Without a complete export pair, or without an hour of enough days,
// it is the rates it was given.
func (site *Site) eegFeedInRates(feedIn, grid api.Rates) api.Rates {
	price := eegPairPrice(site.eeg())
	if price == nil || len(feedIn) == 0 {
		site.publish(keys.EegOptimizerFeedIn, nil)
		return feedIn
	}

	hours, _ := site.eegHours(time.Now())

	var export, eeg, plain float64
	for _, h := range hours {
		if h.days >= eegFeedInMinDays {
			export += h.export
			eeg += h.eeg
		}
	}
	if export <= 0 {
		site.publish(keys.EegOptimizerFeedIn, nil)
		return feedIn
	}

	res := make(api.Rates, len(feedIn))
	for i, r := range feedIn {
		plain += r.Value
		if h := hours[r.Start.Local().Hour()]; h.days >= eegFeedInMinDays && h.export > 0 {
			share := h.eeg / h.export
			blend := share**price + (1-share)*r.Value
			// never above the grid price of the slot: the optimizer would buy at the
			// grid price to sell at the blend
			if g, ok := eegGridCap(grid, r); ok {
				blend = min(blend, max(g, r.Value))
			}
			r.Value = blend
		}
		res[i] = r
	}

	site.publish(keys.EegOptimizerFeedIn, eegOptimizerFeedIn{
		Share:      eeg / export,
		EegPrice:   *price,
		FeedInRate: plain / float64(len(feedIn)),
	})

	return res
}

// eegGridCap is the lowest grid price in the time of the feed-in slot r. The two
// tariffs need not share a raster (15 minutes and an hour, or shifted).
func eegGridCap(grid api.Rates, r api.Rate) (float64, bool) {
	end := r.End
	if !end.After(r.Start) {
		end = r.Start.Add(time.Nanosecond)
	}

	var res float64
	var ok bool
	for _, g := range grid {
		if g.Start.Before(end) && g.End.After(r.Start) && (!ok || g.Value < res) {
			res, ok = g.Value, true
		}
	}
	return res, ok
}
