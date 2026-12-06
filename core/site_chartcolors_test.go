package core

import (
	"testing"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/ui"
	"github.com/evcc-io/evcc/util"
	"github.com/stretchr/testify/assert"
)

// TestRestoreChartColors: after a start the stored colors are published, restoreCustom
// does it, and without stored colors the list is empty
func TestRestoreChartColors(t *testing.T) {
	t.Cleanup(func() { _, _ = ui.SetChartColor("export", "") })
	// restoreCustom restores everything: keys other tests left behind (e.g. a
	// battery circuit) must not reach it in a shuffled run
	freshSettings(t)

	published := func() any {
		ch := make(chan util.Param, 1000)
		site := &Site{valueChan: ch, log: util.NewLogger("test")}
		site.restoreCustom()
		close(ch)

		var val any
		for p := range ch {
			if p.Key == keys.ChartColors {
				val = p.Val
			}
		}
		return val
	}

	assert.Equal(t, []ui.ChartColor{}, published())

	_, err := ui.SetChartColor("export", "#FFAA00")
	assert.NoError(t, err)
	assert.Equal(t, []ui.ChartColor{{Key: "export", Color: "#FFAA00"}}, published())
}
