package metrics

// Custom extension: export sold under two feed-in tariffs, see
// core/site_feedin_eeg.go. The EEG counter is persisted by a regular collector
// of group "meter" (monitoring only, never part of a balance), its price per
// 15 minute slot in a table of its own. The split is derived from the persisted
// slots only: EEG = the counter's slot energy, standard feed-in = grid
// export minus EEG, clamped at zero.

import (
	"errors"
	"math"
	"strings"
	"time"

	"github.com/evcc-io/evcc/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FeedInEeg is the name and title of the EEG counter's collector in group Meter
const FeedInEeg = "feedin-eeg"

// ImportEeg is the name and title of the collector of the import from the energy
// community in group Meter, see core/site_import_eeg.go
const ImportEeg = "import-eeg"

type eegPrice struct {
	Timestamp int64    `gorm:"column:ts;uniqueIndex"` // 15min boundary
	Price     *float64 `gorm:"column:price"`          // EEG feed-in price, nil = none
	Import    *float64 `gorm:"column:import"`         // EEG import price, nil = none
	Battery   *float64 `gorm:"column:battery"`        // price of the home battery's energy, nil = none
}

func (eegPrice) TableName() string {
	return "tariffs_eeg"
}

func init() {
	db.Register(func(_ *gorm.DB) error {
		return db.Instance.AutoMigrate(new(eegPrice))
	})
}

// PersistEegPrices stores the EEG feed-in and import price of the slot starting at
// ts, nil = no price of that pair. A price stored before is kept, one that was
// missing is added.
func PersistEegPrices(ts time.Time, export, imp *float64) error {
	return db.Instance.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "ts"}},
		DoUpdates: clause.Assignments(map[string]any{
			"price":  gorm.Expr("COALESCE(tariffs_eeg.price, excluded.price)"),
			"import": gorm.Expr("COALESCE(tariffs_eeg.import, excluded.import)"),
		}),
	}).Create(&eegPrice{Timestamp: ts.Unix(), Price: export, Import: imp}).Error
}

// PersistBatteryPrice stores the price of the home battery's energy for the slot
// starting at ts, see core/site_battery_price.go. A price stored before is kept.
func PersistBatteryPrice(ts time.Time, price float64) error {
	return db.Instance.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "ts"}},
		DoUpdates: clause.Assignments(map[string]any{
			"battery": gorm.Expr("COALESCE(tariffs_eeg.battery, excluded.battery)"),
		}),
	}).Create(&eegPrice{Timestamp: ts.Unix(), Battery: &price}).Error
}

// FeedInSplit is the export of one bucket, split by feed-in tariff. Revenue
// only covers slots with a known price.
type FeedInSplit struct {
	Start           time.Time `json:"start"`
	End             time.Time `json:"end"`
	Export          float64   `json:"export"`   // kWh, grid meter
	Eeg             float64   `json:"eeg"`      // kWh, EEG counter
	Standard        float64   `json:"standard"` // kWh, export minus EEG
	EegRevenue      float64   `json:"eegRevenue"`
	StandardRevenue float64   `json:"standardRevenue"`
	EegPriced       float64   `json:"eegPriced"` // kWh with a known EEG price
	StandardPriced  float64   `json:"standardPriced"`
	ImportEeg       float64   `json:"importEeg"` // kWh, import from the energy community, display only
	// where the import went, slot by slot as in the summary: home and loadpoints, battery
	ImportEegDirect  float64 `json:"importEegDirect"`
	ImportEegBattery float64 `json:"importEegBattery"`
	// ExportCounted is the export of the slots that have a row of the EEG counter: the
	// export before the counter was recorded is no part of an EEG share (not in the route)
	ExportCounted float64 `json:"-"`
}

type feedInSlot struct {
	Ts        int64
	Export    float64
	Eeg       *float64
	FeedIn    *float64
	Price     *float64
	ImportEeg *float64
}

// splitSlot divides a slot's export: EEG as metered, at most the export, the rest
// at the standard feed-in tariff
func splitSlot(export float64, eeg *float64) (float64, float64) {
	var e float64
	if eeg != nil {
		e = *eeg
	}
	e = max(0, min(e, export))
	return e, export - e
}

