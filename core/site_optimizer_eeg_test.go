package core

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eegOptimizerSite is a site with an export pair at 12 ct and a history: per
// entry the hour of the day, the number of days, the export and the EEG energy
// of each of these days in kWh
type eegHistory struct {
	hour, days  int
	export, eeg float64
}

func eegOptimizerSite(t *testing.T, price *float64, history ...eegHistory) (*Site, chan util.Param) {
	t.Helper()

	site := &Site{log: util.NewLogger("test")}
	ch := make(chan util.Param, 16)
	site.valueChan = ch

	if price != nil {
		s := site.eeg()
		s.entity, s.price = "sensor.eeg_export", price
	}

	site.eegOptimizer().history = func(from, to time.Time, aggregate string) ([]metrics.FeedInSplit, error) {
		require.Equal(t, "hour", aggregate)
		assert.Equal(t, 28*24*time.Hour, to.Sub(from))

		var rows []metrics.FeedInSplit
		for _, h := range history {
			for d := range h.days {
				start := time.Date(2026, 9, 1+d, h.hour, 0, 0, 0, time.Local)
				rows = append(rows, metrics.FeedInSplit{Start: start, End: start.Add(time.Hour), Export: h.export, ExportCounted: h.export, Eeg: h.eeg})
			}
		}
		return rows, nil
	}

	return site, ch
}

func hourRates(values map[int]float64) api.Rates {
	var res api.Rates
	for h := range 24 {
		start := time.Date(2026, 10, 10, h, 0, 0, 0, time.Local)
		res = append(res, api.Rate{Start: start, End: start.Add(time.Hour), Value: values[h]})
	}
	return res
}

func lastPublished(t *testing.T, ch chan util.Param) any {
	t.Helper()
	var got util.Param
	select {
	case got = <-ch:
	default:
		require.Fail(t, "nothing published")
	}
	assert.Equal(t, keys.EegOptimizerFeedIn, got.Key)
	return got.Val
}

// The blend per hour of the day: the share of the EEG in the export of that hour
// at the EEG price, the rest at the feed-in tariff of the slot. An hour with fewer
// than 7 days of export keeps the tariff, the input is not changed.
func TestEegFeedInRatesBlend(t *testing.T) {
	site, ch := eegOptimizerSite(t, sitePricePtr(0.12),
		eegHistory{hour: 12, days: 10, export: 4, eeg: 3},   // 75 %
		eegHistory{hour: 13, days: 7, export: 2, eeg: 2},    // 100 %
		eegHistory{hour: 14, days: 7, export: 2, eeg: 0},    // 0 %
		eegHistory{hour: 18, days: 6, export: 1, eeg: 1},    // too few days
		eegHistory{hour: 19, days: 10, export: 0, eeg: 0},   // no export
		eegHistory{hour: 20, days: 10, export: 0.5, eeg: 0}, // regular export only
	)

	// a dynamic feed-in tariff: the slot's own value counts
	in := hourRates(map[int]float64{12: 0.08, 13: 0.10, 14: 0.06, 15: 0.09, 18: 0.20, 19: 0.07, 20: 0.07})
	orig := append(api.Rates(nil), in...)

	out := site.eegFeedInRates(in, nil)
	require.Len(t, out, 24)
	assert.Equal(t, orig, in, "the rates of evcc are not changed")

	assert.InDelta(t, 0.75*0.12+0.25*0.08, out[12].Value, 1e-9)
	assert.InDelta(t, 0.12, out[13].Value, 1e-9)
	assert.InDelta(t, 0.06, out[14].Value, 1e-9)
	assert.InDelta(t, 0.09, out[15].Value, 1e-9, "no history")
	assert.InDelta(t, 0.20, out[18].Value, 1e-9, "fewer than 7 days")
	assert.InDelta(t, 0.07, out[19].Value, 1e-9)
	assert.InDelta(t, 0.07, out[20].Value, 1e-9, "share 0: the tariff")
	for i := range out {
		assert.Equal(t, in[i].Start, out[i].Start)
		assert.Equal(t, in[i].End, out[i].End)
	}

	// the note: energy weighted over the hours that count (12 to 14, 19, 20)
	pub, ok := lastPublished(t, ch).(eegOptimizerFeedIn)
	require.True(t, ok)
	exp := 10*4.0 + 7*2 + 7*2 + 10*0.5
	assert.InDelta(t, (10*3.0+7*2)/exp, pub.Share, 1e-9)
	assert.Equal(t, 0.12, pub.EegPrice)
	var sum float64
	for _, r := range in {
		sum += r.Value
	}
	assert.InDelta(t, sum/24, pub.FeedInRate, 1e-9)
}

