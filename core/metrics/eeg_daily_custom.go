package metrics

// Custom extension: the EEG summary of completed days is kept per day, so month
// and year periods of the energy page read a row per day instead of attributing
// every 15min slot again (a year took about a second). It follows evcc's rollup
// (daily.go): a day is taken from here only while evcc has it rolled up (a row in
// meters_flows_daily) and the row here was made from that very rollup (key: a
// hash of evcc's row and the version of this summary). Changes that drop evcc's
// rolled up days drop these as well (hook in deleteDaily); a path that rebuilds
// evcc's row by other means changes its hash. The EEG prices (tariffs_eeg) change
// only through writeDays or, in the database merge of the test version, together
// with dropping the rollup (core/devtransfer/merge.go drops this table too).
// Missing days are summed in one pass when a period is first read and stored
// under evcc's lock, so no change of the slots runs meanwhile.

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"time"

	"github.com/evcc-io/evcc/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// eegDailyVersion changes with what a day sums up to (EegSummary, add), so rows
// of an older version are summed again
const eegDailyVersion = 1

// eegDay is the EEG summary of a local day
type eegDay struct {
	Day  int64  `gorm:"column:day;primaryKey;autoIncrement:false"`
	Key  string `gorm:"column:key"`  // see eegDayKey
	Data string `gorm:"column:data"` // json EegSummary
}

func (eegDay) TableName() string {
	return "eeg_summary_daily"
}

func init() {
	db.Register(func(_ *gorm.DB) error {
		return db.Instance.AutoMigrate(new(eegDay))
	})
}

// eegDayKey ties a row to evcc's rolled up day it was made with
func eegDayKey(flowData string) string {
	h := fnv.New64a()
	h.Write([]byte(flowData))
	return fmt.Sprintf("%d-%x", eegDailyVersion, h.Sum64())
}

// deleteEegDaily drops the cached days in [from,to) along with evcc's rollup
func deleteEegDaily(tx *gorm.DB, from, to int64) error {
	// evcc may drop its rollup before this table is created
	if !tx.Migrator().HasTable(new(eegDay)) {
		return nil
	}
	return tx.Where("day >= ? AND day < ?", from, to).Delete(new(eegDay)).Error
}

// merge adds the summary o
func (r *EegSummary) merge(o EegSummary) {
	r.ImportHome += o.ImportHome
	r.ImportLoadpoint += o.ImportLoadpoint
	r.ImportBattery += o.ImportBattery
	r.CostDelta += o.CostDelta
	r.DeltaEnergy += o.DeltaEnergy
	r.ExportEeg += o.ExportEeg
	r.ExportEegPv += o.ExportEegPv
	r.ExportStandard += o.ExportStandard
	r.EegRevenue += o.EegRevenue
	r.StandardRevenue += o.StandardRevenue
}

// rolledKeys returns the key of each day evcc has rolled up in [from,to)
func rolledKeys(from, to int64) (map[int64]string, error) {
	var rows []flowDay
	if err := db.Instance.Where("day >= ? AND day < ?", from, to).Find(&rows).Error; err != nil {
		return nil, err
	}
	res := make(map[int64]string, len(rows))
	for _, r := range rows {
		res[r.Day] = eegDayKey(r.Data)
	}
	return res, nil
}

// QueryEegSummary returns the EEG part of [from,to). Zero bounds are open ended.
// A period without any EEG price gives zeros.
func QueryEegSummary(from, to time.Time) (EegSummary, error) {
	var res EegSummary

	from, to, err := closeBounds(from, to, slotRange)
	if err != nil || !from.Before(to) {
		return res, err
	}

	keys, err := rolledKeys(from.Unix(), to.Unix())
	if err != nil {
		return res, err
	}

	var rows []eegDay
	if err := db.Instance.Where("day >= ? AND day < ?", from.Unix(), to.Unix()).Find(&rows).Error; err != nil {
		return res, err
	}
	cached := make(map[int64]string, len(rows))
	for _, r := range rows {
		if r.Key == keys[r.Day] {
			cached[r.Day] = r.Data
		}
	}

	// the slots in between the rolled up days
	slots := func(start, end int64) error {
		if start == end {
			return nil
		}
		part, err := eegSummarySlots(time.Unix(start, 0), time.Unix(end, 0))
		res.merge(part)
		return err
	}

	var missing [][2]int64
	gap := from.Unix()
	for _, d := range buckets(from, to, "day") {
		if _, ok := keys[d[0]]; !ok || !wholeDay(d) {
			continue
		}
		if err := slots(gap, d[0]); err != nil {
			return res, err
		}
		gap = d[1]

		data, ok := cached[d[0]]
		if !ok {
			missing = append(missing, d)
			continue
		}
		var day EegSummary
		if err := json.Unmarshal([]byte(data), &day); err != nil {
			return res, err
		}
		res.merge(day)
	}
	if err := slots(gap, to.Unix()); err != nil {
		return res, err
	}

	days, err := eegSummaryDays(missing)
	for _, d := range days {
		res.merge(d)
	}
	return res, err
}

// eegSummaryDays sums the given rolled up days in one pass and stores them
func eegSummaryDays(days [][2]int64) ([]EegSummary, error) {
	if len(days) == 0 {
		return nil, nil
	}

	dailyMu.Lock()
	defer dailyMu.Unlock()

	from, to := days[0][0], days[len(days)-1][1]
	index := make(map[int64]int, len(days))
	for i, d := range days {
		index[d[0]] = i
	}

	res := make([]EegSummary, len(days))
	if err := eegSlots(time.Unix(from, 0), time.Unix(to, 0), func(s eegSlot) {
		if i, ok := index[dayStart(time.Unix(s.Ts, 0)).Unix()]; ok {
			res[i].add(s)
		}
	}); err != nil {
		return res, err
	}

	// evcc's rollup as it is now: a day dropped while waiting for the lock is
	// right in the result, but not to be kept
	keys, err := rolledKeys(from, to)
	if err != nil {
		return res, err
	}

	rows := make([]eegDay, 0, len(days))
	for i, d := range days {
		key, ok := keys[d[0]]
		if !ok {
			continue
		}
		data, err := json.Marshal(res[i])
		if err != nil {
			return res, err
		}
		rows = append(rows, eegDay{Day: d[0], Key: key, Data: string(data)})
	}
	if len(rows) == 0 {
		return res, nil
	}
	return res, db.Instance.Clauses(clause.OnConflict{UpdateAll: true}).CreateInBatches(rows, 500).Error
}
