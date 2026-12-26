package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// a failing query of the summary is a 500, a bad parameter a 400
func TestEegSummaryRouteStatus(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	get := func(q string) int {
		w := httptest.NewRecorder()
		eegSummaryHandler(w, httptest.NewRequest(http.MethodGet, "/eegsummary?"+q, nil))
		return w.Code
	}

	assert.Equal(t, http.StatusBadRequest, get("from=yesterday"))
	// no energy tables: the query fails
	require.NoError(t, db.Instance.Exec("DROP TABLE IF EXISTS meters").Error)
	assert.Equal(t, http.StatusInternalServerError, get(""))
}

// an unknown aggregate is a 400, a failing query a 500
func TestGridChargeRouteStatus(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))
	t.Cleanup(func() { db.Instance = nil })

	get := func(q string) int {
		w := httptest.NewRecorder()
		gridChargeHandler(w, httptest.NewRequest(http.MethodGet, "/gridcharge?"+q, nil))
		return w.Code
	}

	assert.Equal(t, http.StatusBadRequest, get("from=yesterday"))
	assert.Equal(t, http.StatusBadRequest, get("aggregate=week"))
	// no energy tables: the query fails
	require.NoError(t, db.Instance.Exec("DROP TABLE IF EXISTS meters").Error)
	assert.Equal(t, http.StatusInternalServerError, get("aggregate=day"))
}