// Share 0, 0.5 and 1 of the whole export.
func TestEegFeedInRatesShares(t *testing.T) {
	for _, tc := range []struct{ eeg, want float64 }{
		{0, 0.08},
		{2, 0.10},
		{4, 0.12},
	} {
		site, ch := eegOptimizerSite(t, sitePricePtr(0.12), eegHistory{hour: 12, days: 8, export: 4, eeg: tc.eeg})
		out := site.eegFeedInRates(hourRates(map[int]float64{12: 0.08}), nil)
		assert.InDelta(t, tc.want, out[12].Value, 1e-9)

		pub, ok := lastPublished(t, ch).(eegOptimizerFeedIn)
		require.True(t, ok)
		assert.InDelta(t, tc.eeg/4, pub.Share, 1e-9)
	}
}

// Without an export pair, without a price, without history or with fewer than 7
// days everywhere the rates are evcc's and nothing is blended: the note is off.
func TestEegFeedInRatesInactive(t *testing.T) {
	in := hourRates(map[int]float64{12: 0.08})

	for name, site := range map[string]func() (*Site, chan util.Param){
		"no pair": func() (*Site, chan util.Param) {
			return eegOptimizerSite(t, nil, eegHistory{hour: 12, days: 10, export: 4, eeg: 3})
		},
		"counter without price": func() (*Site, chan util.Param) {
			s, ch := eegOptimizerSite(t, sitePricePtr(0.12), eegHistory{hour: 12, days: 10, export: 4, eeg: 3})
			s.eeg().price = nil
			return s, ch
		},
		"price without counter": func() (*Site, chan util.Param) {
			s, ch := eegOptimizerSite(t, sitePricePtr(0.12), eegHistory{hour: 12, days: 10, export: 4, eeg: 3})
			s.eeg().entity = ""
			return s, ch
		},
		"no history": func() (*Site, chan util.Param) { return eegOptimizerSite(t, sitePricePtr(0.12)) },
		"few days": func() (*Site, chan util.Param) {
			return eegOptimizerSite(t, sitePricePtr(0.12), eegHistory{hour: 12, days: 6, export: 4, eeg: 3})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, ch := site()
			assert.Equal(t, in, s.eegFeedInRates(in, nil))
			assert.Nil(t, lastPublished(t, ch))
		})
	}

	// no database, no history function
	site := &Site{log: util.NewLogger("test")}
	site.eeg().entity, site.eeg().price = "sensor.x", sitePricePtr(0.12)
	assert.Equal(t, in, site.eegFeedInRates(in, nil))
}

// The history is read once per hour.
func TestEegFeedInRatesCachedPerHour(t *testing.T) {
	site, _ := eegOptimizerSite(t, sitePricePtr(0.12), eegHistory{hour: 12, days: 8, export: 4, eeg: 4})

	calls := 0
	read := site.eegOptimizer().history
	site.eegOptimizer().history = func(from, to time.Time, aggregate string) ([]metrics.FeedInSplit, error) {
		calls++
		return read(from, to, aggregate)
	}

	for range 5 {
		site.eegFeedInRates(hourRates(map[int]float64{12: 0.08}), nil)
	}
	assert.Equal(t, 1, calls)
}

