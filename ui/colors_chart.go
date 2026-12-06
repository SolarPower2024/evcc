package ui

// Custom extension: the colors of the fixed chart colors (sun, battery, grid, feed-in,
// battery grid charging, energy community import), see core/lm/README.md. They are kept
// apart from the device colors: a device may be called "pv". One color per entry, it
// holds for light and dark; an entry that is not stored is the standard color.

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/evcc-io/evcc/util"
)

// ChartColorKeys are the colors that can be set
var ChartColorKeys = []string{"pv", "battery", "grid", "export", "gridCharge", "eeg"}

var chartColorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// ChartColor is the MQTT-safe publish format (map keys would leak into topic segments)
type ChartColor struct {
	Key   string `json:"key"`
	Color string `json:"color"`
}

var chartColorsMu sync.RWMutex

// ValidChartColor reports whether a color is #RRGGBB or empty (standard color)
func ValidChartColor(color string) bool {
	return color == "" || chartColorRE.MatchString(color)
}

// readChartColors reads the stored colors; none stored is no error. The caller holds the lock.
func readChartColors() (map[string]string, error) {
	m := map[string]string{}
	if err := settings.Json(keys.ChartColors, &m); err != nil && !errors.Is(err, settings.ErrNotFound) {
		return map[string]string{}, err
	}
	return m, nil
}

// GetChartColors returns the stored colors by key. Stored colors that cannot be read are
// logged and read as none.
func GetChartColors() map[string]string {
	chartColorsMu.RLock()
	defer chartColorsMu.RUnlock()
	m, err := readChartColors()
	if err != nil {
		util.NewLogger("ui").ERROR.Printf("chart colors: %v", err)
	}
	return m
}

// SetChartColor stores the color of a key, an empty one removes it. Stored colors that
// cannot be read are an error and stay as they are, they are not overwritten by one color.
func SetChartColor(key, color string) (map[string]string, error) {
	chartColorsMu.Lock()
	defer chartColorsMu.Unlock()

	m, err := readChartColors()
	if err != nil {
		return nil, err
	}

	if color == "" {
		delete(m, key)
	} else {
		m[key] = strings.ToUpper(color)
	}

	clean := make(map[string]string, len(m))
	maps.Copy(clean, m)
	if len(clean) == 0 {
		return clean, settings.Delete(keys.ChartColors)
	}
	return clean, settings.SetJson(keys.ChartColors, clean)
}

// ChartColorList is the published list, sorted by key
func ChartColorList() []ChartColor {
	m := GetChartColors()
	list := make([]ChartColor, 0, len(m))
	for key, color := range m {
		if slices.Contains(ChartColorKeys, key) {
			list = append(list, ChartColor{Key: key, Color: color})
		}
	}
	slices.SortFunc(list, func(a, b ChartColor) int { return strings.Compare(a.Key, b.Key) })
	return list
}