// QueryFeedInSplit returns the export in [from,to) per bucket of the energy
// history (15m, hour, day, month), oldest first, with the import from the energy
// community (display only). Buckets without export, EEG energy and EEG import are
// left out.
func QueryFeedInSplit(from, to time.Time, aggregate string) ([]FeedInSplit, error) {
	addDuration, ok := aggregateDurations[aggregate]
	if !ok {
		return nil, errors.New("invalid aggregate value")
	}

	var slots []feedInSlot

	err := db.Instance.Raw(`
		SELECT g.ts AS ts, g.return_energy AS export, e.energy AS eeg, t.feedin AS feed_in, p.price AS price, i.energy AS import_eeg
		FROM meters g
		JOIN entities ge ON ge.id = g.meter AND ge."group" = ?
		LEFT JOIN entities ee ON ee."group" = ? AND ee.name = ?
		LEFT JOIN meters e ON e.meter = ee.id AND e.ts = g.ts
		LEFT JOIN tariffs t ON t.ts = g.ts
		LEFT JOIN tariffs_eeg p ON p.ts = g.ts
		LEFT JOIN entities ie ON ie."group" = ? AND ie.name = ?
		LEFT JOIN meters i ON i.meter = ie.id AND i.ts = g.ts
		WHERE g.ts >= ? AND g.ts < ?
		ORDER BY g.ts`,
		Grid, Meter, FeedInEeg, Meter, ImportEeg, from.Unix(), to.Unix(),
	).Scan(&slots).Error
	if err != nil {
		return nil, err
	}

	var imported bool
	var res []FeedInSplit
	for _, s := range slots {
		start := aggregateStarts[aggregate](time.Unix(s.Ts, 0))
		if len(res) == 0 || !res[len(res)-1].Start.Equal(start) {
			res = append(res, FeedInSplit{Start: start, End: addDuration(start)})
		}
		b := &res[len(res)-1]

		eeg, standard := splitSlot(s.Export, s.Eeg)
		b.Export += s.Export
		b.Eeg += eeg
		b.Standard += standard
		if s.Eeg != nil {
			b.ExportCounted += s.Export
		}
		if s.ImportEeg != nil {
			b.ImportEeg += *s.ImportEeg
			imported = imported || *s.ImportEeg > 0
		}

		if s.Price != nil {
			b.EegRevenue += eeg * *s.Price
			b.EegPriced += eeg
		}
		if s.FeedIn != nil {
			b.StandardRevenue += standard * *s.FeedIn
			b.StandardPriced += standard
		}
	}

	if imported {
		// only as far as there are slots: the request may ask for any range
		first, last := time.Unix(slots[0].Ts, 0), time.Unix(slots[len(slots)-1].Ts+slotSeconds, 0)
		if err := splitImportEeg(res, first, last, aggregate); err != nil {
			return nil, err
		}
	}

	out := make([]FeedInSplit, 0, len(res))
	for _, b := range res {
		if b.Export > 0 || b.Eeg > 0 || b.ImportEeg > 0 {
			out = append(out, b)
		}
	}

	return out, nil
}

// splitImportEeg adds to the buckets where the EEG import went. Only the slots tell: in
// the sums of a day or month nothing says which part charged the battery. Days and longer
// buckets take it from the summary, which keeps its completed days (eeg_daily_custom.go).
func splitImportEeg(res []FeedInSplit, from, to time.Time, aggregate string) error {
	if aggregate == "day" || aggregate == "month" {
		for i := range res {
			b := &res[i]
			start, end := b.Start, b.End
			if start.Before(from) {
				start = from
			}
			if end.After(to) {
				end = to
			}
			sum, err := QueryEegSummary(start, end)
			if err != nil {
				return err
			}
			b.ImportEegDirect = sum.ImportHome + sum.ImportLoadpoint
			b.ImportEegBattery = sum.ImportBattery
		}
		return nil
	}

	buckets := make(map[int64]*FeedInSplit, len(res))
	for i := range res {
		buckets[res[i].Start.Unix()] = &res[i]
	}

	return eegSlots(from, to, func(s eegSlot) {
		if s.ImportCount == nil || *s.ImportCount <= 0 {
			return
		}
		if b := buckets[aggregateStarts[aggregate](time.Unix(s.Ts, 0)).Unix()]; b != nil {
			home, lp, bat := slotPv(s.flowSlot).eegImport(*s.ImportCount)
			b.ImportEegDirect += home + lp
			b.ImportEegBattery += bat
		}
	})
}

// ErrInvalidPrice is returned for a price that is not finite or negative
var ErrInvalidPrice = errors.New("invalid price")

// DeleteEegPrices removes the stored EEG prices of the slots in [from,to). The
// count is the number of removed rows. Slots without a price count as without
// revenue in the statistics.
func DeleteEegPrices(from, to time.Time, kind string) (int64, error) {
	col, err := eegPriceColumn(kind)
	if err != nil {
		return 0, err
	}
	if from.IsZero() || to.IsZero() {
		return 0, errors.New("missing from/to")
	}

	// the costs per consumer of rolled up days use these prices, writeDays drops them
	var rows int64
	err = writeDays(from, to, func(tx *gorm.DB) error {
		res := tx.Model(new(eegPrice)).
			Where("ts >= ? AND ts < ? AND "+col+" IS NOT NULL", from.Unix(), to.Unix()).
			Update(strings.Trim(col, `"`), nil)
		if res.Error != nil {
			return res.Error
		}
		rows = res.RowsAffected

		// a row without any price is of no use
		return tx.Where(`ts >= ? AND ts < ? AND price IS NULL AND "import" IS NULL AND battery IS NULL`, from.Unix(), to.Unix()).Delete(new(eegPrice)).Error
	})
	return rows, err
}

// ErrInvalidKind is returned for a price kind other than export, import or battery
var ErrInvalidKind = errors.New("invalid kind")

// eegPriceColumn maps the kind of a price (export, the default, import or battery) to its column
func eegPriceColumn(kind string) (string, error) {
	switch kind {
	case "", "export":
		return "price", nil
	case "import":
		return `"import"`, nil
	case "battery":
		return "battery", nil
	}
	return "", ErrInvalidKind
}

// SetEegPrices sets the price of the stored slots in [from,to). Slots without a
// row stay without a price. The count is the number of changed rows.
func SetEegPrices(from, to time.Time, price float64, kind string) (int64, error) {
	col, err := eegPriceColumn(kind)
	if err != nil {
		return 0, err
	}
	if from.IsZero() || to.IsZero() {
		return 0, errors.New("missing from/to")
	}
	if math.IsNaN(price) || math.IsInf(price, 0) || price < 0 {
		return 0, ErrInvalidPrice
	}

	var rows int64
	err = writeDays(from, to, func(tx *gorm.DB) error {
		res := tx.Model(new(eegPrice)).
			Where("ts >= ? AND ts < ?", from.Unix(), to.Unix()).
			Update(strings.Trim(col, `"`), price)
		rows = res.RowsAffected
		return res.Error
	})
	return rows, err
}
