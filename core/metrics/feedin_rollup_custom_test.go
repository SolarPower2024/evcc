package metrics

import (
	"testing"
	"time"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/require"
)

// TestFeedInToolsDropRollup: clearing or recalculating the feed-in of completed days
// drops their rolled up rows, so month and year views read the changed slots
func TestFeedInToolsDropRollup(t *testing.T) {
	for name, change := range map[string]func(from, to time.Time) (int64, error){
		"clear":  ClearFeedIn,
		"recalc": RecalcFeedIn,
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, db.NewInstance("sqlite", ":memory:"))
			require.NoError(t, SetupSchema())
			require.NoError(t, db.Instance.AutoMigrate(new(tariffValue), new(eegPrice)))

			local := time.Local
			time.Local = time.UTC
			t.Cleanup(func() { time.Local = local })

			grid, err := createEntity(Grid, Grid, Grid)
			require.NoError(t, err)
			home, err := createEntity(Home, "home", "home")
			require.NoError(t, err)

			day := func(d, h int) time.Time { return time.Date(2026, 9, d, h, 0, 0, 0, time.UTC) }
			for _, d := range []int{10, 11, 12} {
				require.NoError(t, persist(grid, day(d, 12), 2, 3, nil, false))
				require.NoError(t, persist(home, day(d, 12), 1, 0, nil, false))
				require.NoError(t, db.Instance.Create(&energySum{Start: day(d, 0).Unix(), Meter: grid.Id, Energy: 2, ReturnEnergy: 3}).Error)
				require.NoError(t, db.Instance.Create(&flowDay{Day: day(d, 0).Unix(), Data: "{}"}).Error)
			}

			_, err = change(day(10, 0), day(12, 0))
			require.NoError(t, err)

			var sums []energySum
			require.NoError(t, db.Instance.Find(&sums).Error)
			require.Len(t, sums, 1, "only the day outside the range stays rolled up")
			require.Equal(t, day(12, 0).Unix(), sums[0].Start)

			var flows []flowDay
			require.NoError(t, db.Instance.Find(&flows).Error)
			require.Len(t, flows, 1)
			require.Equal(t, day(12, 0).Unix(), flows[0].Day)
		})
	}
}