// The hook in optimizerRequest: the blend is applied to the rates that become PE,
// the price list of the optimizer, and nothing else uses the rates before.
func TestEegFeedInRatesHookBeforePE(t *testing.T) {
	b, err := os.ReadFile("site_optimizer_request.go")
	require.NoError(t, err)
	src := string(b)

	feedIn := strings.Index(src, "feedIn := feedInRates(")
	blend := strings.Index(src, "feedIn = site.eegFeedInRates(feedIn, grid)")
	pe := strings.Index(src, "PE: scaleAndPrune(feedIn")
	require.True(t, feedIn > 0 && blend > feedIn && pe > blend, "evcc's feed-in rates, the blend, then PE")

}

// The blend is capped at the grid price of the slot (the optimizer would buy to sell);
// a slot without a grid rate, or with a grid price above the blend, is not capped.
func TestEegFeedInRatesCappedAtGridPrice(t *testing.T) {
	site, _ := eegOptimizerSite(t, sitePricePtr(0.14), eegHistory{hour: 12, days: 8, export: 4, eeg: 4})

	in := hourRates(map[int]float64{11: 0.08, 12: 0.08, 13: 0.08})
	grid := hourRates(map[int]float64{11: 0.30, 12: 0.10, 13: 0.10})

	out := site.eegFeedInRates(in, grid)
	assert.InDelta(t, 0.08, out[11].Value, 1e-9, "no history at 11:00")
	assert.InDelta(t, 0.10, out[12].Value, 1e-9, "blend 14 ct above the grid price 10 ct: capped")

	out = site.eegFeedInRates(in, hourRates(map[int]float64{12: 0.30}))
	assert.InDelta(t, 0.14, out[12].Value, 1e-9, "grid price above the blend")

	// a feed-in tariff above the grid price is evcc's, not lowered
	high := hourRates(map[int]float64{12: 0.12})
	out = site.eegFeedInRates(high, hourRates(map[int]float64{12: 0.10}))
	assert.InDelta(t, 0.12, out[12].Value, 1e-9)
}

// Export from before the EEG counter was recorded is not part of the share: a pair
// since 7 days with a history of 28 gives the share of those 7 days.
func TestEegFeedInRatesOnlyCountedSlots(t *testing.T) {
	site, _ := eegOptimizerSite(t, sitePricePtr(0.12))
	site.eegOptimizer().history = func(_, _ time.Time, _ string) ([]metrics.FeedInSplit, error) {
		var rows []metrics.FeedInSplit
		for d := range 28 {
			start := time.Date(2026, 9, 1+d, 12, 0, 0, 0, time.Local)
			row := metrics.FeedInSplit{Start: start, End: start.Add(time.Hour), Export: 4}
			if d >= 21 { // the counter exists for the last 7 days: 3 of 4 kWh EEG
				row.ExportCounted, row.Eeg = 4, 3
			}
			rows = append(rows, row)
		}
		return rows, nil
	}

	out := site.eegFeedInRates(hourRates(map[int]float64{12: 0.08}), nil)
	assert.InDelta(t, 0.75*0.12+0.25*0.08, out[12].Value, 1e-9, "the share of the 7 days with a counter")

	// 6 days with the counter are too few
	site, _ = eegOptimizerSite(t, sitePricePtr(0.12))
	site.eegOptimizer().history = func(_, _ time.Time, _ string) ([]metrics.FeedInSplit, error) {
		var rows []metrics.FeedInSplit
		for d := range 28 {
			start := time.Date(2026, 9, 1+d, 12, 0, 0, 0, time.Local)
			row := metrics.FeedInSplit{Start: start, End: start.Add(time.Hour), Export: 4}
			if d >= 22 {
				row.ExportCounted, row.Eeg = 4, 3
			}
			rows = append(rows, row)
		}
		return rows, nil
	}
	assert.InDelta(t, 0.08, site.eegFeedInRates(hourRates(map[int]float64{12: 0.08}), nil)[12].Value, 1e-9)
}

