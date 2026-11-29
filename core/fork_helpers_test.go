package core

import (
	"testing"

	"github.com/evcc-io/evcc/core/metrics"
	"github.com/evcc-io/evcc/core/types"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/stretchr/testify/require"
)

// noSettingsDB keeps the settings in memory for the test. A test that leaves
// its database open (evcc's newDeleteTestSite does) would otherwise make every
// settings.Delete fail with "no such table", depending on the test order.
func noSettingsDB(t *testing.T) {
	t.Helper()
	prev := db.Instance
	db.Instance = nil
	t.Cleanup(func() { db.Instance = prev })
}

// setBatterySoc sets the soc as a successful read of the battery does
func setBatterySoc(site *Site, soc float64) {
	site.battery.Soc = soc
	site.battery.Devices = []types.Measurement{{Soc: &soc}}
}

// freshSettings empties the settings store for a test that restores everything
// (restoreCustom), so keys other tests left behind cannot change its result in
// a shuffled run; the previous store comes back afterwards
func freshSettings(t *testing.T) {
	t.Helper()
	noSettingsDB(t)
	before := settings.All()
	for _, s := range before {
		_ = settings.Delete(s.Key)
	}
	t.Cleanup(func() {
		for _, s := range settings.All() {
			_ = settings.Delete(s.Key)
		}
		for _, s := range before {
			settings.SetString(s.Key, s.Value)
		}
	})
}

// keepSettings restores the settings store after the test: keys it added are
// removed, values it changed are set back
func keepSettings(t *testing.T) {
	t.Helper()
	// a database another test left open would make the restore fail, see noSettingsDB
	noSettingsDB(t)
	before := make(map[string]string)
	for _, s := range settings.All() {
		before[s.Key] = s.Value
	}
	t.Cleanup(func() {
		for _, s := range settings.All() {
			if v, ok := before[s.Key]; !ok {
				_ = settings.Delete(s.Key)
			} else if v != s.Value {
				settings.SetString(s.Key, v)
			}
		}
	})
}

// metricsDB opens an in-memory database with the metrics tables for the test and
// closes it afterwards, so it cannot reach tests that run later in a shuffled run
func metricsDB(t *testing.T) {
	t.Helper()
	prev := db.Instance
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	require.NoError(t, metrics.SetupSchema())
	t.Cleanup(func() {
		if sqlDB, err := db.Instance.DB(); err == nil {
			sqlDB.Close()
		}
		db.Instance = prev
	})
}
