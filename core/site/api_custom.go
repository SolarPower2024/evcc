package site

import (
	"time"

	"github.com/evcc-io/evcc/core/lm"
	"github.com/evcc-io/evcc/core/lm/profile"
	"github.com/evcc-io/evcc/util/logstash"
)

// CustomAPI is the part of the site api added by this fork. It lives in its own
// file so that upstream changes to API merge without conflicts; API embeds it.
type CustomAPI interface {
	// soc-based grid charging, see core/site_lm.go
	GetBatterySocGridCharge() bool
	SetBatterySocGridCharge(bool) error
	GetBatterySocGridChargeStart() float64
	SetBatterySocGridChargeStart(float64) error
	GetBatterySocGridChargeStop() float64
	SetBatterySocGridChargeStop(float64) error

	// what grid charging goes by, see core/site_lm_grid_mode.go
	GetBatteryGridChargeMode() string
	SetBatteryGridChargeMode(string) error

	// one-time grid charging, see core/site_lm_once.go
	SetBatteryGridChargeOnce(target float64, until time.Time) error
	CancelBatteryGridChargeOnce() error

	// load management shed priorities, see core/site_lm.go
	SetLmPriority(name string, prio int) error

	// load management shed guard, see core/site_lm_guard.go
	GetLmShedGuard() int
	SetLmShedGuard(int) error
	SetLmShedProtected(name string, protected bool) error

	// battery identification, see core/site_battery_ident.go
	GetBatteryIdentUse() bool
	SetBatteryIdentUse(bool) error

	// advanced load management settings, see core/site_lm_advanced.go
	SetLmAdvanced(name string, value float64) error
	GetLmExportForecast() string
	SetLmExportForecast(string) error

	// battery profiles, see core/site_lm_profiles.go
	SaveLmProfile(profile.Profile) (profile.Profile, error)
	DeleteLmProfile(id string) error
	ApplyLmProfile(id string) error

	// the events of the peak status in the battery page, see core/site_lm_events.go
	PeakEvents() []lm.Event

	// debug: the month's peak starts again, see core/site_peak_reset.go
	ResetMonthPeak() error

	// debug: empty the event log, lift the shed locks, see core/site_lm_events.go and site_lm_guard.go
	ClearLmEvents() error
	LmGuardedCount() int
	ReleaseLmGuards() int

	// energy community (EEG): counters and prices of its export and import, see core/site_eeg.go
	GetEeg() Eeg
	SetEeg(Eeg) error

	// absences and trips of a vehicle, see core/site_trips.go
	GetTrips(vehicle string) (Trips, error)
	SetTrips(vehicle string, trips []lm.Trip) (Trips, error)
	SkipTrip(vehicle string, id int, skip bool) (Trips, error)
	SetTripSource(vehicle, source string, consumption float64) (Trips, error)

	// log in daily files, see core/site_logfile.go
	LogFile() logstash.FileState
	SetLogFile(logstash.FileConfig) error

	// snow on pv, see core/site_snow.go
	GetSnowCover() bool
	SetSnowCover(bool) error
	GetSnowAuto() bool
	SetSnowAuto(bool) error

	// statistics gap after a restart: fill it automatically, see core/site_gapfill.go
	GetGapFillAuto() bool
	SetGapFillAuto(bool) error

	// peak shaving, see core/site_peakshaving.go
	GetPeakShaving() bool
	SetPeakShaving(bool) error
	GetPeakShavingLimit() float64
	SetPeakShavingLimit(float64) error

	// capacity tariff, see core/site_peak_tariff.go
	SetPeakTariff(name string, value float64) error

	GetPeakShavingBatteryType() string
	SetPeakShavingBatteryType(string) error
	GetPeakShavingManualEntity() string
	SetPeakShavingManualEntity(string) error
	GetPeakShavingModeEntity() string
	SetPeakShavingModeEntity(string) error
	GetPeakShavingMarstekControl() string
	SetPeakShavingMarstekControl(string) error
	GetPeakShavingRequestEntity() string
	SetPeakShavingRequestEntity(string) error
	GetPeakShavingRequestPowerEntity() string
	SetPeakShavingRequestPowerEntity(string) error
	GetPeakShavingProtSwitch() string
	SetPeakShavingProtSwitch(string) error
	GetPeakShavingProtLimit() string
	SetPeakShavingProtLimit(string) error
	GetPeakShavingProtSoc() string
	SetPeakShavingProtSoc(string) error
	GetPeakShavingWindowSource() string
	SetPeakShavingWindowSource(string) error
	GetPeakShavingWindowSwitch() string
	SetPeakShavingWindowSwitch(string) error
	GetPeakShavingChargeEntity() string
	SetPeakShavingChargeEntity(string) error
	GetPeakShavingChargePower() float64
	SetPeakShavingChargePower(float64) error
	GetPeakShavingCircuit() string
	SetPeakShavingCircuit(string) error
	GetPeakShavingReserve() float64
	SetPeakShavingReserve(float64) error
}

// Eeg is the energy community (EEG): a pair of Home Assistant energy counter and
// price (currency per kWh) for the import and one for the export. A pair counts
// only with both, see core/site_eeg.go. The home battery's mixed price is an
// entity of its own that does not depend on the pairs (core/site_battery_price.go);
// BatteryPrice is its current value (currency per kWh), read only.
type Eeg struct {
	ImportEntity       string   `json:"importEntity"`
	ImportPrice        *float64 `json:"importPrice"`
	ExportEntity       string   `json:"exportEntity"`
	ExportPrice        *float64 `json:"exportPrice"`
	BatteryPriceEntity string   `json:"batteryPriceEntity"`
	BatteryPrice       *float64 `json:"batteryPrice"`
}

// TripLearned is the consumption learned from the charging sessions
type TripLearned struct {
	KmPerPercent float64 `json:"kmPerPercent"`
	Drives       int     `json:"drives"`
}

// TripView is an entry of the list with what it comes to: the percent the trip
// takes, the reserve on arrival and the soc to leave with, the next absence that
// counts and the next departure, which a skip would take out.
type TripView struct {
	lm.Trip
	Need       int        `json:"need"`
	NeedKnown  bool       `json:"needKnown"` // false: a distance without a consumption
	Reserve    int        `json:"reserve"`
	Goal       int        `json:"goal"`
	Next       *lm.Window `json:"next,omitempty"`
	NextDepart *time.Time `json:"nextDepart,omitempty"`
	Skipped    bool       `json:"skipped,omitempty"` // the next departure is skipped
}

// Trips is the list of a vehicle with the way km become percent. KmPerPercent is
// the value of the chosen source, 0 if it has none; Learned and Range are the
// values of the other sources, 0 if they have none. Windows are the absences of
// the next days joined.
type Trips struct {
	Trips        []TripView   `json:"trips"`
	Source       string       `json:"source"`
	Consumption  float64      `json:"consumption"` // kWh per 100 km, for the fixed source
	KmPerPercent float64      `json:"kmPerPercent"`
	Learned      *TripLearned `json:"learned,omitempty"`
	Range        float64      `json:"range,omitempty"`
	Reserve      int          `json:"reserve"` // arrival reserve of an entry without its own
	Windows      []lm.Window  `json:"windows"`
}
