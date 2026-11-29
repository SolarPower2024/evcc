package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestRollupTableNames: core/devtransfer drops the rolled up days by these table
// names (dropRollup), a rename by evcc has to show here
func TestRollupTableNames(t *testing.T) {
	assert.Equal(t, "meters_daily", energySum{}.TableName())
	assert.Equal(t, "meters_flows_daily", flowDay{}.TableName())
}
