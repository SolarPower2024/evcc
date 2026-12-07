package devtransfer

import "github.com/evcc-io/evcc/core/keys"

// DevTransferApplied is the key of the last give back, shown by evcc custom
const DevTransferApplied = "devTransferApplied"

// stateKeys are the settings entries that are state or statistics, not
// something set in the UI: giving back the settings leaves them as they are.
// Every fork key in core/keys/site_custom.go is either here or in settingKeys,
// TestForkKeysClassified makes a new one choose.
var stateKeys = []string{
	DevTransferApplied,
	keys.PeakMonths,
	keys.PeakResetAt,
	keys.PeakResetPeak,
	keys.LmEvents,
	keys.LmExportForecastID,
	keys.BatterySocGridChargeRunning,
	keys.BatteryGridChargeOnce,
	keys.PeakShavingOwned,
	keys.PeakShavingProtOwned,
	keys.PeakShavingHoldSoc,
	keys.SnowCoverAuto,
	keys.SnowSeen,
	keys.SnowFall,
	keys.SnowFree,
	keys.GridPeakMeter,

	// published only, never stored
	keys.PeakShavingLimit,
	keys.PeakShavingManual,
	keys.PeakShavingActive,
	keys.PeakShavingChargePower,
	keys.PeakShavingChargePowerEffective,
	keys.PeakShavingChargePowerSource,
	keys.PeakShavingPower,
	keys.PeakShavingWindowAvg,
	keys.PeakShavingAllowed,
	keys.PeakShavingWindowEnd,
	keys.PeakShavingSource,
	keys.PeakStatus,
	keys.PeakShavingChargeSetpoint,
	keys.LmStatus,
	keys.LmProfileWallboxes,
	keys.BatteryIdent,
	keys.Eeg,
	keys.EegOptimizerFeedIn,
	keys.SnowAutoAvailable,
}

// settingKeys are the fork keys that are set in the UI and replaced when the
// settings are given back
var settingKeys = []string{
	// absences and trips: per vehicle (the name is appended), replaced with the settings; the range
	// is what the vehicle last showed and is measured again, a per name key cannot be a state key
	keys.TripsPrefix,
	keys.TripSourcePrefix,
	keys.TripConsumPrefix,
	keys.TripRangePrefix,
	keys.ChartColors,
	keys.BatterySocGridCharge,
	keys.BatterySocGridChargeStart,
	keys.BatterySocGridChargeStop,
	keys.BatteryGridChargeMode,
	keys.PeakShaving,
	keys.PeakShavingReserve,
	keys.PeakShavingBatteryType,
	keys.PeakShavingManualEntity,
	keys.PeakShavingModeEntity,
	keys.PeakShavingProtSwitch,
	keys.PeakShavingProtLimit,
	keys.PeakShavingProtSoc,
	keys.PeakShavingWindowSource,
	keys.PeakShavingWindowSwitch,
	keys.PeakShavingCircuit,
	keys.PeakShavingChargeEntity,
	keys.PeakTariff,
	keys.LmPriorities,
	keys.LmShedGuard,
	keys.LmShedProtected,
	keys.LmAdvanced,
	keys.BatteryIdentUse,
	keys.LmProfiles,
	keys.LmProfileActive,
	keys.FeedInEegEntity,
	keys.ImportEegEntity,
	keys.EegExportPrice,
	keys.EegImportPrice,
	keys.BatteryPriceEntity,
	keys.LogFile,
	keys.SnowCover,
	keys.SnowAutoOff,
	keys.GapFillAuto,
}
