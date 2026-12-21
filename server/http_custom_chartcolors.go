package server

// Custom extension: the route of the chart colors, see ui/colors_chart.go

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/core/site"
	"github.com/evcc-io/evcc/ui"
)

// chartColorHandler sets the color of one fixed chart color, an empty color is the
// standard again, and publishes the list
func chartColorHandler(site site.API) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key   string `json:"key"`
			Color string `json:"color"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
			jsonError(w, http.StatusBadRequest, err)
			return
		}
		if !slices.Contains(ui.ChartColorKeys, req.Key) {
			jsonError(w, http.StatusBadRequest, errors.New("unknown key"))
			return
		}
		if !ui.ValidChartColor(req.Color) {
			jsonError(w, http.StatusBadRequest, errors.New("invalid hex color"))
			return
		}

		m, err := ui.SetChartColor(req.Key, req.Color)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, err)
			return
		}

		site.Publish(keys.ChartColors, ui.ChartColorList())
		jsonWrite(w, m)
	}
}
