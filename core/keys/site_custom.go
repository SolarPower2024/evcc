package keys

// Keys added by this fork. They live here rather than in site.go, so that
// upstream changes to that file merge without conflicts.
const (
	// soc-based battery grid charging
	BatterySocGridCharge        = "batterySocGridCharge"
	BatterySocGridChargeStart   = "batterySocGridChargeStart"
	BatterySocGridChargeStop    = "batterySocGridChargeStop"
	BatterySocGridChargeRunning = "batterySocGridChargeRunning" // hysteresis state, not published
	BatteryGridChargeOnce       = "batteryGridChargeOnce"       // one-time grid charging, see core/site_lm_once.go
	BatteryGridChargeBlocked    = "batteryGridChargeBlocked"    // published: why grid charging asks and does not charge, see core/site_lm_grid_blocked.go
	BatteryGridChargeMode       = "batteryGridChargeMode"       // grid charging by soc, price or both, see core/site_lm_grid_mode.go

	// battery peak shaving
	PeakShaving                     = "peakShaving"
	PeakShavingLimit                = "peakShavingLimit" // published only, the limit is evcc's, see core/site_peak_limit.go
	PeakShavingReserve              = "peakShavingReserve"
	PeakShavingOwned                = "peakShavingOwned"              // evcc holds the battery: the manual control (marstek), not published
	PeakShavingBatteryType          = "peakShavingBatteryType"        // byd or marstek, see core/site_peak_omni.go
	PeakShavingManualEntity         = "peakShavingManualEntity"       // Home Assistant switch of the manual control (marstek)
	PeakShavingModeEntity           = "peakShavingModeEntity"         // Home Assistant select of the forced mode (marstek)
	PeakShavingManual               = "peakShavingManual"             // published: the forced mode evcc holds, empty = not controlling
	PeakShavingMarstekControl       = "peakShavingMarstekControl"     // how a marstek is driven: manual (manual control, forced mode) or request, see core/site_peak_request.go
	PeakShavingRequestEntity        = "peakShavingRequestEntity"      // Home Assistant select of the request (marstek, request)
	PeakShavingRequestPowerEntity   = "peakShavingRequestPowerEntity" // Home Assistant number of the grid charge power (marstek, request)
	PeakShavingProtSwitch           = "peakShavingProtSwitch"         // Home Assistant switch of the external peak shaving (marstek: Omnibattery, byd: evcc Peak Fronius)
	PeakShavingProtLimit            = "peakShavingProtLimit"          // number entity of its limit
	PeakShavingProtSoc              = "peakShavingProtSoc"            // number entity of its soc threshold
	PeakShavingProtOwned            = "peakShavingProtOwned"          // evcc turned its peak shaving on, not published
	PeakShavingHoldSoc              = "peakShavingHoldSoc"            // its soc threshold before the optimizer's hold raised it, not published
	PeakShavingWindowSource         = "peakShavingWindowSource"       // who measures the 15 minute window: evcc or ha, see core/site_peak_window.go
	PeakShavingWindowSwitch         = "peakShavingWindowSwitch"       // optional Home Assistant switch of the window
	PeakShavingActive               = "peakShavingActive"
	PeakShavingChargePower          = "peakShavingChargePower"
	PeakShavingChargePowerEffective = "peakShavingChargePowerEffective"
	PeakShavingChargePowerSource    = "peakShavingChargePowerSource"
	PeakShavingCircuit              = "peakShavingCircuit"
	PeakShavingPower                = "peakShavingPower"
	PeakShavingWindowAvg            = "peakShavingWindowAvg"
	PeakShavingAllowed              = "peakShavingAllowed"        // grid power allowed for the rest of the window
	PeakShavingWindowEnd            = "peakShavingWindowEnd"      // end of the running window
	PeakShavingSource               = "peakShavingSource"         // where the window's energy comes from: meter, entity or power
	PeakMonths                      = "peakMonths"                // monthly peak statistics
	PeakResetAt                     = "peakResetAt"               // Unix seconds of the last reset of the month's peak, see core/site_peak_reset.go
	PeakResetPeak                   = "peakResetPeak"             // the month's highest quarter hour since that reset in W, see core/site_peak_reset.go
	PeakStatus                      = "peakStatus"                // what peak shaving does with the battery and why, see core/site_peak_status.go
	PeakShavingChargeEntity         = "peakShavingChargeEntity"   // grid charge power target
	PeakShavingChargeSetpoint       = "peakShavingChargeSetpoint" // grid charge power written, 0 = not charging
	PeakTariff                      = "peakTariff"                // capacity tariff, see core/site_peak_tariff.go

	// load management shed priorities
	LmPriorities = "lmPriorities"

	// load management shed guard: minutes a shed loadpoint stays off, and which
	LmShedGuard     = "lmShedGuard"
	LmShedProtected = "lmShedProtected"

	// advanced load management settings, see core/site_lm_advanced.go
	LmAdvanced = "lmAdvanced"

	// id of this instance as writer of the export forecast entity, see core/site_lm_export_forecast.go
	LmExportForecastID = "lmExportForecastID"

	// battery identification, see core/site_battery_ident.go
	BatteryIdent    = "batteryIdent"    // published: measured capacity and efficiency
	BatteryIdentUse = "batteryIdentUse" // the measured values are used

	// load management overview: every load's state and the event log, see core/site_lm_status.go
	LmStatus = "lmStatus"

	// load management event log, stored as json, see core/site_lm_events.go
	LmEvents = "lmEvents"

	// battery profiles, see core/site_lm_profiles.go
	LmProfiles         = "lmProfiles"
	LmProfileActive    = "lmProfileActive"
	LmProfileWallboxes = "lmProfileWallboxes" // loadpoints a profile can set the solar share of

	// energy community (EEG), see core/site_eeg.go: a counter and a price each for
	// the export (core/site_feedin_eeg.go) and the import (core/site_import_eeg.go)
	FeedInEegEntity = "feedInEegEntity" // Home Assistant energy counter of the EEG export
	ImportEegEntity = "importEegEntity" // Home Assistant energy counter of the EEG import
	EegExportPrice  = "eegExportPrice"  // EEG feed-in price, currency per kWh
	EegImportPrice  = "eegImportPrice"  // EEG import price, currency per kWh
	Eeg             = "eeg"             // published: both pairs, counter and price

	// price of the home battery's energy, see core/site_battery_price.go
	BatteryPriceEntity = "batteryPriceEntity" // Home Assistant entity of the mixed price per kWh

	// published: the blended export price of the optimizer, see core/site_optimizer_eeg.go
	EegOptimizerFeedIn = "eegOptimizerFeedIn"

	// colors of the fixed chart colors, stored as json and published as a list, see ui/colors_chart.go
	ChartColors = "chartColors"

	// log in daily files, see core/site_logfile.go
	LogFile = "logFile"

	// snow on pv, the optimizer plans without solar yield, see core/site_snow.go
	SnowCover = "snowCover"

	// snow on pv, detected from the weather, see core/site_snow_auto.go
	SnowAutoOff       = "snowAutoOff"       // setting: detection from the weather off (not set: on)
	SnowCoverAuto     = "snowCoverAuto"     // the switch was turned on automatically
	SnowAutoAvailable = "snowAutoAvailable" // published: an Open-Meteo solar forecast gives the location
	SnowSeen          = "snowSeen"          // end of the last snow already counted
	SnowFall          = "snowFall"          // end of the last quarter hour of snowfall at the location
	SnowFree          = "snowFree"          // the roof was last reported free (measurement or by hand)
)

// fill the gap a downtime leaves in the statistics, see core/site_gapfill.go
const (
	GapFillAuto = "gapFillAuto" // setting: fill the gap once after a restart (default on)
)

// monthly peak from the main circuit's meter, see core/site_peak_circuit.go
const (
	GridPeakMeter = "gridPeakMeter" // the circuit meter the peak collector recorded last
)

// absences and trips of a vehicle, the vehicle's name is appended, see core/site_trips.go
const (
	TripsPrefix      = "lm.trips."       // the entries as json
	TripSourcePrefix = "lm.tripsource."  // where km become percent: sessions, range or fixed
	TripConsumPrefix = "lm.consumption." // fixed consumption in kWh per 100 km
	TripRangePrefix  = "lm.range."       // km per percent the vehicle's range last showed
)
