package core

import (
	"bytes"
	"strings"
	"testing"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The setting is checked like the feed-in counter, turns off with an empty value
// and is read back after a restart, also without a reachable Home Assistant.
func TestImportEegSetting(t *testing.T) {
	sc, ha := newOmni(t)
	site := sc.site
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })
	t.Cleanup(func() { _ = settings.Delete(keys.ImportEegEntity) })

	ha.states["sensor.eeg_import"] = &haEntity{"12.5", map[string]any{"unit_of_measurement": "kWh"}}
	ha.states["sensor.eeg_power"] = &haEntity{"3", map[string]any{"unit_of_measurement": "W"}}
	ha.states["switch.x"] = &haEntity{"on", map[string]any{"unit_of_measurement": "kWh"}}

	assert.Error(t, site.checkEegEntity("switch.x"), "not a sensor")
	assert.Error(t, site.checkEegEntity("sensor.eeg_power"), "not an energy counter")
	assert.Error(t, site.checkEegEntity("sensor.missing"), "unknown to Home Assistant")
	assert.Empty(t, site.GetEeg().ImportEntity)

	require.NoError(t, site.setEegCounter(site.importEeg(), "sensor.eeg_import"))
	assert.Equal(t, "sensor.eeg_import", site.GetEeg().ImportEntity)
	stored, err := settings.String(keys.ImportEegEntity)
	require.NoError(t, err)
	assert.Equal(t, "sensor.eeg_import", stored)

	// the cycle records it
	site.updateImportEeg()
	require.NotNil(t, site.importEeg().collector)

	// after a restart
	again := &Site{log: util.NewLogger("test")}
	again.custom.peak.conn = site.peak().conn
	again.restoreImportEeg()
	assert.Equal(t, "sensor.eeg_import", again.GetEeg().ImportEntity)

	// off
	require.NoError(t, site.setEegCounter(site.importEeg(), ""))
	assert.Empty(t, site.GetEeg().ImportEntity)
	stored, err = settings.String(keys.ImportEegEntity)
	require.NoError(t, err)
	assert.Empty(t, stored)

	// a restart without a reachable Home Assistant keeps the name
	settings.SetString(keys.ImportEegEntity, "sensor.eeg_import")
	offline := &Site{log: util.NewLogger("test")}
	offline.restoreImportEeg()
	assert.Equal(t, "sensor.eeg_import", offline.GetEeg().ImportEntity)
}

// A failing read is warned once, its return is logged once.
func TestImportEegReadWarnsOnce(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	var buf bytes.Buffer
	site := &Site{log: testLogger(&buf)}
	require.NoError(t, site.applyEegCounter(site.importEeg(), "", false))

	failing := true
	s := site.importEeg()
	s.entity, s.get = "sensor.eeg_import", func() (float64, error) {
		if failing {
			return 0, assert.AnError
		}
		return 1, nil
	}

	for range 3 {
		site.updateImportEeg()
	}
	assert.Equal(t, 1, strings.Count(buf.String(), "WARN"))

	failing = false
	site.updateImportEeg()
	site.updateImportEeg()
	assert.Equal(t, 1, strings.Count(buf.String(), "readable again"))
}
