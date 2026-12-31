# Fork extensions: load management, battery and peak shaving

What this fork (SolarPower2024/evcc, branch `load-peak-features`) adds on top
of evcc. Everything is inert until configured, so an unconfigured installation
behaves exactly like evcc. Everything is set up in the ui, nothing in
`evcc.yaml`; Home Assistant is reached through the add-on's supervisor
connection.

Part 1 describes the features in short, part 2 how the fork is kept maintainable.
Details and reasons are in the wiki of the working folder.

**Part 1: features**

1. [Load management priorities](#1-load-management-priorities)
2. [Battery in load management](#2-battery-in-load-management)
3. [Switch devices](#3-switch-devices)
4. [Heater in stages](#4-heater-in-stages)
5. [Shed guard](#5-shed-guard)
6. [Loads not following their limit](#6-loads-not-following-their-limit)
7. [Circuit limits](#7-circuit-limits)
8. [Loads and events in the dialog](#8-loads-and-events-in-the-dialog)
9. [Phase switching: 1p currents and delays](#9-phase-switching-1p-currents-and-delays)
10. [Battery grid charging by soc and one-time](#10-battery-grid-charging-by-soc-and-one-time)
11. [Peak shaving](#11-peak-shaving)
12. [Battery profiles](#12-battery-profiles)
13. [Home consumption forecast](#13-home-consumption-forecast)
14. [Battery identification](#14-battery-identification)
15. [Energy community (EEG)](#15-energy-community-eeg)
16. [Optimizer inputs](#16-optimizer-inputs)
17. [Advanced settings](#17-advanced-settings)
18. [Log file](#18-log-file)
19. [Snow on PV](#19-snow-on-pv)
20. [Split grid tariff](#20-split-grid-tariff)
21. [Debug](#21-debug)
23. [Charge planner power](#23-charge-planner-power)
24. [Statistics gaps](#24-statistics-gaps)
25. [Absences and trips](#25-absences-and-trips)

**Part 2: maintenance**

- [Rules](#rules)
- [Upstream touch points](#upstream-touch-points)
- [Own files](#own-files)
- [Taking in a new evcc version](#taking-in-a-new-evcc-version)
- [Tests](#tests)

---

## 1. Load management priorities

evcc's circuits serve requests first come, first served. A priority puts an order on that: **lower is
shed first**. One number per loadpoint ranks pv surplus and shedding alike, set by drag under
*Lastmanagement-Details → Prioritäten* or in the loadpoint settings; on equal priorities nothing changes.
A load the circuit denies records its unserved demand, loads below it give way on their next update, so
the freed power is there one cycle later. A higher load never exceeds the circuit limit, and only loads
that draw through the overloaded circuit count. The check runs inside evcc's `setLimit` (`lmCircuit`).

Files: `core/lm/` (`lm.go`, one `lm.Manager` per site), `core/loadpoint_lm.go`, `core/site_lm.go`,
`assets/js/utils/lmPriorityOrder.ts`.

## 2. Battery in load management

evcc itself checks grid charging of the home battery against the main circuit and holds the battery when
the circuit is over its limit; the battery has no priority and is never shed. The fork adds the phases to
that check and, with an entity for the charge power (*Lastmanagement-Details → Batterie → Netzladen*),
writes a setpoint trimmed to the room of the running 15 minute window. The setpoint is not trimmed to the
circuit: while evcc's check refuses, it is 0. The expected power is evcc's own setting of the battery
device; without a known power, charging through the entity stays off.

Files: `gridChargeGate` in `core/site_lm.go`, `core/site_lm_advanced.go`, `BatteryConfigModal.vue`,
`BatteryGridChargeForm.vue`.

## 3. Switch devices

A switch device (smart plug, heater switch) draws its full power or nothing, so it only switches on when
its whole power fits the circuit's power and current limits. Its power is, in this order: the measurement
while it draws, the configured *Leistung* (`ratedpower`), the last measurement, the nominal maximum
current on the active phases. Without a power sensor the configured power is reported while on and
counts as measured, unlike in [4](#4-heater-in-stages).

Files: `core/loadpoint_lm.go`, `charger/switchsocket_lm.go`.

## 4. Heater in stages

A heater with one switch per stage runs as one loadpoint on evcc's charger `staged-heater`; the template
*Home Assistant Heizstab in Stufen* renders the same charger from one form. Load management steps it down
stage by stage, at once; in pv mode a stage only goes after the disable delay, and a stage is added at
the earliest a minute after the last change. Power that is not measured is an assumption: control and
circuits use it, home consumption, energy flow and sessions do not (`chargePowerEstimated`). A stage draws
its whole current on its own phase, so the circuit is asked for that, not for the mean over the phases.

Files: `charger/staged-heater_lm.go`, `core/loadpoint_stages.go`, `server/http_config_custom.go`,
`templates/definition/charger/homeassistant-stages.yaml`.

## 5. Shed guard

*Lastmanagement-Details → Abwurfschutz*: a protected loadpoint that load management switched off stays off
for the set minutes (0 = off, up to 120), so a heater does not flap around the limit. Only switching off a
running load counts. While held off it asks for nothing.

Files: `core/lm/guard.go`, `core/site_lm_guard.go`.

## 6. Loads not following their limit

Shedding from the bottom relies on the lower loads giving way. A load that draws more than it was last
allowed (300 W or 10 % tolerance) on an overloaded circuit for 3 cycles is no longer counted on, and the
next load up is cut. It counts again once it follows.

Files: `core/lm/follow.go`, `core/site_lm_follow.go`.

## 7. Circuit limits

The circuits limit with the values of their configuration, as in evcc; the fork never changes them at
runtime. What load management grants a load, it often draws only seconds later, and the next load would be
granted the same gap: a granted increase therefore stays reserved for a minute, on each circuit level the
load draws through. The reservation limits increases only and is not extended by the same grant again.

Files: `core/lm/start.go`, `core/circuit/circuit_custom.go`.

## 8. Loads and events in the dialog

*Mehr → Peak Shaving* (*Mehr → Lastmanagement* without peak shaving) shows every load with its state, what
it waits for, battery grid charging and the last events. The status `lmStatus` is published at the end of
every cycle and never feeds back into decisions. The event log keeps 7 days, at most 300 peak events and
20 others, and survives a restart; `GET /api/peakshaving/events` answers all of it.

Files: `core/lm/status.go`, `core/site_lm_status.go`, `core/site_lm_events.go`,
`assets/js/components/LoadManagement/`, `PeakStatusLoads.vue` and `peakDialog.ts` in
`assets/js/components/Battery/`, `assets/js/utils/optimizerAutomatic.ts`.

## 9. Phase switching: 1p currents and delays

A loadpoint with phase switching can have its own min and max current for 1p (loadpoint settings,
*Elektrik*); the regular range is then the 3p range. Two optional delays set how long the surplus has to
allow or miss 3p before switching. After a switch the limits of the new phase count apply right away, and
fast charging and battery boost check the circuit with the 3p minimum. Names and settings keys follow
evcc PR 32505, so an evcc version can take the values over. Empty fields leave evcc's behaviour.

Files: `core/loadpoint_phasecurrents.go`, `core/loadpoint/config_custom.go`,
`core/keys/loadpoint_custom.go`, `PhaseSwitchFields.vue`.

## 10. Battery grid charging by soc and one-time

On the battery page: *Netzladen nach SoC* charges from a start to a stop soc, *Einmalig laden* once up to
a soc, right away or by a time in the cheapest slots before it. *Netzladen nach* (`both`, `soc`, `price`)
chooses which cards show; choosing one ends the other. Every request passes the same gate: a running peak
pauses it, then evcc's circuit check decides; the cards say why charging waits. Nothing acts before the
first soc read, and a soc older than 5 minutes pauses soc-based and one-time charging. With a charge power
entity a grid charge power below 500 W never charges; the setting says so.

Files: `core/site_lm.go`, `core/site_lm_once.go`, `core/site_lm_grid_mode.go`,
`core/site_lm_grid_blocked.go`, `core/site_lm_soc_age.go`, `assets/js/utils/gridChargeMode.ts`,
`assets/js/utils/socSteps.ts`.

## 11. Peak shaving

A capacity tariff bills the month's highest 15 minute average. The battery's lower soc range is a reserve
for such peaks. evcc does not regulate the discharge: a controller in Home Assistant does (Omnibattery for
a Marstek, the integration evcc Peak Fronius for a BYD), and evcc writes its soc threshold, limit and
switch. The limit is the power the running clock-aligned window still allows, or the plain peak limit where
the controller measures the window itself (*15-min-Messung*).

- The peak limit is evcc's *Netzbezugsspitze*; once the month has a higher peak, the battery's limit is that.
- A vehicle in fast mode lifts evcc's limit for the whole house, a heater does not. The loadpoint says so
  while the mode is set, also when nothing charges (`FastPeakHint.vue`).
- The limit is written at least once per quarter hour, also with peak shaving off or a failing soc
  threshold: it is the sign of life for the controller.
- evcc only hands back what it held (`peakShavingProtOwned`, stored at once), also when it stops.
- Below the reserve the battery stays in normal mode, else it would not even charge from pv.
- Unreadable meters (missing, or standing still) for 2 minutes end the reserve and pause grid charging.
  After the first timeout of Home Assistant the other calls of that cycle are refused.
- Energy comes from the main circuit's meter if it has a counter, else from the grid meter. If its power
  stands still while the battery moves and its counter does not confirm that, the grid meter takes over.

The peak status dialog only displays (`peakStatus`).

Files: `core/peak/` (window and setpoint, knows nothing about the site), `core/site_peakshaving.go`,
`core/site_peak_*.go`, `core/site_ha_guard.go`, `core/metrics/grid_peak_custom.go`,
`core/metrics/peak_completed_custom.go`, `core/metrics/peak_reset_custom.go`, `PeakShavingConfig.vue`,
`PeakStatusModal.vue`, `peakStatus.ts`, `FastPeakHint.vue`.

## 12. Battery profiles

Named sets of settings (summer, winter) under *Lastmanagement-Details → Profile*, picked on the battery
page: soc grid charging, battery usage, peak shaving and each wallbox's solar share. Values not ticked are
left alone, the others go through the regular setters. In the optimizer's automatic mode the discharge
lock is skipped, as evcc refuses it there.

Files: `core/lm/profile/`, `core/site_lm_profiles.go`, `BatteryProfileCard.vue`.

## 13. Home consumption forecast

evcc forecasts the home base load for the optimizer; the fork leaves it as it is. *Erweitert →
Sicherheitszuschlag Verbrauch* sets evcc's `profilePercentile`, a higher percentile instead of the mean.

## 14. Battery identification

*Lastmanagement-Details → Batterie → Vermessung* learns the usable capacity and the round trip efficiency
from the battery's stored 15 minute slots of the last 60 days. Only runs over at least 20 % soc count, at
least 3 in each direction, and implausible results are dropped. With *Gemessene Werte verwenden* the
optimizer and one-time grid charging use them.

Files: `core/site_battery_ident.go`, `core/metrics/slots_custom.go`, `BatteryIdentForm.vue`.

## 15. Energy community (EEG)

*Konfiguration › Tarife › EEG hinzufügen* has two pairs, import and export, each a Home Assistant energy
counter and a price; a pair counts only with both. The prices apply to charging sessions, the costs and the
summary of the energy page, evcc's price of the stored energy and the optimizer's feed-in price. An optional
entity gives the mixed price of the battery instead. Control, load management and peak shaving are untouched.
Prices are stored per slot, a later one does not change past slots. Raise `eegFlowVersion` when `EegSummary`,
`add` or the EEG prices in the flows change, else stored days keep the old numbers. The import has to be
set up in evcc as a pv system.

The energy page also shows the EEG import and the battery's grid charging (`GET /api/gridcharge`, a
calculation, not a measurement) as series of their own, and lets the colors of sun, battery, grid, feed-in
and these two be set (`PUT /api/chartcolors`).

Files: `core/site_eeg.go`, `core/site_eeg_price.go`, `core/site_feedin_eeg.go`, `core/site_import_eeg.go`,
`core/site_battery_price.go`, `core/site_ha_reader.go`, `core/site_optimizer_eeg.go`, `core/metrics/feedin_eeg_custom.go`,
`core/metrics/eeg_flow_custom.go`, `core/metrics/eeg_summary_custom.go`, `core/metrics/gridcharge_custom.go`,
`core/site_chartcolors.go`, `ui/colors_chart.go`, `server/http_custom_chartcolors.go`,
`assets/js/chartColors.ts`, `assets/js/components/Energy/energyFork.ts` and the helpers it imports,
`assets/js/utils/eeg.ts`, `EegCard.vue`, `EegModal.vue`, `EegFeedInNote.vue`.

## 16. Optimizer inputs

The optimizer gets the fork's settings as inputs, so its plan matches what the fork will do: the peak limit
as import limit, the reserve and the start soc as minimum, the stop soc and the one-time order as goals,
circuits and priorities, snow, trips and EEG prices. Where the first plan does not fit, it is solved again;
a further solve that fails its checks is dropped. A goal binds from step 1, one in step 0 is ignored.

In evcc's automatic mode the optimizer decides and the fork limits: a charge passes the gate of
[10](#10-battery-grid-charging-by-soc-and-one-time), a hold gives way to a peak. Without a result, or with
one older than 30 minutes, the fork's own grid charging runs.

The planned export can be written to a Home Assistant entity (*Erweitert → Einspeise-Prognose an Home
Assistant*) and read by a second instance as a solar forecast (template `homeassistant-forecast`), never by
the writing one. That tariff gives no rates instead of an error, so the other solar forecasts go on.

Files: `core/site_optimizer_lm.go`, `core/site_optimizer_reserve_pass.go`,
`core/site_optimizer_soc_pass.go`, `core/site_optimizer_gate.go`, `core/site_lm_export_forecast.go`,
`tariff/homeassistant_forecast.go`, `templates/definition/tariff/homeassistant-forecast.yaml`.

## 17. Advanced settings

*Lastmanagement-Details → Erweitert* (`POST /api/lmadvanced/{name}/{value}`): `holdOff`, `timeout`,
`peakFreeze`, `gridChargeWindow`, and `phases` under *Batterie*. Unset values are not stored, so a changed
default applies. Defaults and ranges are in the code.

Files: `core/site_lm_advanced.go`.

## 18. Log file

*Log page → Log-Datei* (off by default) writes evcc's log, already redacted, to daily files with a level of
its own, in `/config/logs` of the add-on, else next to the database. Old days are packed and deleted after
the retention. A folder that cannot be written switches the file off until the next setting or start.
`util/logstash/since_custom.go` reads evcc's buffer: if evcc changes it (evcc PR 32018), it no longer compiles.

Files: `core/logfile/`, `util/logstash/since_custom.go`, `assets/js/components/LogFile/`.

## 19. Snow on PV

Snow cuts the yield while the solar forecast still shows all of it. While the switch is on, the solar series
of every optimizer request is 0, and so is the stored forecast of the running quarter hour. It goes on by
weather data (Open-Meteo, location of the first solar forecast set up in the ui) or by the measurement
after snowfall, and off after an hour at 70 % of the forecast. The detection is on by default. Snow that was
counted does not count again. By hand: *Debug → Schnee auf PV*.

Files: `core/site_snow.go`, `core/site_snow_auto.go`, `core/testdata/open-meteo-snow-tirol.json` (add with
`git add -f`, `*.json` is ignored), `SnowCoverSwitch.vue`, `DebugSnow.vue`.

## 20. Split grid tariff

*Tariffs → Grid price → Fixed price (split)* (`fixed-netz`) takes energy price, grid fee, levies and tax
apart, with zones that change only the grid fee. It is no calculation of its own: the template renders evcc's
`fixed` tariff. With a tax the amounts are net, without one gross.

Files: `templates/definition/tariff/fixed-netz.yaml`, `assets/js/utils/lmGridTariff.ts`,
`GridFeeZonesField.vue`, `GridFeeZoneForm.vue`, `GridFeeZoneSummary.vue`.

## 21. Debug

*Konfiguration → System → Debug* holds corrections for faulty readings: reset the month's peak, snow by hand
([19](#19-snow-on-pv)). Resetting the peak only moves the start of the peak search; measurements and statistics
stay, and the grid operator still bills the real peak. Two evcc warnings are left out where they do not apply (`core/loadpoint_pollwarn.go`, [4](#4-heater-in-stages)).

Files: `DebugModal.vue`, `core/site_peak_reset.go`, `core/loadpoint_pollwarn.go`.

## 23. Charge planner power

evcc plans with the loadpoint's maximum power within the limits of circuits, HEMS and peak. The fork also
deducts the expected home consumption, counts the circuits' currents and names the reason in the preview,
so a plan starts early enough. The plan power never goes below the minimum power; if the time does not
suffice, the plan charges at once and evcc warns. Only the cache's own mutex may be taken from the loadpoint,
never the site's lock.

Files: `core/site_planpower.go`, `core/loadpoint_planpower.go`, `server/http_loadpoint_planpower.go`,
`PlanPowerHint.vue`.

## 24. Statistics gaps

After an outage evcc writes the energy of the whole downtime into the first slot after it. The fork spreads it
over the missing slots (up to 7 days) in the shape of the day before; the sum stays the same. The slots stay
marked `recovered`, so load profile, battery identification and monthly peak ignore them. Only missing slots
are written, a second run changes nothing. It runs after every restart, without a setting, once
more for a counter that answers late, and also takes gaps of the last 7 days that are still open.

Files: `core/site_gapfill.go`, `core/metrics/gap_fill_custom.go`, `core/metrics/gap_fill_eeg_custom.go`,
`core/metrics/collector_gap_custom.go`.

## 25. Absences and trips

Per vehicle: when it is away (once or on weekdays) and optionally how far it goes. The distance becomes battery
percent (from the charging sessions, the reported range or a fixed consumption) and a goal at the departure:
reserve plus trip. A plan of evcc inside an absence that has not begun moves to the departure; one that has begun
does nothing. The optimizer does not know the energy a trip uses, so goals after the return are raised by it.
The plan id is 100 plus the number of the entry. The routes are open like evcc's vehicle plans, so Home Assistant
can set entries.

Files: `core/lm/trip.go`, `core/site_trips.go`, `core/loadpoint_trip.go`, `core/site_optimizer_trips.go`,
`assets/js/utils/lmTrips.ts`, `lmTripsChart.ts`, `lmTripsModal.ts`, `Vehicles/LmTripsModal.vue`,
`Vehicles/LmVehicleTripFields.vue`, `ChargingPlans/TripsSettings.vue`, `TripEntry.vue`, `TripsSummary.vue`,
`Tariff/TariffAbsences.vue`, `Optimize/TripRaisedHint.vue`.

---

## Rules

Every fork feature follows these, so taking in a new evcc version stays cheap:

1. **Inputs, not overrides.** Feed settings into evcc's mechanisms (circuit checks, optimizer request,
   planner, regular setters) instead of overwriting its decisions. The one override,
   `updateBatteryModePeakAware`, keeps the battery in normal mode below the peak reserve.
2. **evcc first.** Check whether evcc has the capability or an open PR. When evcc ships an equivalent,
   switch to it and remove ours; where the result differs, decide explicitly.
3. **Own files, few hooks.** Logic lives in own files; evcc's files only get `// custom:` hook lines, all
   listed below. evcc's logic is called, not copied. In the ui, fork parts are own components mounted
   with one tag.
4. **Contract tests.** Each hook has a test pinning the evcc behaviour it relies on, and that the fork is
   inert while unused, see [Tests](#tests).
5. **Unreadable stored values are kept.** A json setting that cannot be read at start
   (`core/site_restore.go`) falls back to its default, is logged once as error, and its raw value is saved
   under `<key>Invalid`. A value its setter would refuse is warned about once, deleted, and the default
   applies; setters and restore share the checks (`valid…` functions).

A setting or stored key that goes away is removed without a trace: no old name stays accepted, nothing is
cleaned up in the database.

The fork's api routes (`server/http_custom.go`) need a login or evcc's api key, except those in
`customOperateRoutes`; `TestCustomRoutesAuth` pins which ones are open.

## Upstream touch points

Every change in an evcc file, one row per file. The calls and texts a file has to keep are listed in `forkHooks` and `forkUiHooks` (`core/fork_hooks_test.go`, checked by `TestForkHooksInPlace`), the reason for each is in the `// custom:` comment at the hook. Check the rows when merging a new evcc version.

| File | Hook | Section |
| --- | --- | --- |
| `core/site.go` | `restoreCustom` (deferred), `updateCustom` in the else block of the meter read, `setPeakGridEnergy` (`powerRead`), `setPeakMeterRead`, `trackBatterySoc` in `updateBatteryMeters`, `batteryGridChargeRequested`, `updateBatteryModePeakAware`, `meteredPower`, `eegEffectivePrice` in `updatePower` (`TestEegEffectivePriceHookInUpdatePower`) | [1](#1-load-management-priorities), [10](#10-battery-grid-charging-by-soc-and-one-time), [11](#11-peak-shaving), [15](#15-energy-community-eeg) |
| `core/site_battery.go` | `lmGateBatteryMode` in `updateBatteryMode`, `batteryGiveWay` in `batteryChargeExceedsCircuit`, `batteryStartPower` and `lmBatteryPhases` in `batteryChargeHeadroom` | [2](#2-battery-in-load-management), [16](#16-optimizer-inputs) |
| `core/site_tariffs.go` | `snowSolarForecast` in `collectSolarForecast` (`TestSnowForecastEnergyStored`) | [19](#19-snow-on-pv) |
| `core/site_gridpeak.go` | `gridPeakCollector`, `gridPeakEnergy`, `fastLiftsPeak`, `peakResetInSlot` in `updateGridPeak` | [11](#11-peak-shaving) |
| `core/metrics/stats.go` | `since` in `dailyPeakEnergy` (`DailyPeakEnergySince`, `TestDailyPeakEnergySince`, `watch.json`) | [11](#11-peak-shaving) |
| `core/metrics/daily.go` | `eegFlowVersion` in `flowVersion` (`TestEegFlowVersion`, red when evcc raises its own number, `watch.json`) | [15](#15-energy-community-eeg) |
| `core/metrics/db_flow.go` | `eegFlowPrice` in `accumulateSlots` (`TestEegFlowPrice*`, `watch.json`); `Eeg` in `flowAcc` and its `merge` (`TestEegSummaryDaily`); `eegStockPrice` in `sinkSlotsUnsplit`, `eegCharge` and `batEntity` in `flowSlot`, `batStock.charge` and `batStock.discharge` (`TestEegStockPrice*`, `TestEegFlowPriceBattery`) | [15](#15-energy-community-eeg) |
| `assets/js/components/Config/HemsModal.vue` | `experimental`, `peakLimitAvailable` also on the static tab | [11](#11-peak-shaving) |
| `core/site_optimizer.go`, `site_optimizer_request.go`, `site_optimizer_result.go` | `optimizerGridTariff`, `eegFeedInRates`, `applyLmOptimizerInputs`, `lmOptimizerResult`, `lmForecastLowest`; field `Trips` of `batteryDetail` (`TestEegFeedInRatesHookBeforePE`, `TestTripOptimizerHookRuns`, `watch.json`); `applyLmOptimizerInputs` before evcc caps the fixed loadpoint demand at `PMaxImp` (`TestForkOptimizerRequestOrder`, `TestLmPeakLimitCapsFixedDemand`) | [15](#15-energy-community-eeg), [16](#16-optimizer-inputs), [25](#25-absences-and-trips) |
| `core/site/api.go` | embeds `CustomAPI` | [Rules](#rules) |
| `core/loadpoint.go` | `loadpointCustom`, `lmCircuit`/`keepsMin`/`done` in `setLimit`, `lmm().Peek*`, `pvEnablePhases`/`enablePhaseCurrents`, `effectiveMin/MaxCurrentFor`, `min1pCurrentOr`, `minCurrentScaleUp`, `projectPhaseSwitch1p`, `holdStage`, `delayStage` in `setLimit` (`TestStagesDelayUp`), `Forget` in `Update` without grid power (`TestNoGridOffKeepsNothing`), `stageTimer` in `fastCharging` (`TestStagesTimerEndsWithFastCharging`), `phaseScaleDelay(1p)`, `publishPhaseSwitch`/`publishStages`, `publishChargePower`, `meteredPower`, `warnPollMode` for the poll warning (text mark, `TestWarnPollMode*`), no mismatch warning in `syncCharger` for a heater in stages (`TestSyncChargerStagesNoMismatchWarning`) | [4](#4-heater-in-stages), [7](#7-circuit-limits), [9](#9-phase-switching-1p-currents-and-delays), [11](#11-peak-shaving) |
| `core/loadpoint_effective.go` | `effectiveMin/MaxCurrent` per phase count, `tripPlans` in `vehiclePlans` (`TestTripPlan*`, `watch.json`) | [9](#9-phase-switching-1p-currents-and-delays), [25](#25-absences-and-trips) |
| `core/loadpoint_optimizer.go` | `effectiveMinCurrentFor(3)` in `optimizerSetpoint` (`TestOptimizerSetpointScalesWith3pMin`) | [9](#9-phase-switching-1p-currents-and-delays) |
| `core/loadpoint_plan.go` | `PlanPower` in `GetPlanRequiredDuration` (`TestGetPlanRequiredDurationPlanPower`) and `plannerActive` (`TestPlanOverrunKeepsTheLimit`) | [23](#23-charge-planner-power) |
| `server/http_loadpoint_handler.go` | `planPowerOf`, `planWithReason`/`planPreviewWithReason` in `planHandler`, `staticPlanPreviewHandler` (`TestPlanRoutes*`) | [23](#23-charge-planner-power) |
| `core/loadpoint/config.go`, `server/http_config_loadpoint_handler.go` | `PhaseSwitchConfig` applied and read back | [9](#9-phase-switching-1p-currents-and-delays) |
| `core/circuit/circuit.go` | `overPowerLog()` | [7](#7-circuit-limits) |
| `charger/switchsocket.go` | `RatedPower` config field | [3](#3-switch-devices) |
| `charger/staged-heater.go` | `startRelay` (`TestStagedHeaterUnreadableStart`), `addStageCurrents` (`TestStagedHeaterPhaseCurrents`) | [4](#4-heater-in-stages) |
| `cmd/root.go` | `logfile.Flush()` in `runRoot`, `forkUpdateCheck()` | [18](#18-log-file) |
| `templates/definition/charger/homeassistant-switch.yaml` | `ratedpower` parameter | [3](#3-switch-devices) |
| `server/http_config_helper.go` | `customTestResults` in `testInstance` | [4](#4-heater-in-stages) |
| `server/http.go` | `addCustomSiteRoutes`, `noCompressLogFiles`, `setCustomAuth` (`TestLogFileRoutes`) | [Rules](#rules), [18](#18-log-file) |
| `assets/js/views/App.vue` | `LoadManagement/GlobalModals.vue` | [8](#8-loads-and-events-in-the-dialog) |
| `assets/js/views/Battery.vue` | battery cards, profile selection, `priceCardVisible`, `socCardShown`, `chargeSupported` (`gridChargeMode.test.ts`) | [10](#10-battery-grid-charging-by-soc-and-one-time), [11](#11-peak-shaving), [12](#12-battery-profiles) |
| `assets/js/views/Log.vue` | `LogFile/LogFile.vue` | [18](#18-log-file) |
| `assets/js/views/Forecast.vue` | `SnowCoverSwitch` | [19](#19-snow-on-pv) |
| `assets/js/views/Config.vue` | lm details, `LmConfigModals`, `EegCard`, *Debug* button | [8](#8-loads-and-events-in-the-dialog), [15](#15-energy-community-eeg), [21](#21-debug) |
| `assets/js/components/BottomTabs/MoreMenu.vue` | `LoadManagement/MoreMenuItems.vue` | [1](#1-load-management-priorities) |
| `assets/js/components/Config/LoadpointModal.vue` | `PhaseSwitchFields`, 3-phase labels, `chargerIsStages` | [4](#4-heater-in-stages), [9](#9-phase-switching-1p-currents-and-delays) |
| `assets/js/components/Loadpoints/Loadpoint.vue`, `Mode.vue` | `chargerStages`, `fmtPowerEstimate`, `FastPeakHint` | [4](#4-heater-in-stages), [11](#11-peak-shaving) |
| `assets/js/components/Site/Site.vue` | `measuredLoadpoints` | [4](#4-heater-in-stages) |
| `assets/js/components/Config/DeviceTags.vue` | tag `stages` | [4](#4-heater-in-stages) |
| `assets/js/components/Config/TariffModal.vue` | planner price hint, `fixed-netz`, `defaultPriceTemplate`, `priceTemplatesFor`, `lmGridFee` (`TestGridFeeTemplateChoice`) | [20](#20-split-grid-tariff), [23](#23-charge-planner-power) |
| `assets/js/components/Config/PropertyField.vue` | `GridFeeZonesField` (`TestGridFeeZonesHook`) | [20](#20-split-grid-tariff) |
| `assets/js/components/ChargingPlans/Preview.vue`, `PlansSettings.vue`, `assets/js/components/Tariff/TariffChart.vue` | `PlanPowerHint`, `TripsSummary`, `TariffAbsences`, `absences`, `absent` (`PlanPowerHint.test.ts`) | [23](#23-charge-planner-power), [25](#25-absences-and-trips) |
| `assets/js/components/Energyflow/Energyflow.vue` | `batteryChargeLabelKey` | [10](#10-battery-grid-charging-by-soc-and-one-time) |
| `assets/js/views/Energy.vue`, `assets/js/components/Energy/GridStats.vue` | mixin `energyFork`, EEG split, grid charge series, overview series, small export, legend focus, chart colors (logic in `feedInEeg.ts`, `gridCharge.ts`, `eegSummary.ts`, `smallExport.ts`, `overviewFocus.ts`; `gridCharge.test.ts`) | [15](#15-energy-community-eeg) |
| `assets/js/components/Energy/FlowChart.vue` | `gridChargeFlowColor`, `EEG_SOURCE`, `flowMargin` | [15](#15-energy-community-eeg) |
| `assets/js/components/Sessions/LegendList.vue`, `types.ts`, `assets/js/components/Helper/DeviceColorDot.vue`, `assets/js/components/Energy/groups.ts`, `assets/js/app.ts` | chart colors: `chartColorLegend`, `saveChartColor`, `forkGroupColor`, `chartColor`, `installChartColors` (`chartColors.test.ts`) | [15](#15-energy-community-eeg) |
| `assets/js/components/Energy/Summary.vue` | `eeg` prop, `eegRing`, `eegStats` (`eegSummary.test.ts`) | [15](#15-energy-community-eeg) |
| `assets/js/components/Energy/GroupChart.vue` | `ownSeriesColors` in `entryColors` (`feedInEeg.test.ts`) | [15](#15-energy-community-eeg) |
| `assets/js/i18n.ts` | `forkTexts` (`i18nFork.test.ts`) | [15](#15-energy-community-eeg) |
| `assets/js/utils/version.ts`, `assets/js/components/AboutModal.vue` | `getShortVersion` drops a leading `v` | |
| `assets/js/types/evcc.ts` | `State`/`ConfigLoadpoint` extend `evcc-lm.ts`, `powerReason`, `absent`, `trips` | [25](#25-absences-and-trips) |
| `assets/js/components/Vehicles/SettingsModal.vue` | `LmVehicleTripFields` | [25](#25-absences-and-trips) |
| `assets/js/views/Optimize.vue`, `assets/js/components/Optimize/SocChart.vue`, `BatteryConfigurationTable.vue` | `EegFeedInNote`, trips in `SocChart`, `TripRaisedHint` | [15](#15-energy-community-eeg), [25](#25-absences-and-trips) |
| `core/loadpoint_circuit_test.go`, `core/metrics/stats_test.go`, `assets/js/utils/version.test.ts` | evcc tests with the fork in them (circuit calls of `core/lm`, month peak, tag with a v) | [Tests](#tests) |
| `plugin/socket_test.go` | evcc's websocket test no longer fails when it ends in the middle of a write | [Tests](#tests) |
| `i18n/de.json`, `i18n/en.json` | added texts only | |

## Own files

Everything the fork adds lies in files of its own, named under "Files" in each section: `core/lm/`, `core/peak/`,
`core/logfile/`, the `core/site_*.go` and `core/loadpoint_*.go` that start with the comment "Custom extension" (the others
are evcc's), `*_custom.go`, `*_lm.go`, and own Vue components, mostly in `assets/js/components/` under `Battery/`, `Config/` and
`LoadManagement/`. What belongs to no single feature: `core/site_restore.go` (stored settings),
`core/site/api_custom.go` (interface of the site), `core/keys/site_custom.go`, `server/http_custom.go` (routes),
`assets/js/types/evcc-lm.ts`, `cmd/root_custom.go` (evcc's update hint, off in the fork),
`.github/workflows/custom-image.yml` (add-on image),
`.github/fork-tests/go.sh`, `.github/commit-guard/`, `.github/upstream-check/` and `.github/README.md` (start page on GitHub; its feature
list follows this one).

## Taking in a new evcc version

Only evcc **releases** are taken in, never the commits between them. The issue *evcc-Update-Check* shows daily
what the newest release changes for the fork.

1. `git fetch upstream --tags`, then merge the newest release tag into `load-peak-features`, never `upstream/master`.
2. Resolve conflicts with the table above. Also check where evcc changed logic the fork builds on without a hook
   (circuits, battery mode, tariffs, optimizer, phase switching): that brings no conflict.
3. Rule 2: take evcc's version of a function where the result is the same, and remove ours.
4. Never press GitHub's "Sync fork" on `load-peak-features`: on conflicts it offers "Discard commits".

## Tests

**Contract tests** pin what the hooks rely on and that the fork is inert while unused:

- `TestForkHooksInPlace`: every hook in `forkHooks` and `forkUiHooks` is still there. A hook lost in a merge fails
  here, while all other tests may stay green. `TestForkHookCounts` counts hooks placed twice in one function,
  `TestForkDeferHooks` and `TestForkUpdateOrder` check where a hook stands.
- `TestTouchPointTable`: every file of the table above exists and carries a `custom` marker. It reads the headings
  "Upstream touch points" and "Own files", so they stay as they are.
- `TestWatchJsonPathsExist`: the same for `.github/upstream-check/watch.json`.
- `TestForkInertWhenUnused`, `TestLmGateInertWithoutAutomatic`: without configuration the fork changes nothing.
- `TestRestore*`: the settings after a restart, also unreadable ones.
- `TestCustomRoutesMatch`, `TestCustomRoutesAgainstEvccRouter`, `TestCustomRoutesAuth`: every route reaches its
  handler, collides with none of evcc's and has the right login. A new route needs a sample request there.

**Feature tests** lie next to the code. `TestLmOptimizerScenarios` needs a running optimizer (`OPTIMIZER_URI`) and
is skipped without one, so a green `./core/` alone proves nothing about it. Tests touching the settings store call
`noSettingsDB` and `keepSettings` (`core/fork_helpers_test.go`), and all pass in any order (`-shuffle=on`).

**On GitHub** `fork-tests.yml` runs the whole Go testsuite, the race detector on the fork's packages, a shuffled run
and the ui checks; all of them block. Its *Commit guard* refuses another author and references to evcc's repository.
`custom-image.yml` builds an image from a tag only after these passed, `upstream-check.yml` writes the daily issue.
**Locally** the Go tests run in WSL, not as Windows programs.
