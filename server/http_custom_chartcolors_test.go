package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/evcc-io/evcc/core"
	"github.com/evcc-io/evcc/db"
	"github.com/evcc-io/evcc/ui"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
)

// TestChartColorRoute: a color is stored and reset by an empty one, an unknown key
// or a color that is not #RRGGBB is a 400 and changes nothing; the device colors stay
func TestChartColorRoute(t *testing.T) {
	// settings in memory only: another test may leave a database without the settings table
	prev := db.Instance
	db.Instance = nil
	t.Cleanup(func() { db.Instance = prev })

	r := mux.NewRouter()
	for _, rt := range customSiteRoutes(core.NewSite()) {
		r.Methods(rt.Method).Path(rt.Pattern).Handler(rt.HandlerFunc)
	}
	t.Cleanup(func() { _, _ = ui.SetChartColor("grid", "") })

	do := func(body string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/chartcolors", strings.NewReader(body)))
		return w.Code
	}

	assert.Equal(t, http.StatusOK, do(`{"key":"grid","color":"#2563eb"}`))
	assert.Equal(t, map[string]string{"grid": "#2563EB"}, ui.GetChartColors())

	for _, body := range []string{
		`{"key":"sun","color":"#2563EB"}`,
		`{"key":"","color":"#2563EB"}`,
		`{"key":"grid","color":"blue"}`,
		`{"key":"grid","color":"#2563EB00"}`,
		`not json`,
		`{"key":"grid","x":"` + strings.Repeat("a", 5000) + `","color":"#2563EB"}`,
	} {
		assert.Equal(t, http.StatusBadRequest, do(body), body)
	}
	assert.Equal(t, map[string]string{"grid": "#2563EB"}, ui.GetChartColors())
	assert.Empty(t, ui.GetDeviceColors())

	assert.Equal(t, http.StatusOK, do(`{"key":"grid","color":""}`))
	assert.Empty(t, ui.GetChartColors())
}