// A failing read of the history is not repeated within the hour, the values of the
// last good read stay, the failure is warned about once.
func TestEegHoursFailureCachedPerHour(t *testing.T) {
	var buf bytes.Buffer
	site, _ := eegOptimizerSite(t, sitePricePtr(0.12), eegHistory{hour: 12, days: 8, export: 4, eeg: 3})
	site.log = testLogger(&buf)

	good := site.eegOptimizer().history
	calls, fail := 0, false
	site.eegOptimizer().history = func(from, to time.Time, aggregate string) ([]metrics.FeedInSplit, error) {
		calls++
		if fail {
			return nil, errors.New("database locked")
		}
		return good(from, to, aggregate)
	}

	now := time.Date(2026, 10, 10, 9, 10, 0, 0, time.Local)
	hours, err := site.eegHours(now)
	require.NoError(t, err)
	require.Equal(t, 8, hours[12].days)

	// the next hour fails: the old values, one try, one warning
	fail = true
	for range 5 {
		hours, err = site.eegHours(now.Add(time.Hour))
		require.NoError(t, err)
		assert.Equal(t, 8, hours[12].days, "the values of the last good read")
	}
	assert.Equal(t, 2, calls)
	assert.Equal(t, 1, strings.Count(buf.String(), "WARN"))

	// the hour after: one more try, no second warning, then it recovers
	hours, _ = site.eegHours(now.Add(2 * time.Hour))
	assert.Equal(t, 3, calls)
	assert.Equal(t, 1, strings.Count(buf.String(), "WARN"))
	fail = false
	hours, _ = site.eegHours(now.Add(3 * time.Hour))
	assert.Equal(t, 4, calls)
	assert.Equal(t, 8, hours[12].days)

	// a read that fails from the start gives no hours, the rates stay evcc's
	fresh, _ := eegOptimizerSite(t, sitePricePtr(0.12))
	fresh.eegOptimizer().history = func(_, _ time.Time, _ string) ([]metrics.FeedInSplit, error) {
		return nil, errors.New("down")
	}
	in := hourRates(map[int]float64{12: 0.08})
	assert.Equal(t, in, fresh.eegFeedInRates(in, nil))
}

// The cap finds the grid price when the tariffs have another raster: hourly feed-in
// against a grid price per 15 minutes takes the lowest quarter of the hour, a
// feed-in quarter the hour of the grid price that covers it.
func TestEegFeedInRatesCapOtherRaster(t *testing.T) {
	site, _ := eegOptimizerSite(t, sitePricePtr(0.14), eegHistory{hour: 12, days: 8, export: 4, eeg: 4})

	noon := time.Date(2026, 10, 10, 12, 0, 0, 0, time.Local)
	var quarters api.Rates
	for i, v := range []float64{0.30, 0.11, 0.25, 0.30} {
		start := noon.Add(time.Duration(i) * 15 * time.Minute)
		quarters = append(quarters, api.Rate{Start: start, End: start.Add(15 * time.Minute), Value: v})
	}

	in := api.Rates{{Start: noon, End: noon.Add(time.Hour), Value: 0.08}}
	out := site.eegFeedInRates(in, quarters)
	assert.InDelta(t, 0.11, out[0].Value, 1e-9, "hourly feed-in: lowest grid quarter")

	q := api.Rates{{Start: noon.Add(15 * time.Minute), End: noon.Add(30 * time.Minute), Value: 0.08}}
	out = site.eegFeedInRates(q, hourRates(map[int]float64{12: 0.10}))
	assert.InDelta(t, 0.10, out[0].Value, 1e-9, "feed-in quarter: the covering grid hour")
}
