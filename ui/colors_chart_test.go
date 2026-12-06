package ui

import (
	"testing"

	"github.com/evcc-io/evcc/core/keys"
	"github.com/evcc-io/evcc/db/settings"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChartColors_RoundTrip(t *testing.T) {
	setupDB(t)
	assert.Empty(t, GetChartColors())
	assert.Empty(t, ChartColorList())

	m, err := SetChartColor("grid", "#2563eb")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"grid": "#2563EB"}, m)

	_, err = SetChartColor("pv", "#FFAA00")
	require.NoError(t, err)

	assert.Equal(t, []ChartColor{{"grid", "#2563EB"}, {"pv", "#FFAA00"}}, ChartColorList())

	// empty is the standard color again
	_, err = SetChartColor("grid", "")
	require.NoError(t, err)
	assert.Equal(t, []ChartColor{{"pv", "#FFAA00"}}, ChartColorList())
}

func TestChartColors_NotMixedWithDeviceColors(t *testing.T) {
	setupDB(t)
	require.NoError(t, SaveDeviceColors(map[string]string{"pv": "#111111"}))
	_, err := SetChartColor("pv", "#222222")
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"pv": "#111111"}, GetDeviceColors())
	assert.Equal(t, map[string]string{"pv": "#222222"}, GetChartColors())
}

func TestValidChartColor(t *testing.T) {
	for _, c := range []string{"", "#000000", "#aBc123"} {
		assert.True(t, ValidChartColor(c), c)
	}
	for _, c := range []string{"red", "#fff", "000000", "#12345g", "#1234567", " #123456"} {
		assert.False(t, ValidChartColor(c), c)
	}
}

// stored colors that cannot be read are not overwritten by the next one
func TestChartColors_BrokenStoreStays(t *testing.T) {
	setupDB(t)
	settings.SetString(keys.ChartColors, "{not json")

	assert.Empty(t, GetChartColors())
	_, err := SetChartColor("grid", "#2563EB")
	assert.Error(t, err)

	s, err := settings.String(keys.ChartColors)
	require.NoError(t, err)
	assert.Equal(t, "{not json", s)
}
