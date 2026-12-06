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

	// uploaded load profile for the home forecast, see core/site_load_manual.go
	SetLmHomeProfile(name string, data []byte) error
	DeleteLmHomeProfile() error
	LmHomeProfileCsv() []byte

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
	GetPeakShavingProtSwitch() string
	SetPeakShavingProtSwitch(string) error
	GetPeakShavingProtLimit() string
	SetPeakShavingProtLimit(string) error
	GetPeakShavingProtSoc() string
	SetPeakShavingProtSoc(string) error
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
