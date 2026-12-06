package core

// Custom extension: publishes the stored chart colors, see ui/colors_chart.go

import (
	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/ui"
)

// restoreChartColors publishes the stored colors of the fixed charts colors
func (site *Site) restoreChartColors() {
	site.publish(keys.ChartColors, ui.ChartColorList())
}
