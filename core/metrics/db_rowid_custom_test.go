package metrics

import (
	"testing"

	"github.com/evcc-io/evcc/db"
	"github.com/stretchr/testify/require"
)

// custom: a database from before evcc 0.320 (meters with rowid) is still rebuilt on start.
// Installations may skip versions, so this migration has to stay in the fork up to and
// including evcc 0.325, even if evcc drops it earlier. Delete this test after that.
func TestForkKeepsMeterRowidMigration(t *testing.T) {
	require.NoError(t, db.NewInstance("sqlite", ":memory:"))

	for _, stmt := range []string{
		"DROP TABLE meters",
		"INSERT INTO entities (id, `group`, name, title) VALUES (2, 'grid', 'db:1', 'grid')",
		"CREATE TABLE \"meters\"  (`meter` integer,`ts` integer,\"energy\" real,\"return_energy\" real, `soc_temp` real, `recovered` numeric,CONSTRAINT `fk_meters_entity` FOREIGN KEY (`meter`) REFERENCES `entities`(`id`))",
		"CREATE UNIQUE INDEX `meters_meter_ts` ON `meters`(`meter`,`ts`)",
		"INSERT INTO meters VALUES (2, 900, 0.25, 0.1, NULL, 0)",
	} {
		require.NoError(t, db.Instance.Exec(stmt).Error, stmt)
	}

	require.NoError(t, SetupSchema())

	var ddl string
	require.NoError(t, db.Instance.Raw(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'meters'`).Scan(&ddl).Error)
	require.Contains(t, ddl, "WITHOUT ROWID")

	var rows []meter
	require.NoError(t, db.Instance.Find(&rows).Error)
	require.Equal(t, []meter{{Meter: 2, Timestamp: 900, Energy: 0.25, ReturnEnergy: 0.1}}, rows)
}
