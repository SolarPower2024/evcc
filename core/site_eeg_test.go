package core

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func eegPrice(v float64) *float64 { return &v }

// A pair needs counter and price or none of them, the price is a number of at
// least 0 (0 is a price). Nothing is applied when a pair is wrong.
func TestEegPairRule(t *testing.T) {
	sc, ha := newOmni(t)
	s := sc.site
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })
	t.Cleanup(func() {
		for _, k := range []string{keys.FeedInEegEntity, keys.ImportEegEntity, keys.EegExportPrice, keys.EegImportPrice} {
			_ = settings.Delete(k)
		}
	})

	ha.states["sensor.eeg_export"] = &haEntity{"12.5", map[string]any{"unit_of_measurement": "kWh"}}
	ha.states["sensor.eeg_import"] = &haEntity{"7", map[string]any{"unit_of_measurement": "kWh"}}

	// counter alone, price alone
	assert.ErrorContains(t, s.SetEeg(site.Eeg{ExportEntity: "sensor.eeg_export"}), "go together")
	assert.ErrorContains(t, s.SetEeg(site.Eeg{ImportPrice: eegPrice(0.14)}), "go together")
	assert.Error(t, s.SetEeg(site.Eeg{ImportEntity: "sensor.eeg_import", ImportPrice: eegPrice(-0.01)}))
	assert.Error(t, s.SetEeg(site.Eeg{ImportEntity: "sensor.missing", ImportPrice: eegPrice(0.14)}))
	assert.Equal(t, site.Eeg{}, s.GetEeg(), "a refused request changes nothing")

	// one pair is enough, the other stays off
	require.NoError(t, s.SetEeg(site.Eeg{ImportEntity: "sensor.eeg_import", ImportPrice: eegPrice(0.14)}))
	assert.Equal(t, site.Eeg{ImportEntity: "sensor.eeg_import", ImportPrice: eegPrice(0.14)}, s.GetEeg())

	// 0 is a price
	require.NoError(t, s.SetEeg(site.Eeg{ExportEntity: "sensor.eeg_export", ExportPrice: eegPrice(0)}))
	assert.Equal(t, site.Eeg{ExportEntity: "sensor.eeg_export", ExportPrice: eegPrice(0)}, s.GetEeg())

	// both pairs, then a price changes while Home Assistant does not know the counters any more
	require.NoError(t, s.SetEeg(site.Eeg{
		ImportEntity: "sensor.eeg_import", ImportPrice: eegPrice(0.14),
		ExportEntity: "sensor.eeg_export", ExportPrice: eegPrice(0),
	}))
	delete(ha.states, "sensor.eeg_import")
	delete(ha.states, "sensor.eeg_export")
	require.NoError(t, s.SetEeg(site.Eeg{
		ImportEntity: "sensor.eeg_import", ImportPrice: eegPrice(0.15),
		ExportEntity: "sensor.eeg_export", ExportPrice: eegPrice(0),
	}))
	assert.Equal(t, 0.15, *s.GetEeg().ImportPrice)
	// a new counter is checked, and nothing of the request is stored if it fails
	assert.Error(t, s.SetEeg(site.Eeg{
		ImportEntity: "sensor.eeg_import", ImportPrice: eegPrice(0.99),
		ExportEntity: "sensor.unknown", ExportPrice: eegPrice(0),
	}))
	assert.Equal(t, 0.15, *s.GetEeg().ImportPrice)
	assert.Equal(t, "sensor.eeg_export", s.GetEeg().ExportEntity)
	ha.states["sensor.eeg_import"] = &haEntity{"7", map[string]any{"unit_of_measurement": "kWh"}}
	ha.states["sensor.eeg_export"] = &haEntity{"12.5", map[string]any{"unit_of_measurement": "kWh"}}
	require.NoError(t, s.SetEeg(site.Eeg{
		ImportEntity: "sensor.eeg_import", ImportPrice: eegPrice(0.14),
		ExportEntity: "sensor.eeg_export", ExportPrice: eegPrice(0),
	}))

	// restart: entities and prices are back, without a reachable Home Assistant too
	again := &Site{log: util.NewLogger("test")}
	again.custom.peak.conn = s.peak().conn
	again.restoreFeedInEeg()
	again.restoreImportEeg()
	again.restoreEegPrices()
	assert.Equal(t, s.GetEeg(), again.GetEeg())
	assert.Equal(t, "sensor.eeg_export", again.GetEeg().ExportEntity)

	// off again: counters and prices are removed
	require.NoError(t, s.SetEeg(site.Eeg{}))
	assert.Equal(t, site.Eeg{}, s.GetEeg())
	assert.False(t, settings.Exists(keys.EegExportPrice))
	assert.False(t, settings.Exists(keys.EegImportPrice))
}

// The price of a complete pair is stored per slot, once. A price entered later
// joins the row of the slot, a price stored before stays. An incomplete pair
// stores nothing.
func TestEegPersistPrices(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	s := &Site{log: util.NewLogger("test")}
	rows := func() (n int64) {
		require.NoError(t, db.Instance.Table("tariffs_eeg").Count(&n).Error)
		return n
	}

	now := time.Date(2026, 9, 10, 12, 5, 0, 0, time.UTC)

	// price alone, counter alone: nothing
	s.eeg().price = eegPrice(0.08)
	s.importEeg().entity = "sensor.eeg_import"
	s.persistEegPrices(now)
	assert.Zero(t, rows())

	// export pair complete
	s.eeg().entity = "sensor.eeg_export"
	s.persistEegPrices(now)
	s.persistEegPrices(now.Add(time.Minute))
	assert.EqualValues(t, 1, rows())

	// the import price comes while the slot runs
	s.setEegPrice(s.importEeg(), keys.EegImportPrice, eegPrice(0.14))
	s.setEegPrice(s.eeg(), keys.EegExportPrice, eegPrice(0.09))
	s.persistEegPrices(now.Add(2 * time.Minute))

	var res []struct {
		Ts     int64
		Price  *float64
		Import *float64
	}
	require.NoError(t, db.Instance.Table("tariffs_eeg").Find(&res).Error)
	require.Len(t, res, 1)
	assert.Equal(t, now.Truncate(15*time.Minute).Unix(), res[0].Ts)
	assert.InDelta(t, 0.08, *res[0].Price, 1e-9, "the price stored first stays")
	assert.InDelta(t, 0.14, *res[0].Import, 1e-9)

	// next slot: both of the current prices
	s.persistEegPrices(now.Add(15 * time.Minute))
	assert.EqualValues(t, 2, rows())
}
