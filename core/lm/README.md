# Fork extensions: load management, battery and peak shaving

What this fork (SolarPower2024/evcc, branch `load-peak-features`) adds on top
of evcc. Everything is inert until configured, so an unconfigured installation
behaves exactly like evcc. Everything is set up in the ui, nothing in
`evcc.yaml`; Home Assistant is reached through the add-on's supervisor
connection.

Part 1 describes the features, part 2 how the fork is kept maintainable.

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
22. [Test version: data of evcc custom](#22-test-version-data-of-evcc-custom)
23. [Charge planner power](#23-charge-planner-power)
24. [Statistics gaps](#24-statistics-gaps)
25. [Absences and trips](#25-absences-and-trips)

**Part 2: maintenance**

- [Rules](#rules)
- [Upstream touch points](#upstream-touch-points)
- [Own files](#own-files)
- [Dependencies](#dependencies)
- [Taking in a new evcc version](#taking-in-a-new-evcc-version)
- [Tests](#tests)

---

## 1. Load management priorities

evcc's circuits serve requests first come, first served. A priority puts an
order on that: **lower is shed first**. With all loads on the same priority
(the default) nothing changes compared to evcc.

One priority ranks everything: a loadpoint's regular priority decides pv
surplus and shedding alike. The battery has no evcc priority and keeps a value
of its own on the same 0-10 scale. All are set under *Lastmanagement-Details →
Prioritäten* by drag, top = highest; a drag renumbers the loads from the bottom
0, 1, 2 and so on, at most 10 (`assets/js/utils/lmPriorityOrder.ts`). A
loadpoint's value is its regular priority, also editable in the loadpoint
settings; the battery's is stored in `lmPriorities` (`core/site_lm_priority.go`).

How it works (`core/lm/lm.go`): a load whose request the circuit denies records
the denied amount as unserved demand. Loads with a lower priority get that
amount withheld from their own budget and give way on their next update, which
frees the power for the higher priority load one cycle later. A higher priority
load never exceeds the circuit limit, it only claims power that was freed. As
evcc updates one loadpoint per cycle, a full shed takes up to
`interval × number of loadpoints`. In an overload a load keeps what it draws
while the loads below it draw enough to cover the excess, so shedding starts at
the bottom. Only loads that draw through the overloaded circuit count: a lower
priority load in a sibling circuit does not relieve it (`TestOverloadNotRelievedBySibling`).

Recovery uses the same reserve: freed power stays withheld from lower loads
while a higher one records unmet demand, so it goes up the ladder first, one
rung per cycle (`TestRecoveryFavoursHigherPriority`). A load that is off and not
asking holds no claim until its first request.

A loadpoint that is on but draws nothing, its car full or at its own limit,
asks for its maximum in every cycle. For as long as it stays on, its demand is
its minimum power, whether the request fits or not. Following the denied amount
would hold the loads below back for one cycle and let them take the power back
in the next, over and over (`TestIdleLoadpointDoesNotMakeLowerOneOscillate`).

A reservation counts when the headroom plus what the loads below draw covers
the demand. For a loadpoint it is enough to cover its minimum power less what
it draws: the lower loads then leave all there is, and the loadpoint starts on
that. Only a load that runs in full or not at all, a heater or the battery,
needs its whole demand (`TestRegulatedLoadGetsItsMinimum`,
`TestHigherLoadpointStartsOnWhatCanBeFreed`). So does a loadpoint that draws
more than 1 A less than it is offered, like a car in its taper: part of the
increase would not make it draw more, so the loads below are only shed for it
when its whole demand can be freed
(`TestLoadpointBelowItsOfferDoesNotShedLowerLoad`).

What a load was granted and does not draw yet is left free for it for a minute,
whatever the priority, see [7](#7-circuit-limits).

All state lives in one `lm.Manager` per site (`site.lmm()`); loadpoints reach it
through their site (`lp.lmm()`). The check runs inside evcc's `setLimit` through
`lmCircuit` (`core/loadpoint_lm.go`), which keeps evcc's calculation and adds
the priorities, switch devices and the shed guard.

## 2. Battery in load management

The home battery's grid charging takes part in load management once it is on a
circuit:

| Setting | Where | Default |
| --- | --- | --- |
| circuit the battery draws from | Lastmanagement-Details → Batterie → Stromkreis | none = not managed |
| priority | Lastmanagement-Details → Prioritäten | 0 |
| expected grid charge power | Lastmanagement-Details → Batterie → Netzladen | sum of the battery meters' max charge power |
| entity for the charge power | Lastmanagement-Details → Batterie → Netzladen | none = on/off charging |
| phases | Lastmanagement-Details → Batterie → Stromkreis | none (3 for accounting) |
| wait after a peak, reservation expiry | Lastmanagement-Details → Erweitert | 5 min, 10 min |

The home battery has one card, *Batterie* (config, *Lastmanagement-Details*),
whose dialog has three closed groups, each saving on its own: *Stromkreis*
(circuit and battery phases), *Netzladen* (*Netzladen nach*, charge power
entity and expected charge power) and *Vermessung* (see
[14](#14-battery-identification)). The card shows the circuit and what grid
charging goes by, red while the charge power or the phases are missing. The
forms are `BatteryCircuitForm`, `BatteryGridChargeForm` and `BatteryIdentForm`.

A battery switched through mode scripts is on or off, so the whole expected
charge power has to fit into the circuit to start, against its power and its current
limit (the current spread over the phases set under *Batterie → Stromkreis*).
Once it charges it only asks for what it draws and stops when the circuit is
over limit and the loads below it cannot make up for it. Without a known
charge power there is nothing to check and it starts, as in evcc. With a
charge power entity, evcc writes the grid charge power instead: the expected
power, trimmed to what fits into the rest budget of the running 15 minute
window (at most below the peak limit) and into the circuit, at least 500 W;
without a known power the setpoint stays 0 and a warning is logged once.
A circuit that is deleted after it was chosen takes the battery out of load
management with a warning (at the start and with the next cycle,
`core/site_lm_orphan.go`); until then grid charging stays off, so it does not run
without a circuit check.

The phases must be set when the battery's circuit or one above it has a current
limit (A): without them the accounting would assume three phases and let a
single-phase battery charge with more current than checked. Until they are set,
grid charging stays off, a warning is logged once, `lmAdvanced.phasesMissing`
turns the grid charge tile red and the dialog shows the choice empty with a hint
(`core/site_lm_phases.go`). A circuit with a power limit only needs nothing. The
accounting of a charge already running keeps three phases.

There is no wait after a shed: a refused battery asks again every cycle and starts
once there is room for its expected power, which is also what evcc requires
after a hold (stopping frees exactly the power that would let it start again,
so it does not toggle). While it is refused it keeps its reservation, loads below
keep giving way, also while the optimizer in control stops asking for the charge
(it is told that grid charging is blocked): the next try fits
(`TestScenarioCircuitOnOff`, `TestLmGateOptimizerChargeRefused`). What the
battery was granted counts as a starting load until it draws it (`noteBatteryStart`,
the reserve of [7](#7-circuit-limits)): the loadpoints leave the room, which evcc
gets by giving no loadpoint headroom in the cycle charging starts
(`TestScenarioGridChargeStartReserve`); in the fork the loadpoints are updated
before the battery, so that cycle needs nothing of its own. The wait setting
under *Erweitert* is only the pause after a peak, see [11](#11-peak-shaving).
See `core/site_lm.go`, `core/site_lm_grid_charge.go`.

evcc PR 34401 (open) adds a grid charge check of its own on the root circuit
(`batteryChargeExceedsCircuit` in `updateBatteryMode`): no start without room for
the batteries' charge power limit, hold while the circuit is over limit. The
fork adopts it and feeds in what it knows. Two hooks in `core/site_battery.go`:

- `lmGridChargePower` in `batteryMaxChargePower`: the setpoint of a battery with
  a charge power entity, else the expected power from the ui, else evcc's own
  value (`TestLmGridChargePowerHook`).
- `lmBatteryOutranks` in `batteryChargeExceedsCircuit`: where the battery has a
  higher priority than a loadpoint, load management decides start and stop and
  evcc's check is skipped; evcc would hold the battery whenever the circuit is
  over limit, however low the loadpoints stand
  (`TestLmBatteryOutranksHook`). At or below the loadpoints both checks apply:
  the fork's also counts what higher loads were refused and what starting loads
  still draw (`batteryCircuitAllows`), evcc's looks at the measured circuit.
  A circuit without a meter is not checked by evcc (it sums loadpoints only), the
  fork's check covers it.

The overview shows the battery as shed, without an end, while the circuit holds
grid charging back (`lmGridChargeShed`): load management refused it, or evcc holds
the battery although charging is wanted, not while HEMS dims. A new refusal is
one event (`TestLmGridChargeShedEvent`). Both are what the optimizer is told is
blocked (`lmGridChargeBlocked`).

## 3. Switch devices

A switch device (smart plug, heater switch) draws its full power or nothing.
evcc would switch a 3 kW heater on with 1.6 kW to spare, as that is still above
the minimum current, and the circuit would stay overloaded. Here it only
switches on when its whole power fits, against the circuit's power and current
limits alike. Its power is, in this order: the measurement while it draws, the
configured *Leistung* (template *Home Assistant Switch*, `ratedpower`), the last
measurement, the nominal maximum current on the active phases (a 3-phase device
without measurement or configured power needs 3 × 16 A × 230 V). A negative
`standbypower` counts as the configured power (its amount), a positive one does
not. Without a power sensor the configured power is also reported as its power
while on; as in evcc's static mode it counts as measured (home consumption and
session kWh include it), whereas the heater in stages carries it as an estimate
(see 4). See `core/loadpoint_lm.go` and `charger/switchsocket_lm.go`.

## 4. Heater in stages

A heater with one switch per stage, e.g. 3 × 3 kW switched per phase, runs as
one loadpoint (template *Home Assistant Heizstab in Stufen*: up to three
switches, power per stage, optional power sensor, delay before a higher
stage). The charger (`charger/switchstages.go`) reports one stage as minimum
and all as maximum power and switches on as many whole stages as fit. It is no
switch device, so load management steps it down stage by stage instead of
shedding it whole. Down is immediate for load management and circuit limits; in
pv mode a stage goes only once the grid import has stayed at the loadpoint's
disable threshold for its disable delay, so a surplus hovering around a stage
boundary does not toggle the relays (`holdStage`, `TestStagesPvHysteresis`,
`TestStagesPvHysteresisThreshold`; imports below the threshold are tolerated).
The same holds when the surplus falls below the first stage: the running stages
stay for the disable delay and go back to one stage, not to off at once. From
there evcc's own disable timer decides with the grid import it measures at one
stage, so with a solar share below 1 or a disable threshold of its own the heater
may run on at one stage instead of going off (`TestStagesPvDisableHold`,
`TestStagesPvDisableHoldThreshold`, `TestStagesPvDisableHoldPartialSolar`).
A higher stage waits until the last change is the delay old (default 1 min),
switching on from off follows the loadpoint's enable delay. The loadpoint's phases must match the wiring. A
thermostat that cut out (draw up to the standby power, default 15 W) reports
ready and counts as 0 W. Without a power sensor the power is assumed (stages
on × stage power): control, circuits and load management use it, but the home
consumption, energy flow, energy history and sessions count only measured
power, so the heater's real draw is part of the home consumption and the
energy flow leaves the loadpoint out (`chargePowerEstimated`); the
loadpoint card shows the assumption as "≈ 6 kW" (whole kW, fits a phone) (`chargePowerEstimate`,
`core/loadpoint_stages.go`). Its session energy stays 0, so a kWh charge limit does
not apply there. `TestStagesCircuitStepsDown`,
`TestStagesGiveWayToHigherPriority`, `TestStagesEstimatedPower`.

Current per phase: a stage draws its whole current on its own phase, not a third
of it on each. With one stage per phase (the loadpoint's phases = the number of
stages) the charger reports the current of one stage (power / 230 V) as phase
current on every phase as soon as a stage is on (`api.PhaseCurrents`), so
circuits and load management count the real highest phase current. It is
reported on every phase, not only on the phases of the stages that are on, else
evcc would take the phases with a current for the active phases and convert the
power of the heater with one. The circuit check (`validateStageCurrent`,
`core/loadpoint_lm.go`) asks the circuit for the current of one stage instead of
the mean over the phases: a stage that does not fit on its phase is not
switched on, and a running heater goes off when the circuit has no room left,
as fewer stages would not draw less on a phase. The power limit still decides
how many stages fit. With another number of stages than phases, evcc keeps the
offered current (`TestSwitchStagesPhaseCurrents`,
`TestSwitchStagesPhaseCurrentsMismatch`, `TestStagesPhaseCurrent`,
`TestStagesPhaseCurrentKeepsPhases`).

Failing switches: a failed switch leaves the setting as it was, so a failed
enable never turns the heater on later by itself, and a failed current stays
unset (evcc reads the old one back and sets the new one again; the level is
what is really on after a partial switch, `TestSwitchStagesFailure`,
`TestSwitchStagesFailureStepUp`). The catch-up of a held back step up only runs
on a heater that is on and tries again after the delay at the earliest; a
repeated cause is logged once (`TestSwitchStagesCatchUpAfterFailedEnable`,
`TestSwitchStagesCatchUpRetry`). After a failed step down or switch off the
catch-up does not step up again, evcc asked for less and retries until a write
succeeds (`TestSwitchStagesCatchUpAfterFailedStepDown`,
`TestSwitchStagesCatchUpAfterFailedDisable`,
`TestSwitchStagesCatchUpAfterFailedStepDownThenUp`). If evcc wants the old
current again and so writes nothing, this ends once no failed try has happened
for twice the stage delay and the catch-up steps up
(`TestSwitchStagesCatchUpAfterFailedStepDownExpires`).
A switch that cannot be read (unavailable, deleted) makes its stage unknown, not
the whole heater: status, enabled and switching go by the readable stages
(an error only if none can be read), nothing is written to the unknown one, its
power counts as on for circuits, and the outage is one WARN. The config page
shows it as an error (`TestSwitchStagesUnreadableStage`,
`TestSwitchStagesUnreadableStageStepUp`).
A heater found running at start (restart of evcc) is taken over with the current
of its stages, so evcc's first request, the minimum, does not drop it to one
stage, and a smaller request later is written (`TestSwitchStagesRunningAtStart`).
evcc's warning "charger logic error: current mismatch" is left out for it, as the heater reports a current different from the offer on purpose (`TestSyncChargerStagesNoMismatchWarning`).

## 5. Shed guard

*Lastmanagement-Details → Abwurfschutz*: a protected loadpoint that load
management switched off stays off for the set minutes (0 = off, up to 120), so
a heater does not flap around the limit. Only switching off a running load
counts: a switch losing its budget or a wallbox pushed below its minimum. While
held off it asks for nothing. Changes apply to a running guard right away. See
`core/lm/guard.go`, `core/site_lm_guard.go`.
*System → Debug → Abwurfsperren aufheben* lets the loads held off start again with the next
cycle (`Manager.ReleaseGuards`, `GET /api/lmguardcount` for how many, `POST /api/lmguardrelease`;
`TestReleaseGuards`, `TestReleaseGuardsStartsLoad`). *Ereignisliste leeren* (`DELETE /api/lmevents`)
empties the event log of the dialog and what is stored (`Manager.ClearEvents`, `TestClearLmEvents`).
The three routes need a login like the configuration routes.

## 6. Loads not following their limit

Shedding from the bottom relies on the lower loads giving way. Each cycle
compares what every load draws with what it was last allowed (the battery: its
grid charge limit). A load above it (tolerance 300 W or 10 %) on an overloaded
circuit counts a cycle; after 3 cycles (fixed, `defaultFollowCycles`)
it is no longer counted on and the next load up is cut. It is counted on again
once it follows. See `core/lm/follow.go`, `core/site_lm_follow.go`.

## 7. Circuit limits

The circuits limit with the power and current limits set in their configuration
(*Max. Leistung*, *Max. Stromstärke*), as in evcc. Nothing in the fork changes
them at runtime and there is no switch to lift them: a limit goes by changing
the circuit. Fuse current limits, a HEMS limit (§14a), the grid import peak
(evcc's *Netzbezugsspitze*) and peak shaving apply as always.

To limit loads to the peak, set evcc's *Netzbezugsspitze*
(*Konfiguration → Externe Limits*).

The circuit chosen for the battery stays (§2). One that is deleted afterwards is
not followed: the name is removed with a warning at the start and with the next
cycle (`core/site_lm_orphan.go`, `TestBatteryCircuitDeleted`).

**Starting loads.** What load management grants a load, it often draws only
seconds later (a car up to a minute after the start). Until then the circuit
measures the old value, and the next load would be granted the same gap. So a
granted increase counts for the other loads for `DefaultStartTime` (1 minute,
fixed): the part not drawn yet, grant less draw, in A and W separately, on each
level of the chain the starting load draws through, not on a sibling level of
its own (`core/lm/start.go`, `TestStartReserveOwnSubCircuitFree`). A level with
a meter takes a load drawing under 300 W as drawing no current, whatever its
charger reports (`TestStartReserveMeteredWithoutPhaseCurrents`). The load notes
its final grant (`Manager.NoteStart`, from `lmCircuit.done` after the current
and the power check, 0 below the minimum, `TestLmStartNotedWhenOn`); requests
alone note nothing, so the battery's probes reserve nothing
(`TestStartReserveRequestDoesNotNote`). It ends when the load draws (a remainder
below 1 A or 300 W counts as drawn), when it is switched off, or when the minute
is over. Only a grant more than 1 A or 300 W above the highest since the load
went on starts the minute anew: the same grant again or an offer swinging with
the pv surplus does not, so a full car blocks once for a minute at most
(`TestStartReserveNotExtendedByRepeat`, `TestStartReserveNotRestartedBySwing`,
`TestStartReserveExpires`). Raising counts the difference only
(`TestStartReserveRaise`), whatever the priority
(`TestStartReserveIgnoresPriority`), and it limits increases only: a load keeps
what it draws (`TestStartReserveKeepsOwnDraw`), shedding in an overload is
unchanged. Tests: `core/lm/start_test.go`.

## 8. Loads and events in the dialog

*Mehr → Peak Shaving* (without peak shaving but with loads in load management:
*Mehr → Lastmanagement*, the same dialog) shows below the month's peak, when a
circuit has a power or current limit and there are loads, the section *Verbraucher*: every load
including battery grid charging with its power and state (running, throttled, shed and held off
until, waiting with what it needs and what is free, paused), the shed guard lock and the
*Optimizer* badge (`PeakStatusLoads.vue`, `peakDialog.ts`, `peakDialog.test.ts`). *Zuletzt* lists
the peak events (`peakEvents()` in `peakStatus.ts`, the list of `lm.PeakEvent`,
`TestPeakEventListsMatch`), *Letzte Eingriffe* the others (shed, switched on again after a shed, throttled, not following,
grid charging denied; `actionEvents()`, `PeakStatusEventList.vue`), the newest 5 and *Mehr*;
it shows below the loads, or as a section of its own without them. A shed load that runs again logs `resumed` once (`lm.EventResumed`, "switched on again · after N min"; `Manager.Resumed` in `core/lm/guard.go`, whatever the shed guard; only after a shed, not at every start; the mark lives in memory, so a restart forgets an open shed; the mark is dropped once the load wants nothing (nothing requested, vehicle unplugged, mode off: `ForgetShed`) and by clearing the list, so a start days later is no "switched on again" (`TestNoResumedAfterUnplugging`, `TestForgetShed`); `TestResumed`, `TestResumedEvent`). There is
no view of its own and no circuit tile any more; circuits are set in their configuration.
The status is published as `lmStatus` at the end of every cycle
(`core/site_lm_status.go`, records in `core/lm/status.go`); it never feeds back
into decisions.

The event log keeps 7 days (also when read), at most 300 peak related events and 20 others
(a shed load cannot push peak events out), and survives a restart (setting
`lmEvents`, stored every 5 minutes and when evcc stops, then written to the database at once
as the function that persists the settings may be done earlier (`TestLmEventsStopPersists`), `core/site_lm_events.go`,
`TestLmEventsSurviveRestart`, `TestEventLogKeeps`); the status publishes the newest
20. `GET /api/peakshaving/events` (open) answers the whole log, peak and load management events (the ui splits them),
for the dialog, newest first (`TestPeakEventsRoute`, `TestLmEventsSurviveRestart`), see [11](#peak-status-dialog).
In the optimizer's automatic mode the battery and the loadpoints it controls
carry the badge *Optimizer* (`optimizer` in the status, `TestLmStatusOptimizer`)
and a line says that the optimizer decides and load management limits. The
battery shows as grid charging while an optimizer charge request has passed the
gate (`TestLmStatusBatteryOptimizerCharge`). The notes on the battery page
(soc charging, one-time charging, peak shaving), in *Konfiguration → Batterie*
(price or both) and in the profile dialog show only in automatic mode
(`assets/js/utils/optimizerAutomatic.ts`).

## 9. Phase switching: 1p currents and delays

A loadpoint with phase switching can have its own min and max current for 1p
(loadpoint settings, *Elektrik*); the regular range is then the 3p range and
empty 1p fields fall back to it. Same names, settings keys and config fields as
evcc PR 32505, so an evcc version can take the values over.

- scaling up needs the 1p maximum exhausted and the surplus at the 3p minimum;
  scaling down happens below the 3p minimum if the 1p minimum is reached, else
  the loadpoint disables as in evcc
- after a switch the limits of the new phase count apply right away
- fast charging and battery boost check the circuit with the 3p minimum
- without 1p values nothing changes (`TestCurrents1pInertWhenUnused`)
- the 1p values are only checked against each other (`SetCurrents1p`); a min or
  max current changed later (api, Home Assistant) is not checked against them
  and must not stop the start (`TestCurrents1pApplyAtStart`); should the 1p min
  then exceed the 1p max, it charges at the 1p max on 1p and logs a warning once
  (`TestCurrents1pMinAboveMax`)

Two optional delays: how long the surplus has to allow 3p before scaling up and
be short of it before scaling down; empty = enable and disable delay as in
evcc. Starting and stopping charging keep those. The config takes them in ns,
as the ui sends a cleared field as "". See `core/loadpoint_phasecurrents.go`.

## 10. Battery grid charging by soc and one-time

*Netzladen nach SoC* (battery page): a switch with a start and a stop
soc, independent of evcc's price limit. Charging starts at or below the start
soc and runs until the stop soc, through evcc's battery mode path, so a Home
Assistant battery runs its `modeCharge` script; the battery's `maxsoc` still
applies. Survives a restart halfway.
With peak shaving on, a stop above its reserve shows a note in the card: the
house draws the part above the reserve down again, so it only adds charging
losses (`socStopAboveReserve` in `assets/js/utils/gridChargeMode.ts`).

*Einmalig laden* (battery page): charges once up to a soc and switches itself
off, right away or by a time at the cheapest slots before it (evcc's planner on
the planner tariff; right away once the time passed or the duration is
unknown, but an order more than 2 h past its time is ended, also after a
restart). Cancelled when the battery is removed. A switch in front of the
sentence starts and stops it; the last chosen soc is stored and preset for the
next start. See `core/site_lm_once.go`.
The cycle writes a change to the order (active, reached, expired) only while the
order still is the one it read (`updateGridChargeOnce`), so a cancel or a new
order by the user is never overwritten.

*Netzladen nach* (config, *Batterie* → *Netzladen*): what grid charging goes
by, `both` (default), `soc` or `price`. It only decides what the battery page
shows and, when it is chosen, ends the other one: `soc` clears evcc's price
limit (`setBatteryGridChargeLimit`, evcc's own setter body, so it also works
while the optimizer is automatic), `price` switches the soc-based charging off
and keeps its thresholds. `both` changes nothing, a restart only restores the
choice and clears or switches nothing; an unknown stored value is dropped with
a warning and reads as `both`. One-time charging stays available in every mode.
A price limit set in evcc through its api while `soc` is chosen still charges
by price. See `core/site_lm_grid_mode.go`.

On the battery page the choice shows the matching cards: evcc's price card
only for `price` and `both` (and only with a dynamic tariff or a limit set, as
before; for `soc` it stays while a limit is set, so it can be removed), the soc card only for `soc` and `both`. For `price` the card *Einmalig
laden* stands alone, otherwise it is part of the soc card; it is never hidden.
The soc card also stays for `price` while the soc switch is on (set through the api), so it can be turned off; an applied profile with grid charging on does not switch it on in `price` and reports that.
`assets/js/utils/gridChargeMode.ts` holds the rules, `BatteryGridChargeOnceCard`
the card.

Both pass the same gate as price-based grid charging: the circuit
([2](#2-battery-in-load-management)) and a running peak
([11](#11-peak-shaving)).

All of this acts only from the first soc read: until a battery returned one
(after the start, or while every read fails) the soc-based charging, the order
and peak shaving's reserve keep their state instead of deciding on a soc of 0.

```
POST   /api/batterysocgridcharge/{true|false}
POST   /api/batterysocgridchargestart/{soc}
POST   /api/batterysocgridchargestop/{soc}
POST   /api/batterygridchargemode/{both|soc|price}   (login)
POST   /api/batterygridchargeonce/{soc}[/{hh:mm}]
DELETE /api/batterygridchargeonce
```

## 11. Peak shaving

A capacity tariff bills the month's highest 15 minute average. The battery's
lower soc range is held back as a reserve for such peaks. Set on the battery
page (*Lastspitzenkappung*: on/off, limit, reserve) and under
*Lastmanagement-Details → Peak Shaving*: one area *Peak-Regelung in Home Assistant*
for both battery types (the type, then the switch, the limit and the soc threshold
of the controller, one short help each; the type only sets placeholders and
limits: soc steps, the 20 % floor of a Marstek, the hysteresis), below it, for a
Marstek only, *Netzladen (nur Marstek)* with the manual control and the mode; then
the energy counter.

evcc does not regulate the discharge itself. A controller in Home Assistant
does, within seconds: Omnibattery for a Marstek, the integration evcc Peak
Fronius for a BYD (Fronius GEN24 with fronius_modbus, repository
`evcc-peak-fronius`). evcc is its input, the part both battery types share is in
`core/site_peak_ext.go`: the *soc threshold* (the reserve, 100 % while the
optimizer holds), the *limit* (the grid power the running 15 minute window
allows) and the *switch*, on while peak shaving runs. evcc still computes the
setpoint `max(0, grid + battery − allowed)` for the display, the statistics and
the event "peak covered" (`peak.Setpoint`), but writes it nowhere. The battery
power is added back because the grid meter already reflects the controller's own
output; using the grid alone oscillates (`TestPeakSetpointIsStable`). The charge
power of grid charging is a number entity (`number` or `input_number`) as before and
is fitted to the entity's `min`, `max` and `step` on every write and rounded
down, so it stays within the limits (`TestRangeFit`). A value the entity already
holds is not written again, as a device may store each write (`TestNumberWrite`). A
charge power entity removed or replaced gets 0 W
(`TestPeakEntityRemovedHandsBack`). A fixed 2 % hysteresis keeps evcc's state of the
reserve from flapping across it (BYD only, the band of the integration; the
battery type Marstek uses none, see below).

evcc only hands back what it held. It remembers what it turned on:
`peakShavingProtOwned` the switch of the peak shaving, `peakShavingOwned` the
manual control (Marstek only, a BYD never sets it). Both are stored at
once on every change, not with the minute flush of the settings, so a restart or
a crash in the middle of a control still hands back
(`TestPeakHeldMarksStoredAtOnce`, `TestBydHeldMarkStored`; a power cut of the
host within seconds after the change is not covered). A start with nothing held
writes nothing. A write that fails is logged as an error once; the same error then
only at debug level until a write lands again (once at info), with the first 200
characters of the answer on one line, and for a general 500 of Home Assistant the
hint to look into its log (`TestPeakWriteErrorLoggedOnce`,
`TestPeakWriteErrorBody`).

Stopping evcc hands back as well, not only evcc's battery mode
(`TestPeakReleasedOnShutdown`): a Marstek gets the charge power 0 and the manual
control off, Omnibattery's peak shaving stays on with the peak limit instead of
the allowed power of the window; a BYD gets the charge power 0, the switch off
(if evcc turned it on) and the limit 0 ("evcc is gone"), so the integration lets
the battery go at once. The cycle
writes nothing any more from then on. It is best effort and
never holds the stop up (`TestPeakShutdownDoesNotBlock`): stop budget add-on 30 s
(`timeout` in its manifest), evcc waits `max(interval, 5 s)` for the shutdown
functions, the hand back takes 8 s at most. The shutdown function runs beside the
cycle; the guard below refuses nothing from then on, so a call that timed out
earlier in the running cycle does not have the hand back refused
(`TestPeakReleasedAfterTimeout`). When the host shuts down, the
supervisor refuses the calls (400 or 503 "not ready", logged at info), and
Omnibattery keeps its last value until evcc runs again. A crash or a kill is not
covered either; there the stored mark hands back with the first cycle after the
next start.

The calls to Home Assistant run inside the cycle, each limited by the client
timeout (10 s). One that does not answer would cost a timeout per call and
stretch the cycle by 40 s and more, so after the first timeout the other calls
of the cycle are refused and the next cycle asks again: a cycle costs one
timeout (`TestHAGuardOneTimeoutPerCycle`, `TestHAGuardOneTimeoutPerCycleBYD`).
The EEG counter is not read for a minute after a timeout of its own
(`TestHAGuardEegCounter`). An entity that cannot be read (timeout, 404, 5xx) or
is `unavailable` or `unknown` is not written to: Home Assistant answers a call
to such an entity with success and does nothing (`TestNumberSetterReadFailure`,
`TestOmniNotAvailableKeepsHold`). A release that meets one keeps what evcc holds
(`peakShavingOwned`, `peakShavingProtOwned`) and tries again in the next cycle,
also while Home Assistant starts and does not know the entities yet
(`TestOmniReleaseHangs`, `TestOmniEntityNotLoaded`). Only an entity that Home
Assistant does not know at all (deleted, renamed; 404 when reading it) counts as
handed back in a release, with a warning in the log: a switch as off, the charge
power as written. The release would otherwise never land, keep
the manual control of a Marstek on in the mode Charge and block every change of
the entities (`TestOmniSwitchGone`, `TestOmniReleaseEntityGone`).

The limit applies to the clock-aligned 15 minute window: `allowed` =
`(limit × 15 min − energy drawn so far) / time left`, so energy left unused
earlier allows more and a short spike is only covered when the window would end
above the limit. It is at most `cap × limit` (default 2), stops growing from the
freeze minute (default 12) as a meter clock off by seconds could move a late
draw into the next window, and the last cycle borrows the next window's
budget. What evcc did not see, after a start or a gap, counts at the limit; so
does a gap of over 2 minutes inside a window that the grid power or a changed
source has to fill in (a counter of the same source before and after covers it),
and such a window stays out of the statistics (`TestMeterUnmetered`).

The energy drawn comes from the energy counter of the main circuit's own
meter (the circuit's meter, if it has an energy counter; source `circuit`,
*Zähler des Stromkreises*), else the grid meter's import counter, else the grid
power. The circuit meter
sees the real power at the connection, where the grid meter's import counter
may leave out a part of it (an energy community); the circuit's configuration
is read as it is, `meter` resolved through the meters, nothing in the circuit
code is touched (`core/site_peak_circuit.go`, `TestPeakCircuit*`). While the window is metered with it, its power of the same cycle replaces the grid meter's power for the gaps, the allowed power and the setpoint (`TestPeakCircuitPowerForSetpoint`); if that power cannot be read, the cycle uses the grid meter's counter and power. A circuit meter that is the grid meter itself is not used. A failed reading, a 0
of the counter (as evcc takes it for the grid meter) and a reading below the last
are replaced by the grid power for that interval. The lower reading only becomes
the new base once the next one confirms it (a real reset); back at the old level
it was a glitch, and the counter's step leaves out what the grid power already
counted (`TestMeterCounterGlitch`). A step beyond what a grid connection draws
(100 kW) is no measurement either. A counter standing still while the grid power
says more than 20 Wh in 2 minutes is replaced for the rest of the window
(`peakShavingSource`).

The circuit meter's counter is also recorded per 15 minute slot by the collector
`grid-peak` of its own group `gridpeak`, which is in no balance, flow or
group of the energy page (`TestGridPeakInNoBalance`); another circuit meter
starts a fresh recording, also after a restart (`gridPeakMeter`). evcc's monthly
peak (evcc PR 35251, taken in ahead of its release as one commit, inert until a
limit is set) reads it: a hook in `updateGridPeak` (`core/site_gridpeak.go`) takes
the collector from `site.gridPeakCollector()` (the circuit meter's, else the grid
meter's) instead of the grid meter's (`TestGridPeakReadsCircuitMeter`). The
priorities read a circuit's `EffectiveMaxPower`, so they see that limit and the
HEMS limit as well (`TestPrioritiesSeeTheGridPeakTarget`).

A counter coarser than 0.01 kWh or updating less often than every 30 s delays the
cut by the counter lag; the value from the window end then only counts in the
next window (a known compromise, `TestMeterLateCounter`).

Below the reserve the battery is kept in normal mode; a battery mode set from
outside through the api stays. So does a hold evcc decides itself, e.g. for a
fast, plan, min soc or smart cost charging vehicle, while the optimizer is not
automatic: both controllers still cover peaks while held, and the reserve is not
drained into the vehicle (`TestPeakReserveKeepsEvHold`,
`TestPeakReserveKeepsEvHoldGridDischarge`).
While the demand without the battery exceeds the limit, or the grid power the
running window still allows if that is less (an earlier peak used up its
budget), grid charging pauses and stays off for the hold-off, so it cannot add
to the peak.

Without meter values for over 2 minutes the reserve ends and grid charging
pauses until they are back; the limit then is the peak limit, not the allowed power of the window (`TestPeakMetersLost`).

Three outages come without an error from the meter and count the same
(`core/site_peak_readings.go`). A grid meter that has no power (a Home Assistant
sensor `unavailable` or `unknown`): evcc keeps the last value, the hook
`setPeakGridEnergy` reports that the power was not read, and the cycle meters
nothing and keeps the limit instead of integrating on the old value
(`TestPeakGridUnreadIsAnOutage`). A grid power that is a number but stays
exactly the same for over 2 minutes while the battery power moves by more than
500 W (a template sensor or an mqtt topic that does not expire): a battery that
follows the demand shifts the grid power, so it is no reading
(`TestPeakGridFrozenIsAnOutage`, `TestPeakGridFollowingBatteryIsNoOutage`); the
outage then counts from the start of the standstill. A battery whose
power cannot be read (evcc leaves it at 0 W, for an unavailable Home Assistant
sensor without a log line; `setPeakMeterRead` in `collectMeters` takes the
result of each read): the setpoint adds the battery power back, so it would
jump between the value with and without it every cycle (3000, 0, 3107, 0 W) and
write to Home Assistant each time (`TestPeakBatteryUnreadIsAnOutage`,
`TestPeakMeterHookReportsRead`). Logged once per cause as a warning. Template sensors for the grid power and the energy counter have to
report `unavailable` or `unknown` when their source fails (`has_value()`), not
0: a 0 is a reading, evcc cannot tell it from a real one.

The window, the allowed power, the setpoint and the hysteresis are in
`core/peak`, which knows nothing about the site and has its own tests;
`core/site_peakshaving.go` feeds it and handles settings, Home Assistant and the
battery mode.

**One limit**: the peak limit is evcc's grid import peak limit (`gridPeakBaseline`,
*Externe Begrenzung → Statische Limits → Netzbezugsspitze*; the value on the battery
card opens this dialog, its static tab also without experimental and country), which also limits the loads. evcc lifts it while a loadpoint charges in fast mode; a heater or other integrated device (feature `heating` or `integrateddevice`) in fast mode keeps it, so it runs fully but gives way at the peak in the order of the priorities (`core/site_peak_fast.go`, `TestGridPeakFastHeater`). Once the month has a higher peak, shaving below it saves nothing, so the
battery's limit (`peakShavingLimit`, no longer stored) is the higher of the two; a
new month starts at the limit again. Without a limit there is no reserve. A changed limit counts for the window in the same cycle, also its cap of 2 x limit (`TestPeakLimitChangeSameCycle`); the month's peak of a window that just completed follows in the cycle after. See `core/site_peak_limit.go`.

**One month's peak** (`core/site_peak_month.go`, `PeakCompleted` in `core/metrics/peak_completed_custom.go`): with a grid-peak collector (`gridPeakCollector`: the circuit meter's, else the grid meter's) the statistics of the running month also hold evcc's peak from the metrics: the highest completed quarter hour of the whole month (not the running one, no recovered slots; evcc's `dailyPeakEnergy` plus a query for the start of that slot, cached per slot) in `metricsPeak`/`metricsPeakAt`, set again every cycle, so it goes down when the metrics are corrected (no migration, missing = 0). The own measurement (`peak`, `peakAt`, raised by every completed window) stays as it is. What the card, the status, the tariff and the published months show, and what the battery's limit takes without a reset, is the higher of the two with its time (`effective`); the limit is rounded down to 10 W. A source that starts mid-month (a circuit meter set up later) or a failed query therefore does not take the peak away, a corrected outlier in the metrics does lower it. With a reset this month the limit takes the higher of the metrics' peak since the reset (a second query, cache of its own) and the own one (`resetPeak`); the statistics keep the real peak. The caches belong to the collector and are only kept once it has moved into the running slot, before that it has not written the slot that just ended. `demand` and the interventions stay the own measurement (evcc does not know them), as does the quarter hour that is running (budget, `allowed`). Tests `TestMonthPeak*` (`TestMonthPeakSourceSwitch`, `TestMonthPeakCorrection`), `TestPeakCompleted*`.

**Statistics** (collected, no dialog at the moment; *Mehr → Peak Shaving* shows the peak status): per month the highest quarter hour with
and without the battery and how often it covered a peak; only quarter hours
metered from their start count, kept for 24 months (`peakMonths`,
`core/site_peak_stats.go`). "Without the battery" adds back only what the
battery gave to the house, not what it fed into the grid (`TestMeterCompleted`;
with a counter an approximation, as the import counter knows no export). Each month also keeps its baseline, the highest
limit set by hand in it; months from before
get the current one at the start. A month is looked up, never assumed to be the first entry; one entered late (a window of the month before) is put in its place with no baseline, and a list with a month twice is merged at start.

**Capacity tariff** (no dialog at the moment, the entry comes back with evcc's own view; route `peaktariff` and the stored values stay): price per kW
and year up to a threshold, a higher one above, at least a minimum and a share
of the agreed power; zero price = off. Each month's cost with and without the
battery and the saving are kept with the statistics (not shown at the moment); the saving only counts
above the month's baseline, as the grid draw up to it is allowed anyway. Prefilled with the
Austrian draft for 2027 (33.82 EUR/kW/year up to 10 kW, double above, at least
20 % of the agreed power and 2 kW). See `core/site_peak_tariff.go`.

**Battery type Marstek (Omnibattery)** (*Lastmanagement-Details → Peak Shaving →
Batterietyp*). Omnibattery regulates the battery itself (zero feed-in) and has a
peak shaving of its own (capacity protection): below a soc threshold it
discharges only while the grid power is above a limit, and it keeps charging
from the pv surplus. evcc is the input of that peak shaving:

- the *switch* of the peak shaving (`switch.` or `input_boolean.`),
- the *limit* and the *soc threshold* (`number.` or `input_number.` each).

Peak shaving cannot be turned on without these three
(`TestOmniPeakShavingNeedsEntities`). Grid charging additionally needs, in the
section *Netzladen (nur Marstek)*, the
*manual control switch* (`switch.` or `input_boolean.`) and the *force mode*
select (`select.` or `input_select.`, offering `None`, `Charge` and `Discharge`
exactly so; checked when set, `TestOmniEntityChecks`), next to the charge power
entity of *Batterie → Netzladen*.

At the end of each cycle (after the battery mode, `updateBatteryModePeakAware`)
`applyOmni` does two independent things:

| Situation | Omnibattery peak shaving | Limit | Soc threshold | Manual switch |
| --- | --- | --- | --- | --- |
| peak shaving on, normal (also below the reserve) | on | allowed power of the 15 minute window | reserve, at least 20 % | off (Omnibattery regulates) |
| grid charging with a setpoint > 0 | on | as above | as above | on, mode `Charge`, charge power = setpoint |
| grid charging ends | on | as above | as above | charge power 0, then off |
| no meter values for over 2 minutes | on | the peak limit, no window | reserve | off (grid charging pauses as before) |
| peak shaving off, battery type or an entity changed | off, only if evcc turned it on | stays | stays | as above |

- **Limit:** `allowed` of the window (`peak.State`, i.e. limit, budget, follow,
  cap and freeze as for BYD), in whole watts, fitted to `min`, `max` and `step` of
  the entity and rounded down, so it is the stricter
  (`TestOmniProtectionLimitWholeWatts`). An entity that cannot be read is not
  written, its minimum is unknown; the step fails and the next cycle tries again
  (`TestOmniProtectionLimitNotReadable`). A lower limit is written right away, a
  higher one only once it is at least 500 W above the entity, which spares
  Omnibattery a configuration write in nearly every cycle
  (`TestOmniProtectionLimitFollowsWindow`), and only once the demand (grid and
  battery) comes within 2000 W of the limit in the entity: below that a higher
  limit changes nothing (`TestOmniLimitRiseNeedsDemand`, BYD alike). Without
  meter values and at shutdown a rise is written as before. Below the entity's minimum (500 W)
  the minimum is written, Omnibattery takes no lower limit
  (`TestOmniProtectionLimitMinimum`). Omnibattery has no window of its own,
  this is how evcc passes the 15 minutes on. The allowed power counts for the
  running window only: a meter failing at the end of a window leaves the window
  of the last cycle behind, and its frozen value (up to twice the limit) would go
  on into the next one for the 2 minutes until the meters count as lost; from
  the first cycle in the new window the peak limit applies
  (`TestOmniWindowEnded`).
- **Soc threshold:** the reserve (100 % while the optimizer's automatic mode
  holds the battery, see 16), at least 20 % (the lowest value of the entity),
  rounded up to the step (`TestOmniProtectionThreshold`), every change written. The soc selects offer
  95 to 20 % in 5 % steps for this type; a lower reserve from a profile or the
  api counts as 20 % everywhere, for evcc's state, the optimizer, Omnibattery and
  the battery page and api, which show 20 %; the value set stays stored for BYD,
  which has no such floor
  (`TestOmniEffectiveReserve`). There is no reserve hysteresis for
  Marstek (`TestOmniNoHysteresis`): evcc's state of the reserve changes exactly
  at the reserve, as Omnibattery's threshold does.
- **Order:** threshold, limit, switch; a failing step stops the rest of that
  cycle and the next cycle starts again (`TestOmniProtectionOrder`). Each is
  written only if Home Assistant shows something else, so a change by hand is
  corrected in the next cycle (`TestOmniCorrectsHandChange`).
- **Below the reserve evcc never takes the battery into manual control**, writes
  no `None`, no `Discharge` and no discharge power, whatever the soc and the grid
  power are. The battery with manual control would stand still and not even
  charge from the pv surplus (`TestOmniBelowReserveStaysAutomatic`, the failure
  of 10 October). No discharge power is ever written
  (`TestOmniNeverTouchesDischarge`).
- **Owned:** evcc switches the peak shaving off only if it turned it on
  (`peakShavingProtOwned`, stored, so it survives a restart,
  `TestOmniReleaseAfterRestart`); one turned on by hand stays while evcc's peak
  shaving is off, but once evcc drove it with its values evcc owns it and turns
  it off afterwards, its last limit would stay otherwise
  (`TestOmniProtectionLeavesSwitchWhenNotOwned`). Limit and threshold stay in any
  case. Grid charging without the manual switch or the mode sends nothing and
  logs a warning, once until both are set up again
  (`TestOmniGridChargeWithoutManualWarns`). The manual switch is released only if evcc held it (`peakShavingOwned`):
  the charge power to 0 first, written only where the entity shows another value,
  then the switch off; if the 0 fails the switch stays on and the next cycle
  tries again (`TestOmniGridChargeEndZeroFails`, `TestOmniGridCharge`); a charge
  power entity Home Assistant does not know counts as written. A switch
  turned on by hand stays while evcc does not control
  (`TestOmniLeavesManualAloneWhenNotOwned`).
- **Changes:** removing or replacing a switch, removing the limit or the
  threshold entity, and a change of the battery type release what evcc holds
  first and are refused with `errHandBack` if that fails
  (`TestOmniChangeRefusedWhenNotReleased`, `TestOmniRelease`). Without one of the
  three entities peak shaving turns itself off; without the manual switch or the
  mode only grid charging stops. Running peak shaving cannot be moved to a type
  lacking what it needs (`TestOmniTypeNeedsEntitiesWhileOn`).
- Grid charging without a charge power entity switches nothing (`TestOmniGridChargeWithoutChargeEntity`). The
  scripts of the evcc battery modes should no longer touch the manual control,
  the mode and the power of this battery. `peakShavingManual` is published: the
  mode evcc holds while grid charging, empty = not controlling. Omnibattery
  measures at its own grid meter, evcc at its own; if they differ, the cap is a
  little off. Code in `core/site_peak_omni.go` (this type) and
  `core/site_peak_ext.go` (shared); no new hook.

**Battery type BYD (evcc Peak Fronius)** (default). The integration
`evcc_peak_fronius` (own repository, installed with HACS) regulates a Fronius
GEN24 with a BYD battery through fronius_modbus: above the soc threshold
Fronius runs self-consumption on its own, below it the integration sets the
discharge limit so only what exceeds the limit is covered. Until now evcc wrote
the discharge power into a number entity itself; that way is gone (the key
`peakShavingEntity`, the routes `/peakshavingentity`, the free value and the
field *Entladeregler* with it). evcc is the input, as for a Marstek:

- the *switch*, the *limit* and the *soc threshold* of the integration
  (`switch.evcc_peak_fronius_peak_shaving`, `number.evcc_peak_fronius_limit`,
  `number.evcc_peak_fronius_soc_threshold`); peak shaving cannot be turned on
  without them (`TestBydNeedsEntities`).
  The charge power entity of *Batterie → Netzladen* is
  `number.evcc_peak_fronius_grid_charge_power`.

`applyOmni` writes at the end of each cycle, in this order (`TestBydProtection`):

| Situation | Soc threshold | Limit | Switch |
| --- | --- | --- | --- |
| peak shaving on | the reserve (no floor), 100 % while the optimizer holds | allowed power of the window, at least 100 W | on |
| peak shaving off | stays | as above (sign of life) | off (if evcc turned it on) |

- **Battery mode:** stays evcc's standard. evcc calls the Home Assistant scripts
  of the battery modes as before, and these set the *request* of the integration
  (`select.evcc_peak_fronius_request`: `normal`, `grid_charge`, `hold`) themselves;
  the fork does not write it. Example: the script of the mode hold sets
  `select.evcc_peak_fronius_request` to `hold`. The scripts must not touch the
  Fronius storage mode, the integration does. A `hold` with the peak switch on
  covers peaks only (the integration decides, `TestBydOptimizerHold` for the
  threshold of 100 % while the optimizer holds). The charge power is written as
  before.
- **Limit as sign of life:** the integration gives the battery free (storage
  mode `Auto`) if evcc has not written the limit in the running quarter hour
  (2 minutes of grace), also when the value stays the same. So evcc writes it at
  least once per quarter hour, in the first cycle of each
  (`TestBydLimitEveryQuarter`), never less than 100 W, and again when the entity
  shows 0 (an older integration set it to 0 at the start of every quarter hour),
  which a rise of less than 500 W would not otherwise
  (`TestBydLimitSignOfLife`); the Marstek has no such rule. evcc writes it in every cycle as long as the limit entity is set and a
  battery is configured, peak shaving on or off and whatever the battery mode is,
  as the integration would take evcc as gone otherwise
  (`TestBydLimitWithoutPeakShaving`).
- **Release:** switching peak shaving off, a changed type or entity turn the
  switch off (`TestBydRelease`); stopping evcc also sets the charge power to 0
  while charging and then writes the limit 0, which the integration takes as
  "evcc is gone" and lets the battery go at once (`TestPeakReleasedOnShutdown`,
  `TestPeakShutdownDoesNotBlock`). A change that cannot release is refused with
  `errHandBack`. A crash or a kill is covered by the integration (sign of life)
  and by the stored mark of the switch at the next start.
- The reserve steps are 5 % for this type, the hysteresis a fixed 2 %, the band of the
  integration (`bydHysteresis`). Code in `core/site_peak_byd.go`; no new hook.

As a Marstek does not go below 11 % soc, the soc selects of *Netzladen nach SoC*
offer 15 % down to 11 % in 1 % steps for this type and nothing lower; the peak
reserve starts at 20 % (Omnibattery's lowest threshold), in 5 % steps; BYD keeps
5 % steps everywhere (`assets/js/utils/socSteps.ts`).

```
POST   /api/peakshavingbatterytype/{byd|marstek}
POST   /api/peakshavingmanualentity/{entity}
DELETE /api/peakshavingmanualentity
POST   /api/peakshavingmodeentity/{entity}
DELETE /api/peakshavingmodeentity
POST   /api/peakshavingprotswitch/{entity}
DELETE /api/peakshavingprotswitch
POST   /api/peakshavingprotlimit/{entity}
DELETE /api/peakshavingprotlimit
POST   /api/peakshavingprotsoc/{entity}
DELETE /api/peakshavingprotsoc
```

### Peak status dialog

What peak shaving does with the battery right now and why, for both battery types.
Display only, the control stays as it is. `peakStatus` is derived in Go
(`core/site_peak_status.go`: `peakStatusNow`) and published at the end of the
fork's part of the cycle (after the outputs were written, their failures are part of
the status) and when peak shaving is switched, only when it changed. Empty `state`
= not set up (the entities of the controller or a battery missing): nothing to show.

States, checked in this order: `off` (peak shaving off), `storage` (not reachable),
`meter` (no grid values for longer than `peak.MaxGap`), `gridCharge` (battery mode
charge), `holdShaving` (hold, a peak is covered), `hold`, `shaving` (below the reserve,
setpoint > 0), `saving` (below the reserve), `free`; `gridDischarge` (battery mode
discharge) comes after `gridCharge`. Tests: `TestPeakStatusStates` (each
state, Marstek and BYD), `TestPeakStatusOrder`, `TestPeakStatusValues`.

- *Storage connected*: the outputs written in every cycle (connect, soc threshold,
  limit, switch) did not fail the last time, a battery delivered a soc and the battery
  power could be read, and for BYD the integration's status is not `no_evcc`
  (`TestPeakStatusStorage`). evcc has no age of the battery values, so "delivers
  values" is the result of the last read.
- BYD: the status sensor of the integration is read once per cycle through the shared
  connection (guarded like every call). It is derived from the switch,
  `switch.<x>_peak_shaving` has `sensor.<x>_status`; without it or with another
  name only the extra hints are missing, no error (`TestPeakStatusBydSensor`). Hints:
  `noSoc` (the integration sees no soc), `modeStuck` (the status differs from the hold
  or charge mode evcc set for longer than a minute).
- `freeAt` (reserve plus 2 %) only for BYD; Marstek has no hysteresis.
- A failed write is over when the entity shows what was to be written and nothing is
  written (`TestPeakStatusStorageBack`); the quarter hour shows while it is the running
  window (`TestPeakStatusWindowCurrent`); `limited` (discharge max.) only below the reserve
  or while the optimizer's hold gives way, a hold of another kind sets `held` only
  (`TestPeakStatusHoldReason`); grid discharge is its own state `gridDischarge`; the api path
  publishes without asking Home Assistant, each publication derives the status anew under a
  lock (`TestPeakStatusApiPath`); the integration's sensor is read only while peak shaving is on.
- Events (`TestPeakStatusEvents`, one per change, the start sets the reference only):
  `reserveBelow`/`reserveAbove`, `batteryMode`, `peakSwitch`, `meter`, `storage`,
  `peakEnd` (with the most the battery gave and the duration), next to the existing
  `peak` and `gridChargePaused`. A change of the mode, the meter or the storage is logged
  when it stayed for a minute, with the time of the change (`TestPeakStatusEventsDebounced`). Kept 7 days, see [8](#8-loads-and-events-in-the-dialog).

The dialog (*Mehr → Peak Shaving*, shown with peak shaving set up, also while off, or with loads in load management): a tile (color, icon, title, one
sentence, storage / grid / quarter hour or battery as bars, reserve and limit) and
below it what is happening in a longer sentence, notes (mode, storage connected,
discharge, hints of the integration), the running quarter hour (bar, time mark,
what it still allows, orange while that is less than the grid draw now), the month's
peak with the interventions and the last events (5, *Mehr* shows all from
`GET /api/peakshaving/events`). Peak shaving off shows `off`. Components
`PeakStatusModal` (mounted by `GlobalModals.vue`), `PeakStatusHero`, `PeakStatusLoads`, texts and numbers in
`peakStatus.ts` (`peakStatus.test.ts`); texts `battery.peakStatus.*` and
`lmoverview.event.*`, `lmoverview.state*`. No hook of its own; watched in `watch.json`.

## 12. Battery profiles

Named sets of settings (e.g. summer, winter) under *Lastmanagement-Details →
Profile*, picked on the battery page. A profile can hold soc grid charging, the
battery usage (priority, buffer and buffer start soc, discharge lock), peak
shaving (on/off, reserve, limit) and each wallbox's solar share; values not
ticked are left alone. Applied through the regular setters; priority, buffer
and buffer start soc are checked together and set bottom up, as evcc checks
each against the other two. A disabled loadpoint has no instance: its solar share is refused with an error, the other values still apply. In the optimizer's automatic mode the discharge lock is skipped (the optimizer decides it, evcc refuses the setter, `ErrOptimizerAutomatic`), DEBUG line in the log; the other values apply and the profile counts as active (`TestLmProfileDischargeControlAutomatic`). Without automatic mode the value applies again; the profile dialog says so next to the field. Type in `core/lm/profile`, the rest in
`core/site_lm_profiles.go`.

```
POST   /api/lmprofile             create or update, json body
DELETE /api/lmprofile/{id}
POST   /api/lmprofile/{id}/apply
```

## 13. Home consumption forecast

*Erweitert → Verbrauchsprognose* (`homeForecast`): evcc forecasts the home base
load for the optimizer from the last 28 days per quarter hour.

- *Nach Wochentag* takes each day from the same weekday of the last 8 weeks; a
  weekday without complete data falls back to evcc's forecast
  (`core/site_load_weekday.go`).
- *Manuell* uses an uploaded csv load profile: average home power per quarter
  hour (or hour) per month, working days and weekends apart (`01-werktag`,
  `01-wochenende`) or together (`01`); missing day types take the other one,
  missing months the nearest. It is mixed with the measured energy of the last
  8 weeks (recent days count more, half-life 4 days): the profile scaled to the
  recent level, the recent profile per day type, weighted 0.5 while the profile
  fits and up to 0.9 the more it differs, and a deviation over 25 % in the last
  3 hours carries over and fades out. Without a usable profile evcc's forecast
  applies (`core/site_load_manual.go`, `POST/DELETE/GET /api/lmhomeprofile`).

*Sicherheitszuschlag Verbrauch* sets evcc's `profilePercentile`: a higher
percentile per quarter hour instead of the mean, for all of these profiles.

## 14. Battery identification

*Lastmanagement-Details → Batterie → Vermessung* learns the usable capacity and
round trip efficiency from evcc's stored 15 minute battery slots of the last 60
days: charging runs over at least 20 % soc give capacity / η, discharging runs
capacity × η; from the medians of at least 3 runs each, capacity = √(kc × kd)
and round trip = kd / kc. Runs with a soc jump, a gap or reverse flow are left
out. Plausible: 50-120 % of the configured capacity, 60-100 % round trip.
Refreshed every 6 hours. With *Gemessene Werte verwenden* the optimizer and
one-time grid charging use the measured values. See
`core/site_battery_ident.go`.

## 15. Energy community (EEG)

Part of the export goes to an energy community at a fixed price, the rest gets
the regular feed-in tariff; where the plant takes part of its power from the
community, that import has a price of its own. Everybody enters only the pair
that applies: *Konfiguration › Tarife › EEG hinzufügen* has two pairs, each a
Home Assistant counter (kWh, Wh or MWh) and a price (currency per kWh, 0
allowed), *EEG-Bezug* and *EEG-Einspeisung*. There is no role switch.

- a pair counts only with counter **and** price; with one of them alone evcc
  calculates as without the community (`POST /api/eeg`, body
  `{importEntity, importPrice, exportEntity, exportPrice}`, answers 400 for a
  pair that is not complete, a negative price or a counter Home Assistant does
  not know as energy counter; nothing is applied then; only a changed counter is
  checked, so a price can be changed while Home Assistant is down). The state `eeg` carries
  both pairs, the settings are `feedInEegEntity`, `importEegEntity`,
  `eegExportPrice` and `eegImportPrice`
- the prices are fork settings, not an evcc tariff: the tariff type `feedInEeg` of
  earlier versions is gone, the price is entered once again
- each counter is recorded per 15 minute slot by a collector of group `meter`
  (`feedin-eeg`, `import-eeg`), which evcc keeps out of every balance; a changed
  counter starts a fresh recording
- the import counter also gives the power the plant takes from the community
  (`importEegPower`, W): the counter difference over the last 5 minutes of
  readings, at least a minute apart, 0 without a complete pair or without a
  reading for 10 minutes; a counter that goes back or is replaced starts the
  window again. It is the truth over a session, only the moment lags by up to
  the window (the power of the pv system it is set up as is the available one)
- a counter or the battery entity that could not be resolved at the start (Home
  Assistant not reachable) is resolved again in a later cycle, once a minute at most
- the home battery has a price of its own, independent of the pairs: the Home
  Assistant entity `batteryPriceEntity` (sensor or input_number, unit ct/kWh or
  the plant's currency per kWh as code or sign such as EUR/kWh or €/kWh; Rp. or another currency is refused) with the mixed price of the stored energy
  (`POST /api/eeg` takes it with the pairs, checked against Home Assistant when
  it changes, 400 for another unit; the state `eeg` carries it and the current
  value `batteryPrice` in the currency per kWh). It is read every cycle
  (`core/site_battery_price.go`); with no value (unavailable, not a number,
  negative) there is no price and evcc values the battery's energy at the
  feed-in tariff as before. The first value of each slot is stored once in
  `tariffs_eeg.battery`, so a price entered or changed later does not change
  past slots (`kind=battery` for the fix routes below)
- charging sessions: evcc prices what the loadpoints draw per cycle as grid share
  × grid tariff + green share × feed-in tariff (`effectivePrice`, which gives the
  price and the average price of a session). With a complete import pair or a
  battery price the green part is split (`core/site_eeg_price.go`,
  `eegEffectivePrice`): the EEG import that reaches the loadpoints (home first,
  then loadpoints, the rest charges the battery; the power is `importEegPower`)
  at the EEG import price, the discharge of the home battery at the battery
  price (without a value: feed-in tariff), the rest (own pv) at the feed-in
  tariff. pv and discharge split the green power as the energy page attributes it
  (`metrics.LoadpointSources`: pv goes to the export and the home first, the battery
  covers the rest), so the session and the costs per consumer agree. Without a pair and without a battery price it is evcc's price; the
  solar share of a session and sessions already stored are not touched
- the prices of a complete pair are stored per slot in `tariffs_eeg` (`price` the
  export, `import` the import), once per slot: a price entered later does not
  change past slots, one that is missing in the row of the running slot is added
- `GET /api/feedinsplit?from&to&aggregate` returns per bucket: export, EEG,
  regular = export − EEG (the EEG part never exceeds the export of the slot), the revenue of both and the EEG import
- costs per consumer: evcc values every own energy at the feed-in tariff of the
  slot. For the consumers and loadpoints of the energy page
  (`core/metrics/eeg_flow_custom.go`, `eegFlowPrice`, called at the end of evcc's
  `accumulate`) a slot with a row of EEG prices adds the difference to evcc's
  cost (price − feed-in price, 0 without one, only slots with a grid price):
  the EEG import that reached home and loadpoints at the EEG import price (the
  split of the summary below, so the corrections of all consumers add up to its
  `costDelta`; each consumer gets its part of the pv of its sink), the energy
  from the battery to home and loadpoints at the battery price of the slot
  (`tariffs_eeg.battery`, slots without one stay at the feed-in tariff). The
  EEG part stays out of the flows of the whole site, because the savings of the
  summary correct them with `costDelta`; the battery part is in both. Rolled up
  days hold these costs: `PUT`/`DELETE` on the prices drop the rolled up days of
  the range, and the first start with the battery column drops the whole
  rollup once if the table has rows (it is rebuilt)
- optimizer (`core/site_optimizer_eeg.go`): the optimizer gets a feed-in price per
  slot (`PE`). With a complete export pair it is the blend of the EEG share of the
  export of that hour of the day over the last 28 days (`QueryFeedInSplit` per
  hour, read once per hour; a failing read keeps the last values, is tried again in the next hour and warned once) at the EEG price and the rest at the feed-in tariff of
  the slot, so a dynamic tariff works too (`eegFeedInRates`, called right after
  evcc's `feedInRates`). An hour with the export of fewer than 7 days keeps the
  tariff. The blend never exceeds the grid price of the slot (else the optimizer
  buys from the grid to sell to the community); without an export pair the request
  is evcc's. The blend is published as
  `eegOptimizerFeedIn` (`share` of the export that is EEG, `eegPrice`,
  `feedInPrice`, the mean tariff of the plan; null while it is not used), the
  optimizer page says so in one line (`EegFeedInNote.vue`). The value of the
  battery's energy for the optimizer and the end of horizon value are not changed
- `GET /api/eegsummary?from&to` returns the part of the energy community of a
  period for the summary of the energy page (`core/metrics/eeg_summary_custom.go`;
  evcc's flow calculation is not changed, the slots are read the same way and
  attributed with evcc's `attribute`):
  - import: the energy community feeds the plant as a pv system. Per slot the
    counter, capped at the pv energy that reached home, loadpoints and battery
    (what is exported is no EEG import), is EEG import: home first, then
    loadpoints, the rest charges the battery (`importHome`, `importLoadpoint`,
    `importBattery`)
  - savings: evcc values own energy at the feed-in price. For the EEG import to
    home and loadpoints the EEG import price counts instead: `costDelta` =
    kWh × (import price − feed-in price), only for slots with grid price and
    import price, without a feed-in price evcc values pv at 0 and so does the
    delta (`deltaEnergy` is the kWh it covers)
  - export: of the grid meter's export the counter is EEG (`exportEeg`, of it from
    pv `exportEegPv`), the rest regular, with the revenue of both; only slots with
    an export price are split
  - slots without a price row (before the pair was complete) stay as evcc counts
    them
  - days evcc has rolled up (`meters_flows_daily`) are kept per day in
    `eeg_summary_daily` (`core/metrics/eeg_daily_custom.go`): the missing days of a
    period are summed in one pass when it is first read, so a year then reads
    about 365 rows instead of every slot. A row counts only with the key of evcc's
    row it was made with (hash of that row and `eegDailyVersion`, raise it when
    `EegSummary` or `add` change); a change that drops evcc's rolled up days drops
    them too (hook in `deleteDaily`, the database merge of the test version in
    `dropRollup`); the rest of the period is read from the slots as before
    (`TestEegSummaryDaily`)
- only counters are used; pv control, load management and peak shaving are
  untouched
- fix the stored price: the slots are written once, a price entered later does
  not change them. `DELETE /api/db/metrics/tariffs/eeg?from=<rfc3339>&to=<rfc3339>`
  removes the prices of the range (slots without a price count as without
  revenue; a row without any price goes), `PUT /api/db/metrics/tariffs/eeg?from=…&to=…&price=0.082`
  sets the price (currency per kWh, finite and not negative) of the stored slots in
  the range; both take `kind=import` for the import price, the default is `export`; slots without a row stay without a price. Both bounds are required,
  the group needs the admin password or the api key (`ensureDbAuth`), the change
  cannot be undone: back up first (Configuration, Backup)

On the energy page the summary shows the community (only with a complete pair; the
EEG import energy counts in every slot of the counter, also before the price was set,
only the savings need the stored price):
the ring *Erzeugung* counts the own pv only (the EEG import is no production) and
splits the export in *Einspeisung* and *EEG-Einspeisung*, the part *Verbrauch*
(evcc's *Eigenverbrauch*) shrinks by the EEG import; the ring
*Gesamtverbrauch* gets *EEG-Bezug* as a blue part of its own out of the pv. The
autarky is unchanged (the community is no grid import), its subline names both:
"225 kWh aus dem Netz, 60 kWh aus der EEG". The savings use the EEG import
price for that energy: evcc's savings minus `costDelta`, "x statt y ct/kWh" with
the same cost (`components/Energy/eegSummary.ts`). Without a complete pair the
page is as evcc's, except for the word *Verbrauch*.
The chart *Übersicht* splits *Eigenverbrauch* per bar: the EEG import counter (the
counter is enough, no price needed) gives *EEG-Bezug* in blue right above it, at most
the bar's self-consumption; what went into the battery stays in *Batterie laden*.
The chart *Energiefluss* (sankey) gets *EEG-Bezug* as a blue source of its own: the
summary's split (home, loadpoints in the share of their pv between charging and heating,
battery) is taken out of the pv links, the pv node's total gives it up.

In the ui: *Konfiguration › Tarife* has the card *EEG* (en *Energy community*) with
the rows *EEG-Bezug* and *EEG-Einspeisung*, each "x,x ct", "nicht festgelegt" or
"unvollständig" (red, a pair with counter or price alone). *EEG hinzufügen*
below the feed-in tariff opens the dialog with a section per pair (counter,
checked against Home Assistant, and price in ct/kWh); it saves only when each
section has both or none (`EegCard.vue`, `EegModal.vue`, `utils/eeg.ts`). A
third section *Hausakku* (en *Home battery*) holds the entity of the battery's
mixed price (field *Mischpreis*, empty = off, it needs no pair); the card shows
a third row *Hausakku* with the current price ("4,8 ct"), "nicht festgelegt" or
"kein Wert", and the card is there as soon as a pair or the entity is entered.
The import needs to be set up in evcc as a pv system (the grid meter is the
supplier only).

See `core/site_eeg.go`, `core/site_feedin_eeg.go`, `core/site_import_eeg.go`,
`core/metrics/feedin_eeg_custom.go`.

### Battery grid charging on the energy page

The part of the grid import that charged the home battery is shown in orange
(*Netzladen Batterie*, en *Battery grid charging*) in the overview (*Übersicht*,
below the grid import) and in the grid card (*Netz*, a bar of its own like the EEG
import); the grid import loses that part, so the sum stays. The battery charging
above the line of the overview gives up the same part (charging plus grid charging
is never more than the real charge). In *Verwendung* the part is a series of its
own right before the first battery, cut out of the batteries' bands (below the line
first, then above; at most what the batteries take in per bucket, so the bars keep
their height); in *Energiefluss* the link grid > battery and its band in the battery
node are orange (no legend, the tooltip names the link). The calendar view of the
grid card and the cost tiles stay as they are. Without a battery or without grid
charging in the period nothing changes.

`GET /api/gridcharge?from&to&aggregate` returns per bucket the flow grid > battery
of evcc's attribution (`attribute`, `core/metrics/gridcharge_custom.go`), summed
over the quarter hours of the bucket: the grid feeds home first, then the battery
(a month or year bar is the sum of its quarter hours, not a calculation on its
totals). A quarter hour below 50 Wh (`gridChargeMin`) does not count, it stays plain grid
import (mostly meter timing); the flow diagram keeps evcc's link as it is. It is a calculation like in the flow diagram, not a measurement; no
database column, so it applies to all stored days. The page splits the series in
`components/Energy/gridCharge.ts`; the color is evcc's `--evcc-orange`, or the one set for it (next section).

### Colors of the fixed charts

Sun, battery, grid, feed-in, battery grid charging and the EEG import have a color dot in
the legends of the overview and the grid card of the energy page, like the devices: a tap
opens the color picker, an empty color is the standard again. One color holds for light and
dark and for every page, also the energy flow of the start page. The colors are stored as
the setting `chartColors` (json, keys `pv`, `battery`, `grid`, `export`, `gridCharge`,
`eeg`) by `PUT /chartcolors` (`{"key":"grid","color":"#RRGGBB"}`, login like the other
configuration routes), kept apart from the device colors: a device may be called "pv". The
page applies them on the css variables `--evcc-pv`, `--evcc-battery`, `--evcc-grid` and
`--evcc-export`, so evcc's code takes them without a change (`chartColors.ts`,
`installChartColors`); `groupColor` takes pv and battery from there, grid charging and EEG
read the same state (`gridChargeColor`, `eegColor`). A legend entry gets the dot of a fixed
color when its builder names the key (`Legend.chartColor`: by series position in the flow
view of the overview, by tag on the series of the fork, set in the grid card; `mixins/chartColorLegend.ts`);
devices, the house, lines and the usage view's device bands have no dot, two keys of one color do not shadow each other. The battery
cards keep the palette of each battery, the key `battery` is the color of the sum.
Tests: `chartColors.test.ts`, `ui/colors_chart_test.go`, `TestChartColorRoute`.

## 16. Optimizer inputs

The optimizer plans battery and vehicle charging and today advises (soc
forecast, suggestions). The fork gives it its settings as inputs, so the plan
matches what the fork will do (`core/site_optimizer_lm.go`):

- peak shaving: the limit as hard grid import limit (`p_max_imp`), the reserve
  as minimum soc (`s_min`) in the first solve. Where that plan leaves peaks
  uncovered, or the battery is below the floor now, it is solved again
  (`core/site_optimizer_reserve_pass.go`) with the battery's own minimum and a
  floor per slot (`s_goal`) that follows the fork: lowered by the peaks it
  covers, raised by what really charges (pv surplus less what vehicles take,
  running and one-time grid charging), never by grid charging the optimizer
  only chooses. The floor is checked once more and solved a third time where it
  drifted.
- soc-based grid charging: the start soc as minimum; from the slot the battery
  reaches it the rest is solved again (`core/site_optimizer_soc_pass.go`) with
  the stop soc as goal, as the optimizer only knows minimums. While charging
  runs the stop soc is a goal of the first solve.
- the peak limit stays a hard grid import limit in the plan, also with a
  circuit limit set higher: the loads then draw more than planned and only the battery cuts, which is right for the battery.
- grid charging goals follow the charge slot by slot as the fork does it, at the
  grid charge power with the charging efficiency; with peak shaving only with
  the room below the limit, paused while a peak runs.
- one-time grid charging: the target as goal at the chosen time, or right away.
- a goal is set for step 1 at the earliest, the optimizer ignores one in step 0
  (a goal reached within the current step, an order past its time). The rule is
  pinned by `TestLmOptimizerScenarios/goal_soc_binds_from_step_1`.
- grid charging refused right now (held back by the circuit) is not offered
  (`charge_from_grid`).
- load management: a loadpoint plans with at most its circuits' power and current,
  priorities 0-3/4-6/7-10 become `c_priority` 0/1/2.
- snow on pv: the solar series is 0 while the switch is on, see [19](#19-snow-on-pv).
- a price tariff set as planner tariff is the grid price the optimizer plans
  with (`p_N`); statistics and costs keep the grid tariff. With real prices
  close to the feed-in price the optimizer never discharges (stored energy is
  valued at least feed-in / 0.9, so discharging needs about 1.25 × feed-in); a
  fixed planning price fixes that, but also drives vehicle plans and smart cost
  limits. A planner tariff without rates falls back to the grid tariff.
- the passes run with exactly one home battery; with several the grid charge
  power and the room below the limit are shared by capacity (the passes are
  skipped, DEBUG line in the log).
- every further solve is checked (solved, complete, battery within its bounds,
  not more over the limit), otherwise the plan before stays.
  All passes together have 2 minutes, then no further solve starts.
- the plan is solved again when soc-based grid charging starts or stops, and a
  forced run arriving during a run follows right after it.

Without circuits, peak shaving, soc or one-time grid charging and snow on pv the
request is unchanged.

### Optimizer automatic mode

In the optimizer's automatic mode (evcc PR 32881) it also sets the battery mode
(level battery) and the loadpoints (level full). The
optimizer decides, the fork sets hard limits at execution
(`core/site_optimizer_gate.go`, one hook behind evcc's `requiredBatteryMode`).
Without automatic mode the gate returns evcc's decision unchanged
(`TestLmGateInertWithoutAutomatic`).

With a current result (a battery suggestion younger than `suggestionMaxAge`,
30 minutes):

- **charge** passes the same gate as the fork's own grid charging
  (`gridChargeGate`): a running peak pauses it, the circuit needs room, and the
  charge power setpoint is written (the battery type Marstek is told through it
  as with the fork's own charging, `omniWant`). A refused request becomes
  **hold**, during a peak **normal**, the battery covers it
  (`TestLmGateOptimizerCharge`, `TestLmGateOptimizerChargeRefused`).
- **hold** releases the fork's grid charging (setpoint 0, circuit reservation
  gone, `releaseGridCharge`). While the demand is above the grid power allowed
  in the running window, and for the hold-off after it (`peakNeedsBattery`, so
  a demand around the limit does not switch the mode every cycle; without meter
  values as well), the mode becomes **normal**, the battery covers the peak and
  it counts as a peak covered. With peak shaving
  the displayed setpoint is then only what covers the peak instead of the free
  value (`optimizerHolds` in `updatePeakShaving`); below the reserve the
  battery stays in normal mode as before, the setpoint covers peaks only
  (`TestLmGateOptimizerHold`, `TestLmGatePeakShavingActive`).
- **normal** and **discharge**: the fork's grid charging is released, peak
  shaving as usual.
- Soc-based and one-time grid charging do not switch the battery themselves,
  they are inputs of the optimizer (start soc as minimum, stop soc as goal,
  one-time target and time). `batteryGridChargeRequested` is false, so nothing
  is charged twice and no circuit power is reserved for charging the optimizer
  does not do (`TestLmGateNoOwnGridCharge`). The price limit is ignored by evcc
  in automatic mode and applies again after it.
- evcc's own cases stay: charging an unmodelled loadpoint holds, §14a dimming
  turns charge into hold (checked after the gate, `TestLmGateHemsDimmed`), a mode
  set through the api goes first (`TestLmGateExternalModeFirst`).

Without a result, or one older than 30 minutes (also after a restart until the
first solve), the fork's soc-based and one-time grid charging run as without
automatic mode, evcc alone would only set normal
(`TestLmGateOptimizerStale`, `TestLmGateRestartWithoutResult`).

Battery types Marstek and BYD: a charge request passes the gate and writes the
setpoint as the fork's own charging does, so Omnibattery is told to charge, the
script of the battery mode of a BYD sets the request `grid_charge`. These types are
not written a discharge power (the controller regulates itself, see 11). With
peak shaving on, a hold raises the soc threshold of the peak shaving to 100 %
(`core/site_peak_omni_hold.go`, `TestBydOptimizerHold`): the controller then only discharges for
a peak above the limit (Omnibattery also still charges from pv surplus). The value before is
kept (`peakShavingHoldSoc`, persisted) and written back when peak shaving is
released (switched off, type or entity changed, shutdown, or the next start
after a crash); while peak shaving stays on, the end of the hold writes the
reserve as every cycle does (`TestOmniHold…`). Without peak shaving a hold
acts only through the battery mode of the evcc battery: its mode script, if it
lists hold, otherwise evcc applies normal. A battery without battery control
is not controlled by the optimizer at all.

Loadpoints already go through the fork's limits: the optimizer's charging uses
`setLimit`, `fastCharging` and `minCharging`, so circuit, priorities and the
phase delay apply (`TestLmGateOptimizerChargingCircuit`); heaters and switch
sockets the optimizer never controls (`TestLmGateLoadpointsByStage`).

### Export forecast

The optimizer's planned grid export can be written to a Home Assistant entity,
for example as the solar forecast of a second evcc instance
(`core/site_lm_export_forecast.go`). Set in *Lastmanagement-Details → Erweitert*
as "Einspeise-Prognose an Home Assistant" (`POST /api/lmexportforecast/{entity}`,
`DELETE` turns it off), `sensor.<name>` with lowercase letters, digits and
`_`. Empty = off. Only in the Home Assistant add-on (supervisor, no token),
elsewhere saving the field fails.

- After each optimizer run with status optimal or feasible, once the fork's
  passes ran (`lmOptimizerResult` in place of `lmOptimizerPasses`), the grid
  export per step (`grid_export`, Wh) becomes the mean power in W (Wh × 3600 / step
  length, whole W) and is written with `POST /api/states/<entity>`: `state` is
  the power of the current step, `attributes` are `unit_of_measurement: W`,
  `device_class: power`, `friendly_name`, `updated` and `forecast`, a list of
  `{start, end, value}`. The entity is created by the write, no helper is needed.
- Steps of a full hour at 0 W are one entry over that hour (the nights); an entry
  never spans more than a full hour. Steps with export and partial hours at the
  ends of the horizon stay as they are.
  The first step, which starts at the time of the run, is listed from the quarter
  hour it is in, with the power of its own length.
- The write runs in the background (timeout 10 s) over one connection that is
  kept until a write fails or the entity changes. An unchanged list for the same
  entity is not written again, but at the latest after 10 minutes, so `updated`
  stays current for the reader. While a write runs, the newest list waits and is
  written when it ends (older ones are dropped). A list is compared with the newest one queued or written, so Z, A running, Z again
  still writes Z (`TestPublishExportForecastKeepsOrder`). Turning the entity off or changing it
  sets the old entity to `unavailable` once, only if evcc wrote to it (a never written name may be a foreign sensor), in the background (`TestSetLmExportForecastTurnsOldOff`), so a
  reading instance drops the list at once instead of after an hour; a write that runs at
  the change may still land on the old entity afterwards. A failed write is logged once per cause as a
  warning (`util.CauseLog`: the same cause again at debug level, "ok again" once
  with the first success) and tried again with the next run. The size
  of the attribute is logged at debug level; there is no limit.
- The entity is gone after a restart of Home Assistant until the next optimizer
  run (about 15 minutes at most). The reading instance keeps its data meanwhile. Exclude it from the recorder, which keeps no
  attributes above 16 KB: `recorder: exclude: entities:` with the entity.

A second evcc instance of the fork reads the entity as solar forecast: *Konfiguration
→ Vorhersage hinzufügen → Solar-Vorhersage hinzufügen → Home Assistant (Prognose-Entität)*
(`tariff/homeassistant_forecast.go`, template `homeassistant-forecast`, no yaml and
no token; in the add-on the supervisor connection is used). Entity (required),
attribute (default `forecast`) and interval (default 15 min) are set there; the data
stays valid for twice the interval.

The tariff never breaks the sum of the solar tariffs. `unavailable`, a missing or
wrong attribute, a forecast whose `updated` attribute is older than an hour (without that attribute, e.g. from another source, the
forecast counts as current) and data older than twice the interval give no rates
and no error, so the instance's own forecast goes on alone. Each cause is logged once as a
warning (`util.CauseLog`, only the read loop logs, not `Rates`), the return of the data once as info
(`TestHAForecastLogOnce`). A missing entity (404) keeps the last data until they are older than twice the interval
(`TestHAForecastGoesAway`), as after a restart of Home Assistant until the writer creates the
entity again (a deliberately deleted entity acts for up to 30 minutes with the default
interval); before the first read there are none. The tariff is also created while the entity does
not exist yet; the constructor waits up to 10 s for the first read and then
starts without rates (`TestHAForecastConstructorWait`), the data follow with the next cycle. Only a missing entity name or
instance is a configuration error. If Home Assistant itself does not answer, the
last data stays until it is outdated. Only entries from a day ago to a week ahead
are taken, a longer entry only as far as that.

- An entry longer than 15 minutes is divided into 15 minute slots of its value. evcc
  takes a solar value as the power at the start of its slot, and shapes a longer slot
  as a ramp towards the next one (`shapeSolar`), where an entry over a night would
  rise from its first slot on; an entry that stays one slot would also shift every
  slot after it in the optimizer input. `TestExportForecastThroughSolarPath` sends
  the written list (hours of zeros as one entry, a first step shorter than a quarter
  hour) through the tariff, the sum with a second solar tariff, the energy per slot
  of the optimizer request and the series of the forecast page and checks each slot:
  the value of its step, 0 in the hours of zeros, equal to the same plan written as
  single steps, with the list written in the local zone, as `Z` and with an offset
  not on a full hour.
- The slots are in the local zone like those of every other tariff: `combined` adds
  the rates of equal start as map keys, which compare the zone as well, and the entity
  holds the times in the zone of the writing instance (`Z` or an offset, which
  changes with summer time); read back none of them is the local zone. Without that,
  the second tariff was lost in the sum. `TestHAForecastZones` pins it around the
  end of summer time. The tests do not change `time.Local`.
- Several solar tariffs are added per slot by evcc (`combined`), so the second
  instance can keep its own forecast and add the export of the first. The export is
  only planned as far as the optimizer's horizon reaches (48 hours, to the end of
  that day from 6:00): after it the sum is the other tariff alone, it does not end
  with the shorter one.
- The instance that writes the entity recognises and rejects its own list: the writer
  adds the attribute `writer`, an id created once per database (`lmExportForecastID`,
  `site.exportWriterID`), and the reader (`tariff.HAForecastWriterID`, set by an `init`
  of the writer file that only reads the id) gives no rates and a warning "written by
  this instance" for that id. A missing attribute (another source, an old list) is a
  foreign entity. A copied `evcc.db` copies the id: two instances made so reject each
  other's entity. `TestExportWriterID`, `TestHAForecastOwnWriter`.

## 17. Advanced settings

*Lastmanagement-Details → Erweitert* (`POST /api/lmadvanced/{name}/{value}`,
`core/site_lm_advanced.go`). A value set there wins over the default; unset
values are not stored, so a changed default applies.

| Name | Setting | Default | Range |
| --- | --- | --- | --- |
| `holdOff` | wait after battery grid charging was stopped | 5 min | 1-60 |
| `timeout` | expiry of unserved demand | 10 min | 1-60 |
| `phases` | battery phases for current accounting, set under *Batterie → Stromkreis* (same key) | not set, accounting uses 3; required with a current limit, see [2](#2-battery-in-load-management) | 1-3 |
| `peakFreeze` | minute from which the peak budget no longer grows | 12 | 1-14 |
| `gridChargeWindow` | hours to reach the stop soc in the plan; it only moves the stop soc forward without peak shaving and only if the fork's charge time is longer than the window, otherwise it has no effect (no harm done) | 3 | 1-24 |
| `homeForecast` | home forecast: evcc, per weekday, manual. | 0 | 0-2 |
| `exportForecastEntity` | text, not a number: entity for the export forecast, see [16](#export-forecast) | empty = off | `sensor.<name>` |

Also there: evcc's `profilePercentile` ([13](#13-home-consumption-forecast)).

The dialog shows the settings in four closed groups, so it stays short on a
phone: *Lastmanagement* (`timeout`), *Peak Shaving*
(`peakFreeze`), *Batterie-Netzladen*
(`holdOff`, `gridChargeWindow`) and *Optimizer* (`homeForecast`, load
profile, `profilePercentile`, `exportForecastEntity`). A rejected value opens its group.

## 18. Log file

evcc keeps its log in a ring buffer of 10,000 lines for the log page, which at
debug is an hour or two. *Log page → Log-Datei* (off by default, nothing is
written and no folder created until it is switched on) writes the same stream
(all areas and levels, already redacted) to `evcc-YYYY-MM-DD.log` in the local
date. The level (error to trace, default debug) is the file's own and
independent of the console level, so the console or the add-on log can stay on
info while the file gets debug.

- the folder is fixed, shown in the dialog only: `/config/logs` where `/config`
  is a folder (the add-on, readable through its Samba share under
  `addon_configs`), else `logs` next to the database file
- switching on writes the log buffer into the file first (so the lines from
  before the settings were loaded are in), then the new lines follow, both under
  the buffer's lock: no gap, no line twice. Switching on again or changing a
  setting writes only the lines the file does not have yet. Each file and each
  switching on starts with `[logfil] INFO <time> evcc <version>, level <level>`
- the first line of a new day switches the file, the day before is compressed in
  the background (`.log.gz`, streaming) and the original deleted; files left
  unpacked by a stop are packed the same way
- the retention (1-90 days, default 14) counts today: older files are deleted
  when switching on and at each new day. Over 1 GB for all files together the
  oldest are deleted with a warning, also while today's file grows; today's file
  is never deleted, if it alone reaches 1 GB it pauses with a note until the next day
- written buffered (64 KB) and flushed every 2 s, at once for warnings and errors,
  when switching off and at the end of `runRoot`: a power cut or a kill loses at
  most 2 s of info and debug lines
- a folder that cannot be created or a full disk switches the file off for this
  run: logged once as an error (console and log page) and shown in the dialog. The
  setting stays on, the next start tries again. A failing file never stops
  the control loop
- the dialog lists the files of the folder (also with the log file switched off,
  as long as there is a folder): date (the file being written marked "heute", from the server), size and a download link,
  newest first, 7 rows and "Alle anzeigen" for more. The list is part of the GET
  answer (`list`) and loads with the dialog and after saving. No delete: the
  retention and the 1 GB limit clean up
- the download streams the file as it lies: today's as `text/plain` after a
  flush of the buffer, limited to the size at opening so a growing file ends
  cleanly; the days before as `application/gzip` (`.log.gz`), not unpacked. Only
  names of the file pattern, no path part, and only a regular file in the folder
  (no symlink), everything else is a 404. Like the other log file routes it needs
  a login (`customConfigRoutes`). Without any Content-Encoding, also for a client that
  accepts gzip (Firefox does not unpack a transport layer around a `.gz`, the file
  would be packed twice): the hook `api.Use(noCompressLogFiles)` in
  `RegisterSiteHandlers` removes the request's Accept-Encoding for these paths
  before evcc's compression, Content-Length is the file's size

```
GET  /api/logfile   {enabled, level, days, dir, files, size, list: [{name, day, size, gz, current}], error}
POST /api/logfile   json body {enabled, level, days}, answers like GET
GET  /api/logfile/files/{name}   download of evcc-YYYY-MM-DD.log or .log.gz
```

The output sits between the loggers and the buffer (`logstash.Output`, hook in
`util/log.go`), the buffer and the log page stay as they are. evcc PR 32018 (open)
changes the logger underneath `util/log.go`; then the hook has to be set again and
checked whether evcc brings a file output itself. See `util/logstash/file_custom.go`,
`util/logstash/file_list_custom.go` (list and download), `core/site_logfile.go`.

## 19. Snow on PV

Snow on the modules cuts the yield to almost nothing while the solar forecast
still shows the full yield, so the optimizer plans grid charging, reserve and
peaks around pv that does not come. Snow on pv tells it: while it is on, the solar series of every optimizer
request is 0 (`core/site_snow.go`, `applySnowCover` from
`applyLmOptimizerInputs`, after evcc has built the series, so it also overrides
the adjusted forecast and the blend of the first slots). Switching runs the
optimizer again at once, as evcc's *adjust forecast* switch does. The forecast
display, the regulation and evcc's planner stay as they are. Since 2026-12-06 the detection is on by default and the choice under the chart is gone:
the forecast page only shows a note under the solar chart while snow is on
(`SnowCoverSwitch.vue`, one line without a choice; evcc's *adjust* switch stays in the card
header as in evcc). Setting snow by hand and switching the detection are in
*Konfiguration → System → Debug → Schnee auf PV* (`DebugSnow.vue`, section [21](#21-debug)).

It turns itself off: after each completed quarter hour the measured pv energy
is compared with the forecast energy of that quarter hour (the collector values
evcc's blend of the first slots uses, the forecast unscaled). A quarter hour
with a forecast under 100 Wh says nothing (night, dawn, overcast) and neither
counts nor resets. From 70 % of the forecast it counts as free, otherwise the
count is reset. After 4 free quarter hours in a row the switch goes off, is
saved and the optimizer runs again; INFO log `pv snow cover off: production back
to 70 % of the forecast for 1 h`. The count is in memory only, after a restart it
begins at 0 (turning off is delayed by one hour at most). The thresholds are
fixed. Fog, bad weather, an inverter outage and curtailment are not handled: if
the system is curtailed under snow with a full battery, the switch stays on
longer, it can be switched off by hand any time.

**Forecast in the energy view:** while the switch is on, the forecast energy
stored for the running quarter hour is 0 (`snowSolarForecast`, hook in
`solarDetails` of `core/site_tariffs.go`). The last value of a quarter hour
counts: switched on or off within it, the whole quarter hour follows the new
state. The energy view (forecast tile and
line, deviation) then shows 0 for that time, and evcc's adjustment of the
forecast to the real yield does not count snow days as a very bad forecast.
Switch off: unchanged. Past days are not recalculated, the times of the switch
are not stored. The turning off above rates with the real forecast: the fork
keeps the real value of the running and the completed quarter hour in memory
(`snowForecastSlot`); after a restart the first completed quarter hour is not
rated.

```
POST /api/snowcover/{true|false}
```

State `snowCover`. See `core/site_snow.go`,
`assets/js/components/Forecast/SnowCoverSwitch.vue`.

**Detect snow automatically** (on by default, switch in *Debug → Schnee auf PV*,
setting `snowAutoOff` is stored only when it is off; the former `snowAuto` is gone
without a replacement, `core/site_snow_auto.go`): the first snow day is not caught by the
measurement, the plan for it still runs with the full forecast. With the detection
on, the weather is fetched from Open-Meteo every 30 minutes (own request,
`minutely_15=snowfall,temperature_2m` and the sunrises, past day plus two forecast
days) for the location of the first Open-Meteo solar forecast set up in the ui
(template `open-meteo`, `lat`/`lon` read from the stored tariff configuration;
the template stays as it is, solar forecasts from a yaml file are not looked at).
Without such a forecast the debug dialog says so (`snowAutoAvailable`) and nothing
is fetched (no detection by weather and no second way below).

- Snow counts when the quarter-hour values at an air temperature of +1 °C or
  below add up to 1 cm or more within 24 hours (the most snowy 24 hours of the
  window). The window is the last 24 hours up to the next sunrise: snow falling
  tonight turns the switch on right away (the plan for tomorrow runs without
  solar yield; at night there is none anyway), snow of tomorrow afternoon is
  looked at again after the sunrise. Without a sunrise in the data it is the next
  24 hours. The ground snow depth is not looked at, it says little about the roof.
- The switch goes on at once, from now on, marked as automatic (`snowCoverAuto`)
  and logged at INFO with the reason (`pv snow cover on: weather, ...`). Turning off stays with the
  measurement above or by hand; thawing is not predicted, in Tirol one warm day or
  several are needed depending on the amount. The first free day is therefore
  planned pessimistically until 1 h at 70 % is measured. While counted snow is
  still to come (e.g. tonight's snow found on a sunny afternoon), the measurement
  does not turn the switch off: free modules now say nothing about tomorrow.
- Snow that was counted (`snowSeen`, the end of the last snowy quarter hour,
  saved) does not count again: not after the measurement turned the switch off,
  not after the user did by hand. Only snow after it can turn the switch on
  again. It is also remembered while the switch is already on (by hand or
  automatic). When the setting is turned on while snow lies, that snow turns the
  switch on once.
- A failed request leaves the switch as it is: WARN once per series of failures
  (`snow detection: weather data not available`), the next attempts after 30
  minutes are logged at DEBUG, INFO when the data is back. The fetch runs in the
  background, the control cycle does not wait for it.
- Turning the detection on or off fetches at the next cycle at once. Turning it on
  (from off) takes a switch set by hand off: from then on the detection decides; a
  switch it turned on stays. With the detection on (the default) *Schnee liegt* in the
  debug dialog acts once: the measurement turns it off as usual, snow already counted
  does not count again.
- **Second way on, the measurement** (since 2026-12-06): snowfall the weather data
  holds for the location (more than 0 cm in a past quarter hour at +1 °C or below,
  also under the 1 cm of the weather way) *arms* it (`snowFall`, end of that
  quarter hour, saved). Armed and with the switch off, 4 completed quarter hours in a row
  with a forecast of at least 100 Wh and a yield under 20 % of it, at an air
  temperature of +3 °C or below (the last quarter hour of the weather data, not older
  than 2 h), turn the switch on (marked automatic, INFO `pv snow cover on: production under 20 % ...`).
  There is no time limit and no condition on snow on the ground (the roof can still be frozen).
  The roof counts as reported free (`snowFree`, saved) when 4 quarter hours in a row
  reach 70 % of the forecast (counted also with the switch off) or by *Kein Schnee*
  by hand; it is armed again only by snowfall after that. Hence fog after snowfall can switch it on while
  the roof was never free since; 1 h at 70 % switches it off again. Quarter hours that may be
  curtailed do not count for this way (`snowCurtailed`): battery at 95 % or more or its soc not read
  yet (zero export), or a HEMS curtailment. An inverter outage does turn it on (planning without pv
  is right then). All thresholds are fixed.
- Every switching is logged at INFO with its reason: weather, measurement, free, by hand.

```
POST /api/snowauto/{true|false}
```

State `snowAutoOff` (setting, set when off), `snowCoverAuto`, `snowAutoAvailable`. Saved:
`snowAutoOff`, `snowCoverAuto`, `snowSeen`, `snowFall`, `snowFree` (the last four are state, not
settings, for the exchange with the test version). The buttons of the debug dialog use
`POST /api/snowcover/{true|false}` (*Kein Schnee* also says the roof is free). See `core/site_snow_auto.go`.

---

## 20. Split grid tariff

The grid price is entered in parts: *Configuration → Tariffs → Grid price →
Fixed price (split)* (`fixed-netz`) is offered next to *Fixed price* and
preselected for a new grid tariff (*Fixed price* stays, evcc's e2e tests use it).
Existing tariffs keep the template they were saved with. Not offered for
feed-in, planner or the other tariff types.

- fields: energy price, grid fee (default 0), levies (default 0), sales tax in
  percent (optional), zones for the grid fee
- empty or 0 tax: the amounts are gross, final price = sum; with a value (20) the
  amounts are net, final price = (energy price + grid fee + levies) × (1 + tax)
- a zone changes only the grid fee: *Grid fee* sets a new value, *Minus percent*
  takes the grid fee × (1 − p/100); months, days and time as in evcc's zones. A
  later matching zone wins, as in evcc
- no new calculation: the template renders evcc's `fixed` tariff (`price` = energy
  price, `charges` = grid fee + levies, `chargesZones` per zone, `tax` = percent / 100).
  A percent zone follows a changed grid fee without being entered again; without
  zones the tariff stays static

See `templates/definition/tariff/fixed-netz.yaml`, `GridFeeZonesField.vue`,
`utils/lmGridTariff.ts`; tests `tariff/fixed_netz_test.go`, `TestGridFeeZonesHook`,
`TestGridFeeTemplateChoice`.

---

## 21. Debug

*Konfiguration → System → Debug* (`DebugModal.vue`, button next to *Sichern & Wiederherstellen*)
holds corrections for faulty readings and tests. Each function asks before it runs
("Wirklich ausführen?"). The site routes need a login like the configuration routes, the
feed-in routes the admin password like evcc's own deletion routes (`api/db`).

- **Reset the month's peak** (`POST /api/peakreset`, `ResetMonthPeak` in `core/site_peak_reset.go`):
  the quarter hours of the running month up to now no longer count. evcc's grid peak limit
  (the days of the month's peak, `gridPeakEnergy` through the hook in `site_gridpeak.go`)
  and the battery's limit fall back, so the limits are the one set in *Externe Begrenzung →
  Netzbezugsspitze* again. The battery's limit takes the highest quarter hour since the reset: the higher of the
  highest completed one of the metrics (with a collector, see One month's peak) and the
  own measurement (`resetPeak`, raised when a window completes, stored as `peakResetPeak`). The
  peak statistics and the peak tariff card keep the real peak of the month. The handler only sets the time; the
  next cycle of the site loop works the limits out (no call at the collector from the handler).
  The measurements stay as stored (energy history, forecasts, battery identification see
  nothing); the settings `peakResetAt` and `peakResetPeak` are restored at the start, without
  effect in the next month. The query is
  evcc's `dailyPeakEnergy` with a start (`since`, hook in `core/metrics/stats.go`),
  `DailyPeakEnergySince` in `core/metrics/peak_reset_custom.go`. The grid operator still
  bills the real peak. Tests `TestResetMonthPeak*`, `TestDailyPeakEnergySince`.
- **Delete feed-in** (`GET`/`DELETE /api/db/metrics/feedin?from&to`, `core/metrics/feedin_clear_custom.go`):
  the dialog takes a first and a last day (local time, last day at most yesterday; the client sends
  `[first 00:00, last + 1 day 00:00)`), asks for the admin password and shows what is removed (a missing login is told before anything is sent, a 200 always ends in "Erledigt"; `utils/debugFeedIn.ts`)
  ("Einspeisung 23,4 kWh, Erlös 1,87 €", the numbers of the energy view, nothing changes), then
  sets `return_energy` of the grid meter's slots to 0, through evcc's `writeDays`, which drops the
  rolled up days (`meters_daily`, `meters_flows_daily`, since evcc 0.320) of the range. The revenue,
  the EEG split and the energy flow are worked out from it, so they follow; draw, home consumption
  and the prices stay. The
  EEG counter, a share of the feed-in, is set to 0 with it. Cannot be undone, download a backup
  first. Tests `TestClearFeedIn`, `TestFeedInRoutes`, `TestFeedInToolsDropRollup` (also for the
  recalculation, which writes through `writeDays` as well).
- **Recalculate feed-in** (`GET`/`POST /api/db/metrics/feedinrecalc?from&to`, `core/metrics/feedin_recalc_custom.go`):
  for a feed-in stored wrong (e.g. the export sensor of the grid meter held the import sensor). Same
  range, password and preview as "Delete feed-in" (the section shares the date fields), the preview
  shows "Einspeisung alt → neu, Erlös alt → neu" and changes nothing (pure calculation, the write is
  one transaction). Per stored grid slot the feed-in becomes
  `max(0, min(PV + battery discharge, PV + battery discharge + import - home - battery charge - loadpoints))`,
  capped by production and discharge so the metering difference at night is no feed-in (battery:
  `energy` is the charge, `return_energy` the discharge; loadpoints: sum of the group, home
  excludes them); remainders below 1e-9 are 0, with several grid meters in a slot the first takes
  the value, the others 0. A slot without a home consumption row has no balance and stays as
  stored, only capped at its production plus discharge when it has a PV row (a counter jump after a
  sensor change, first grid row first), the preview counts these slots. Only `return_energy` of the grid changes, no slot is created; the EEG
  counter stays (unlike the deletion), the revenue, EEG split and flow follow. Cannot be undone,
  download a backup first. Tests `TestRecalcFeedIn`, `TestRecalcFeedInWithoutHome`, `TestRecalcFeedInWithoutHomeCapped`, `TestBalanceFeedIn`, `TestRecalcFeedInNotToday`, `TestFeedInRecalcRoutes`.
- **Fill gaps** (`GET`/`POST /api/db/metrics/gapfill?from&to`): the gaps a restart left, spread from the catch-up slot, see [24](#24-statistics-gaps).
- **Clear event list** (`DELETE /api/lmevents`): empties the event log of the peak shaving dialog
  and what is stored (`TestClearLmEvents`).
- **Lift shed locks** (`POST /api/lmguardrelease`, count: `GET /api/lmguardcount`, off without a
  lock): see [5](#5-shed-guard).
- **Snow on PV** (`DebugSnow.vue`, no confirmation, no password like the switch of the gap fill): shows the state (*Kein Schnee* / *Schnee liegt* automatically detected or by hand),
  the buttons *Schnee liegt* and *Kein Schnee* (act once, `POST /api/snowcover/{true|false}`, the detection goes on, snow already counted does not count again)
  and the switch *Automatische Erkennung* (default on, `POST /api/snowauto/{true|false}`), see [19](#19-snow-on-pv).

Two of evcc's warnings are left out where they do not apply (hooks in `core/loadpoint.go`, see
the table below): "charger logic error: current mismatch" for a heater in stages, which reports a
current of its own on purpose, and "poll mode may deplete your battery" unless a vehicle that is not
from Home Assistant is configured (`core/loadpoint_pollwarn.go`, once at the start of the loadpoint). The check runs once, at the start of the loadpoint, on purpose: a vehicle added later is not checked again (evcc warns once at the start as well).


UI steps: `testtools/steps_debug.mjs` (scenario `debug`).

## 22. Test version: data of evcc custom

The add-on *evcc custom development* (own database, runs instead of evcc custom: both take port 7070 in
the host network) takes over the data of evcc custom and hands back what it recorded since, so the real
statistics have no gap. Everything is in `core/devtransfer/`, with no hook in an evcc file and no new code
in evcc custom. It is off without the environment variable `EVCC_DEVTRANSFER` of the test version's add-on
(a glob of the real database, e.g. `/addon_configs/*_evcc_custom/evcc.db`, it has to hit exactly one file
that is not the own one, else the log says why; `role.go`). The test version reads and writes that file
directly. It shows in *Konfiguration → System → Debug* (`DebugDevTransfer.vue`, `utils/debugDevTransfer.ts`,
texts `config.lmdebug.devTransfer.*`): password, preview, confirm like the other sections. evcc custom shows only
the line of the last give back.

- **Take over** (`POST /api/db/devtransfer/takeover`, `takeover.go`): the local backup, then the real file is
  copied through sqlite's backup function (so what only a crash left in the write-ahead log is in it), the
  copy gets what the test version recorded from `since` on (the same `merge` as the give back, the other
  way round), `db.Restore`, and `<db>.since` (Unix nanoseconds) is written before the restore and put back if it fails; a failing step after the restore (`ErrRestored`) still restarts. `since` is the newest time of the real file: the end
  of the last quarter hour in `meters` or `created` of the last session (not the time of the click). Later the
  test version has taken over, the more of its own recording is kept. Nothing happens at the start. The
  restart is `POST http://supervisor/addons/self/restart` with `SUPERVISOR_TOKEN` if set (add-on with
  `hassio_api: true`), else, or if refused, the process ends like after restoring a backup (the watchdog or the user
  starts it); `RestartWay` tells which, the preview says it. Tests `TestTakeover`, `TestTakeoverCopiesLog`,
  `TestSinceIsNewest`, `TestRestartSupervisor`.
- **Give back** (`GET`/`POST /api/db/devtransfer/giveback?items=`, `giveback.go`, `merge.go`): the selection is
  sessions, energy statistics, peak values (on) and devices, settings (off). The preview (`Summary`) is the same merge, rolled
  back, so it shows what the give back then does; the real file gets first the backup `evcc.db.bak-dev` beside it, then one transaction with its
  own connection (`ATTACH` of the own database read only, so it is not locked, 5 s busy timeout, a locked real file is 409 and nothing changes):
  sessions after `since` that have no counterpart (same loadpoint and `created`, without `id`); entities and the
  slots (`meters`, mapped over group and name; counted as quarter hours), `tariffs` and `tariffs_eeg` from the quarter hour `since` lies in where the slot is
  missing, an existing one is never overwritten (in `tariffs_eeg` an empty price or import column of an existing row is filled); the rolled up days from the local midnight before `since` on are dropped
  (`dropRollup`, a database without the tables is left as it is; `TestGiveBackDropsRollup`, `TestRollupTableNames`) (the last readings of an existing entity follow only if the
  test version recorded later than the real file, evcc custom carries on from them); peak: per month from the month of `since` the entry with the higher `peak`; devices:
  `configs` replaced; settings: `settings` replaced except `stateKeys` (`keys.go`: statistics and state of
  the fork keys, `TestForkKeysClassified` makes every key of `core/keys/site_custom.go` a setting or a state; the per vehicle keys of absences and trips (`lm.trips.`, `lm.tripsource.`, `lm.consumption.`, `lm.range.` plus the name) are settings and replaced with the rest);
  the key `devTransferApplied` (`{at, items}`) is written in the same transaction. An error rolls back. Only
  devices or only settings: the preview warns, references between them may be missing. Tests `TestGiveBack*`,
  `TestSummary`.
- **Routes** (`server/http_custom_devtransfer.go`): the actions below `api/db` (admin password), 409 without
  variable, file or take over; `GET /api/devtransfer` (state, last give back; login like the other configuration routes, in `customSiteRoutes`)
  answers on evcc custom too, with the last give back only. Tests `TestDevTransferRoutesOff`, `TestDevTransferRoutes`.

UI steps: `testtools/steps_devtransfer.mjs` (two evcc one after the other in WSL, "live" without and "dev" with the variable).

## 23. Charge planner power

evcc's charge planner ("until 07:00 to 80 %") divides the missing energy by the
loadpoint's maximum power: wall box, phases, vehicle and the static limit of its
own circuit. What the main circuit leaves is not in it, so a plan with a peak
limit of 7 kW still counted with 11 kW, started too late and ended after the
time. The plan power is the lowest of
- the usual maximum power,
- every power and current limit of the loadpoint's circuit and its parents below
  the main circuit, no deduction (a current on the phases the loadpoint charges
  on, as `circuitPower`),
- the room of the main circuit: the lower of the peak limit (`site.peak().limit`,
  the one peak shaving holds, shown as `peakShavingLimit`, not evcc's
  `gridPeakTarget`, which drops to 0 while another loadpoint charges in fast
  mode, a plan would jump with every mode change) and the main circuit's own
  limit (a current on the loadpoint's phases), less the expected home draw.

The home draw is the mean of the home forecast of the last optimizer request
(`TimeSeries.Gt` over `Dt`: home profile, heating demand, load of vehicles the
optimizer cannot model; not the vehicles it plans) over the next 12 hours, for
every plan time alike, so the preview of a new time shows what the saved plan
will count. The request counts for two
hours; without one, or without an optimizer, there is no deduction and the plan
power is the limit. The home battery is not counted: it stays for peaks, and
while a plan charges evcc holds it. It never goes below the minimum power
(`EffectiveMinPower`): load management regulates anyway. If the time does not
suffice with the plan power the limit stays: the plan charges at once and evcc's
warning "plan overrun" shows; "fast" is the way for urgent cases. Without a
limit and without circuits the plan power is the maximum power, nothing changes;
the same where the room is above the wall box (20 A at the main circuit are
13.8 kW).

`Loadpoint.GetPlanRequiredDuration` takes the plan power (one hook, before its
lock), so the planner, the plan preview, the optimizer's fixed load, the
deadline check count alike. The late charging window evcc 0.320 adds to the
home draw at the loadpoint power is capped to its circuits (`lmPrecondition` in
`core/site_optimizer_lm.go`) and left out of the planner home draw. `EffectiveMaxPower` stays
as it is: control, the optimizer's `CMax` and the site read it too. evcc's
planner knows one power, not one per slot: a night low and a day high home draw
is a mean over the window. Known gaps: evcc's choice of the next plan of a
vehicle (`nextActivePlan`, under the loadpoint's lock) still counts with the
maximum power, it only orders plans; several loadpoints under one limit each get
the whole room.

Files: `core/site_planpower.go` (cache of the site per cycle: peak limit, main
circuit, home forecast; `updatePlanPower` in `updateCustom`,
`setPlanHomeForecast` in `applyLmOptimizerInputs`, `planRoom`),
`core/loadpoint_planpower.go` (`PlanPower`). Only the cache's own mutex is taken,
never the site's lock from the loadpoint. Tests `TestPlanRoom*`, `TestPlanPower`,
`TestGetPlanRequiredDurationPlanPower` (hook), `TestPlanOverrunKeepsTheLimit`,
`TestPlanPowerParallel`.

Plan preview (*Ladeplan*, `ChargingPlans/Preview.vue`): "6 h 8 min @ 6.5 kW" and, only
when limited, behind it "(Peak-Grenze)" / "(Lastmanagement)" (en "(peak limit)" /
"(load management)", with an explanation as title, texts `planPower.*`,
`PlanPowerHint.vue`). The routes `GET /api/loadpoints/<id>/plan` and
`…/plan/static/preview/<type>/<value>/<time>` return `power` with the plan power
and `powerReason` (`peak`, `circuit`; missing if nothing limits, and on the
optimizer's own plan), `server/http_loadpoint_planpower.go`. No setting.
UI steps: `testtools/steps_planpower.mjs`.

## 24. Statistics gaps

After a restart or an outage the statistics lack quarter hours. evcc fills one missing
slot between two measured ones (mean, `core/metrics/fill.go`). For longer gaps it writes the
energy of the whole downtime of a counter with an energy meter into the first slot after it
(`recovered`, the catch-up slot) and leaves the slots before it empty: the energy view shows
a hole and then one big bar. The fork spreads that energy over the missing slots
(`core/metrics/gap_fill_custom.go`):

1. **Gap** of a counter: one or more missing slots directly before a catch-up slot, at most
   7 days, with an existing slot before it. Temperature, forecast and the home group are not
   touched; a counter without an energy meter has no catch-up slot, its gap stays.
2. **Spread** per counter, draw and feed-in each on their own: the weight of a slot is the
   energy of the same counter 24 h earlier (measured or interpolated slots only; a slot missing
   there or holding catch-up energy takes the same slot of an earlier day, up to 7 days back,
   else 0; a gap longer than a day repeats the last day before it). Without any shape a counter
   is spread evenly, except production (PV) and the grid, whose production and feed-in never
   come at night: without a day to take the shape from, the whole gap of such a counter (draw
   and feed-in) is left out and its energy stays in the catch-up slot (a shape of only 0 keeps
   all of it there too); the home of that gap, catch-up slot included, is left out as well.
   The day before is 24 h back in fixed time, after a clock change one hour off. The catch-up slot
   takes the remainder, so the sum stays exactly its energy. Not spread and not shown: the
   peak counter, the EEG counters, forecast, temperature, home.
3. **Home** (no meter reading, so no catch-up slot): for every slot of the gap with draw and
   production but without a home slot, and only where every counter that had values in the two
   days before the gap (grid, PV, battery, loadpoints) has one in that slot,
   `max(0, PV + draw + battery out - feed-in - battery in - loadpoints)`. The catch-up slot's
   own home slot is missing after a restart too and is worked out the same way. The preview
   lists one gap per catch-up slot, from the earliest start of its counters.
4. **Marked** `recovered` like the catch-up slot: the slots show in the energy view, but not
   in the load profile, the battery identification and the monthly peak (these read
   `recovered` = 0 only, `TestGapFillNotInProfileAndPeak`). Only slots that are still
   missing are written (`INSERT OR IGNORE`), the catch-up slot only while it is one, so a
   second run changes nothing; a gap slot written between preview and write rolls the whole
   write back (`ErrGapChanged`). The write is one transaction through evcc's `writeDays`, which
   drops the rolled up days of the range.

- **After a restart** (`core/site_gapfill.go`, `updateGapFill` in `updateCustom`): once, in
  the first cycle after the first full slot of the start in which every collector has written
  its first slot (`Collector.Recovering`, checked every cycle), at the latest two slots after
  the start (then logged once at info that a counter's gap stays); the range is
  `[start - 7 days, start + 30 min)`. A failing fill is tried again in the next slot (logged at
  info), three times at most, then logged once as warning (with the hint to the Debug section); it never disturbs the cycle. evcc's collector is not touched. The setting
  `gapFillAuto` (default on) switches it (`POST /api/gapfillauto/{true|false}`, login, state
  `gapFillAuto`, in `settingKeys` of the test version exchange).
- **By hand for the past** (*Konfiguration → System → Debug → Lücken berechnen*,
  `GET`/`POST /api/db/metrics/gapfill?from&to`, admin password like the feed-in routes): a range
  of at most 366 days (today included, unlike the feed-in functions). `GET` lists each gap with
  its start, length (`slots`) and the energy spread per group (`groups`) and changes nothing,
  `POST` writes and answers the number of written slots. A range that cannot be taken is a 400.
  The section shares the date fields, password and two steps of the feed-in functions (*Prüfen*
  shows each gap with its start, length and the energy per group, handy at 360 px; *Berechnen*
  writes; without a gap the section says so and offers nothing to write). Download a backup
  first. The switch *Nach Neustart automatisch* under the description sets `gapFillAuto`.

Tests: `TestGapFillSpreadByDayBefore`, `TestGapFillEven`, `TestGapFillDayBeforeRecovered`,
`TestGapFillLongGapRepeatsDay`, `TestGapFillLimits` (7 days, no slot before, interpolated,
single slot, temperature/forecast/home), `TestGapFillHome`, `TestGapFillHomeFloor`,
`TestGapFillApply` (preview changes nothing, rollup dropped, second run changes nothing),
`TestGapFillRange`, `TestGapFillNotInProfileAndPeak`, `TestGapFillRoutes`;
`TestGapFillAfterRestart`, `TestGapFillWaitsAtMostTwoSlots`, `TestGapFillSwitchOff`,
`TestGapFillRestore`, `TestGapFillRetries`, `TestGapFillGivesUp`; `TestGapFillNoShapeNoNight`, `TestGapFillMissingReferenceSlot`, `TestGapFillHomeNeedsAllCounters`, `TestGapFillPreviewInternalCounters`, `TestGapFillSummaryHomePerGap`; ui: `utils/debugGapFill.test.ts`, `debugFeedIn.test.ts`, steps
`testtools/steps_luecken.mjs` (scenario `luecken`, a gap in the seed data).

## 25. Absences and trips

Per vehicle: when it is away (once or on weekdays), optionally how far it goes.
The distance becomes battery percent and a goal at the departure, so the car
leaves with enough charge to come back with a reserve, and the cheap hours before
the trip are used (the planner alone sees the goal as reached and does not charge
at noon). Without entries nothing changes: plans, planner and optimizer are as in
evcc. The names of the entries follow evcc PR 33758 (absence scheduling); the
distance is the fork's addition.

An entry has an occasion (work, shopping, leisure, trip, other), a departure and
a return in steps of 15 minutes, on, off, and optionally a distance, a reserve on
arrival and the switch *round trip* (on by default: the distance counts twice).
A repeating entry has weekdays and times in its time zone (the return is the next
time after the departure, after midnight if it is not later); a single entry has
a date and time for both and may last days. A single entry that has returned is
dropped at the next save and at the start. *Skip next time* skips only the next
departure of a repeating entry (`skipDate`, the day of that departure), the
entry runs again after it. Entries are stored per vehicle as json
(`lm.trips.<vehicle>`), not in evcc's vehicle settings.

**Where km become percent**, chosen per vehicle (`lm.tripsource.<vehicle>`), no
automatic switch between them:

| Source | Value | Needs |
| --- | --- | --- |
| charging sessions (default) | median of km per percent of the last 30 days: between two sessions the odometer difference over the soc left at the end of one less the soc at the start of the next; a drive outside 1 to 15 km per percent (charged on the way) does not count | at least 3 drives |
| range | the range the vehicle reports over its soc, kept (`lm.range.<vehicle>`) for the time it is away | the vehicle reports a range |
| fixed | capacity over the consumption in kWh per 100 km (`lm.consumption.<vehicle>`) | capacity and consumption set |

Without a value for the chosen source a distance has no percent: no goal, the
dialog says so and takes percent directly (`percent` of the entry, used without km).

**Plans** (`core/loadpoint_trip.go`, the hook in `vehiclePlans` feeds them into
everything that reads plans: planner, `nextActivePlan`, plan goals of the
optimizer, preview). An entry with km or percent adds a plan at its departure:
reserve (the entry's, else the vehicle's minimum soc, else 20 %) plus the percent
of the trip, at most 100 %. 60 km at 3 km per percent with a reserve of 20 % leave
with 40 %. A vehicle already above it is not charged. The plan has the id 100 plus
the number of the entry, evcc's ids stay (1 single, 2 and up repeating). A plan of
evcc inside an absence that has not begun moves to the departure (plan 80 % at
07:00, absence from 06:30: 80 % at 06:30). An absence that has begun does nothing:
a car still plugged in after the departure is plugged in, the normal plans apply and
evcc counts from the real soc; a plan that is already charging goes on to its goal
as any plan does after its time.

**Routes** (open like the vehicle plans): `GET` and `POST /api/vehicles/{name}/trips`
(the whole list; a new entry has id 0), `POST` and `DELETE
/api/vehicles/{name}/trips/{id}/skip`, `POST /api/vehicles/{name}/tripsource`
(`{"source","consumption"}`). Home Assistant can set entries from a calendar this way.

**Optimizer** (`core/site_optimizer_trips.go`): the optimizer has no field for a vehicle that is away
or for the energy a trip uses, it assumes it could charge during the absence. The goals of the
entries reach it through the plan goals (hook above). So that a plan after the return is not seen
as reached with energy the trip will use, every goal at or after the return of an entry is raised
by that trip's energy: 12:00 at 50 %, a trip from 14:00 to 18:00 takes 20 %, the plan wants 45 %
at 07:00, so the optimizer gets 65 % at 07:00 (and 40 % at the departure, which is not raised) and
may charge in the cheap hours before the trip, which the planner alone would not (evcc issue 32970).
It may still plan charging inside the absence for a later plan; then the car is charged after the
return, as without the entries. The optimizer page (*Optimize*, `SocChart`) shows the real goals,
the entries of a connected vehicle and by how much the goals after a return were raised
(`batteryDetail.Trips`, `lm.TripsDetail`); a vehicle that is not connected is not in the optimizer run.

**UI**: one component (`ChargingPlans/TripsSettings.vue`, entries in `TripEntry.vue`) in two places,
under the strategy in the charging plan window and in the vehicle's dialog (Settings, Vehicles; saved
vehicles only, the name is `db:<id>`). It lists the entries, the switch "Round trip" (default on), the link
"Skip next time" and the source of the km conversion; the preview of the plan (`Preview.vue`,
`TariffChart.vue`, `Tariff/TariffAbsences.vue`) shows the absence as a bracket over the bars with
"away 07:30 – 17:30" and the bars of the absence red (`var(--bs-danger)`), the charging slots stay
green. A plan of an entry is called "Trip" instead of "#101". On the optimizer page `SocChart` shades the
absence, calls the goal "Trip goal" with distance, percent and reserve in its tooltip, and
`BatteryConfigurationTable` shows by how much the goals were raised (`Optimize/TripRaisedHint.vue`).
The extra setting `lm.range.<vehicle>` holds the range the vehicle last reported, for the source "range".

Own files: `core/lm/trip.go`, `core/site_trips.go`, `core/loadpoint_trip.go`, `core/site_optimizer_trips.go`,
`assets/js/utils/lmTrips.ts`, `lmTripsChart.ts`, the components named above.
Tests: `assets/js/utils/lmTrips.test.ts`, `lmTripsChart.test.ts` (quarter grid, units, brackets, goal at the departure),
steps `testtools/steps_trips.mjs` (entry in both places, %-display, phone, dark),  `core/lm/trip_test.go` (repeating, time zones and summer time, several days,
expired, skip, merging, percent, learned consumption with outliers and too few
drives), `core/loadpoint_trip_test.go` (goal at the departure, round trip, reserve,
cap, range and learned source, a plan in an absence, an absence that has begun, no
entries = the plans as before, `TestTripPlanIsRepeatingForEvcc`), `core/site_optimizer_trips_test.go` (the goal after the
return is raised, the one at the departure and before the return are not, nothing without entries),
scenario `TestLmOptimizerScenarios/trip` (only with the optimizer: without the raise nothing is charged,
with it 14 kWh before the departure), `core/site_trips_test.go`
(routes' methods, numbering, refused entries, restart), `TestCustomRoutesMatch`.

---

## Rules

Every fork feature follows these, so taking in a new evcc version stays cheap:

1. **Inputs, not overrides.** Feed settings into evcc's mechanisms (circuit
   checks, optimizer request, planner, regular setters) instead of overwriting
   its decisions. The one override, `updateBatteryModePeakAware`, keeps the
   battery in normal mode below the peak reserve and leaves the exit from the external
   battery control untouched (`clearExternalBatteryTimer`, `TestPeakReserveClearsExternalTimer`).
2. **evcc first.** Check whether evcc has the capability or an open PR. When
   evcc ships an equivalent, switch to it and remove ours; where the result
   differs, decide explicitly.
3. **Own files, few hooks.** Logic lives in own files; evcc's files only get
   `// custom:` hook lines, all listed below. evcc's logic is called, not
   copied. In the ui, fork parts are own components mounted with one tag.
4. **Contract tests.** Each hook has a test pinning the evcc behaviour it relies
   on, and that the fork is inert while unused; `TestForkHooksInPlace` checks
   that every hook is still in place, see [Tests](#tests).

5. **Unreadable stored values are kept.** A json setting that cannot be read at
   start (`core/site_restore.go`) falls back to its default, is logged once as
   error and its raw value is saved under `<key>Invalid` (one copy per key, only
   replaced by a later invalid value, never deleted). `lmAdvanced` is read field
   by field, so one wrong field does not lose the others. Profiles are checked at
   start the same way. While the stored list is unreadable, existing profiles
   cannot be changed, deleted or applied; saving a new profile replaces the list
   (the raw value stays in `lmProfilesInvalid`).
   A stored value its setter would refuse (out of range, start soc not below
   stop soc, a phase count of 2) is warned about once, deleted and the default
   applies; the setters and the restore share the checks (`valid…` functions).

### Authentication of the api routes

The fork's site routes (`server/http_custom.go`) are split in two lists, and a
route in neither fails `TestCustomRoutesAuth`. The routes of `customConfigRoutes`
need a login or the api key of evcc, like evcc's own configuration; with
`--disable-auth` they are open, and without authentication set (cannot happen
in a running evcc) they answer 401. The ui opens the login on a 401 by itself.

| List | Routes |
|---|---|
| `customOperateRoutes` (open): switches, actions, soc thresholds of the main and battery page | `batterysocgridcharge`, `batterysocgridchargestart`, `batterysocgridchargestop`, `batterygridchargeonce`, `batterygridchargeonceuntil`, `batterygridchargeoncecancel`, `lmprofileapply`, `snowcover`, `snowauto`, `peakshaving`, `peakshavingreserve`, `peakshavingevents`, `feedinsplit`, `eegsummary`, `gridcharge`, `trips`, `tripsset`, `tripskip`, `tripskipclear`, `tripsource` (absences and trips of a vehicle, [section 25](#25-absences-and-trips)) |
| `customConfigRoutes` (login or api key): limits, entities, circuits, tariffs, profiles, files, priorities | `lmpriority`, `lmshedguard`, `lmshedprotect`, `batteryidentuse`, `batterygridchargemode`, `lmadvanced`, `lmexportforecast(delete)`, `lmhomeprofile` (POST, DELETE, csv), `lmprofile(delete)`, `eeg`, `logfile`, `logfileset`, `logfiledownload`, `peakshavinglimit`, `peaktariff`, `peakshavingchargepower`, `peakshavingbatterytype`, `peakshavingcircuit(delete)`, `gapfillauto` and the `peakshaving…entity` routes (entity, manual, mode, protswitch, protlimit, protsoc, charge, energy, each with delete) |

## Upstream touch points

Every change in an evcc file. Check these when merging a new evcc version.

| File | Change |
| --- | --- |
| `core/site.go` | `custom` field; `meteredPower` in `updateLoadpoints` (an assumed heater power stays in the home consumption); `restoreCustom` deferred at the start of `restoreSettings` (after the guard for tests, so it also runs when an evcc restore step returns an error); `updateCustom` after `updatePower`; `setPeakGridEnergy` in `updateGridMeter` (with `powerRead`: whether the grid power was read, evcc keeps the old value for a meter that is not available); `setPeakMeterRead` in `collectMeters` (the result of each power read: evcc leaves a failed read at 0 W without a mark); `batteryGridChargeRequested` and `updateBatteryModePeakAware` in place of evcc's calls; `updatePower` hands the loadpoints `eegEffectivePrice(...)` in place of `effectivePrice(greenShareLoadpoints)` (the EEG import and the battery at their own price, [section 15](#15-energy-community-eeg); contract tests `TestEegEffectivePriceLikeEvccWithoutConfig` (evcc's price without a pair and battery price), `TestEegEffectivePriceHookInUpdatePower`; follows evcc's `effectivePrice`, see `watch.json`) |
| `core/site_battery.go` | `lmGateBatteryMode` in `updateBatteryMode` right after evcc decided the mode, before its §14a check (optimizer automatic mode; returns the mode unchanged without it); `lmBatteryOutranks` first in `batteryChargeExceedsCircuit` (evcc PR 34401: the battery above a loadpoint is left to load management, [section 2](#2-battery-in-load-management), `TestLmBatteryOutranksHook`); `lmGridChargePower` first in `batteryMaxChargePower` (the setpoint or the ui value as the expected charge power, `TestLmGridChargePowerHook`) |
| `core/site_circuits.go` | `circuitLoads()` instead of `loadpointsAsCircuitDevices()` (adds the battery) |
| `core/site_tariffs.go` | `snowSolarForecast` in `solarDetails` around the energy of the forecast collector (`core/site_snow.go`, [section 19](#19-snow-on-pv)): 0 is stored while snow on pv is on; follows evcc's `SetEnergy(forecastSlotEnergy(...))`, contract tests `TestForkHooksInPlace`, `TestSnowForecastEnergyStored` |
| `core/site_load_predictor.go` | `homeProfileCustom` call in `homeProfile` |
| `core/site_gridpeak.go` | `updateGridPeak` reads the collector through `gridPeakCollector` and gets the days of the month's peak from `gridPeakEnergy` (`core/site_peak_reset.go`: evcc's `DailyPeakEnergy`, or the quarter hours since a reset of the month's peak, one query per slot from the cache of the site, never both); fast mode lifts the target only where `fastLiftsPeak` (`core/site_peak_fast.go`) allows it, not for a heating or integrated device |
| `core/metrics/stats.go` | `dailyPeakEnergy` takes a start (`since`) next to the slot: the quarter hours before a reset of the month's peak do not count; zero = the whole month as evcc (`DailyPeakEnergySince` in `peak_reset_custom.go` with a cache of the caller, contract tests `TestDailyPeakEnergySince`, `TestDailyPeakEnergySinceCache`; follows evcc's `dailyPeakEnergy`, see `watch.json`) |
| `core/metrics/daily.go` | `deleteEegDaily(tx, from, to)` in `deleteDaily`: the cached EEG summary per day goes along with evcc's rolled up days (`core/metrics/eeg_daily_custom.go`, [section 15](#15-energy-community-eeg); contract test `TestEegSummaryDaily`; follows evcc's rollup, see `watch.json`) |
| `core/metrics/db_flow.go` | `eegFlowPrice(acc, slots, perSlot, from, to)` at the end of `accumulate`: adds the difference of the EEG import price and the battery price to evcc's cost of the consumers and loadpoints (`core/metrics/eeg_flow_custom.go`, [section 15](#15-energy-community-eeg); contract tests `TestEegFlowPriceSumsToCostDelta`, `TestEegFlowPriceWithoutRows` (no price row: evcc's flows), `TestEegFlowPriceInRollup`; follows evcc's `accumulate`, `attribute` and `flowEntity.share`, see `watch.json`) |
| `assets/js/components/Config/HemsModal.vue` | `experimental` and `peakLimitAvailable` also on the static tab: the battery card links there |
| `core/site_optimizer.go`, `site_optimizer_request.go`, `site_optimizer_result.go` | `optimizerGridTariff` for the grid price, `eegFeedInRates` right after `feedInRates` (the export price with the EEG share, `core/site_optimizer_eeg.go`, [section 15](#15-energy-community-eeg); contract test `TestEegFeedInRatesHookBeforePE`, scenario `TestLmOptimizerScenarios/export_at_the_EEG_price`, follows evcc's `feedInRates` and the `PE` list, see `watch.json`) and `applyLmOptimizerInputs` where the request is assembled (`site_optimizer_request.go`), `lmOptimizerResult` after the solve (`site_optimizer.go`), `lmForecastLowest` for the forecast (`site_optimizer_result.go`); the field `Trips` of `batteryDetail` (`// custom`, `tripsDetail`): the absences and trips of a connected vehicle for the optimizer page, set by `applyTripInputs` ([section 25](#25-absences-and-trips); `forkUiHooks`, contract test `TestTripOptimizerHookRuns`) |
| `core/site/api.go` | embeds `CustomAPI` |
| `core/loadpoint.go` | `loadpointCustom` field; `setLimit` checks against `lp.lmCircuit()` and calls `done`, evcc's rule that a charging loadpoint keeps its minimum on a full circuit asks `keepsMin` (with the priorities on top, what a higher priority waits for is still shed); three `lp.lmm().Peek*` probes; `pvEnablePhases` (the phases a disabled charger starts on) decides on `enablePhaseCurrents`, `pvMaxCurrent` then takes the limits of those phases; 1p currents: restore and publish calls, phase scaling (`pvScalePhases`, `pvMaxCurrent`, `fastChargingPhases`, `boostPower`) asks `effectiveMinCurrentFor`/`effectiveMaxCurrentFor` (the 1p check in `pvScalePhases` through `min1pCurrentOr`: evcc's `minCurrent` without 1p values), `scalePhases` drops to `minCurrentScaleUp` before scaling up (3p min if above the 1p min), `pvMaxCurrent` projects a pending 1p switch with `projectPhaseSwitch1p` (wraps evcc's `projectPhaseSwitch`), `holdStage` (in front of the disable branch, behind the always-charge/battery return) keeps a heater in stages on its running stages until the disable delay has passed, the phase timers take `phaseScaleDelay` (scaling down: `phaseScaleDelay1p`, the disable delay when 1p is not sustainable and evcc disables instead), `batterySupported` projects a pending 1p switch with `projectPhaseSwitch1p`; `publishStages` after `publishPhaseSwitch`; `publishChargePower` instead of publishing `chargePower`, `meteredPower` for the energy collector and the charge rater (heater in stages without a power sensor); `NewLoadpointFromConfig` leaves out evcc's warning "poll mode may deplete your battery" (marked `// custom: warned in Prepare`, checked as a text mark in `forkUiHooks`, `TestLoadConfigDoesNotWarnPollMode`), `Prepare` calls `warnPollMode` in place of that warning (a vehicle from Home Assistant is polled from Home Assistant only: the warning stays only if a vehicle of the site is not one; none: silent; `TestWarnPollMode`, `TestWarnPollModeHomeAssistantTypes`, `TestWarnPollModeBehindWrapper`); `syncCharger` leaves out evcc's warning "current mismatch" in the branch that reads the current back from the charger when `isStagesCharger()` (a heater in stages reports its own current on purpose; the current is still adopted and published; contract test `TestSyncChargerStagesNoMismatchWarning`, other chargers keep the warning) |
| `core/loadpoint_effective.go` | `effectiveMinCurrent`/`effectiveMaxCurrent` split per phase count (as in evcc PR 32505), min/max power use it; `plans = lp.tripPlans(v, days, plans)` before the return of `vehiclePlans`: adds the plans of the vehicle's absences and trips and moves plans that fall into an absence to its departure (`core/loadpoint_trip.go`, [section 25](#25-absences-and-trips); contract tests `TestTripPlansWithoutEntriesChangeNothing`, `TestTripPlanIsRepeatingForEvcc`, `TestForkHooksInPlace`; follows evcc's `vehiclePlans` and the plan ids, see `watch.json`) |
| `core/loadpoint_plan.go` | `GetPlanRequiredDuration` takes the plan power: `maxPower, _ = lp.PlanPower(maxPower)` in front of its lock (`core/loadpoint_planpower.go`, [section 23](#23-charge-planner-power); contract test `TestGetPlanRequiredDurationPlanPower`, `TestForkHooksInPlace`) |
| `server/http_loadpoint_handler.go` | `planHandler` and `staticPlanPreviewHandler`: `planPowerOf(lp, lp.EffectiveMaxPower())` gives the power and the reason, the answer goes through `planWithReason`/`planPreviewWithReason`, which embed evcc's response and add `powerReason` (`peak`, `circuit`, missing if nothing limits; not on the optimizer's plan); evcc's types and `loadpoint.API` stay (`server/http_loadpoint_planpower.go`; contract tests `TestPlanRoutesPlanPower`, `TestPlanRouteOptimizerHasNoReason`) |
| `core/loadpoint/config.go`, `server/http_config_loadpoint_handler.go` | `PhaseSwitchConfig` in the dynamic config, applied after min/max current, read back for the ui |
| `core/circuit/circuit.go` | over power logged via `overPowerLog()` (info, no ui notification) |
| `charger/switchsocket.go` | `RatedPower` config field |
| `util/log.go` | `newLogger` writes to `logstash.Output` instead of `logstash.DefaultHandler`, which passes every line on to it and to the log file |
| `util/homeassistant/zeroconf.go` | `init` starts the Home Assistant discovery only outside test binaries (`testing.Testing()`): its goroutine reads `time.Local`, which the metrics tests set, so the race detector of the fork tests failed at random (contract test `TestForkHooksInPlace`) |
| `cmd/root.go` | `logstash.CloseFile()` at the end of `runRoot`, after the shutdown functions; `forkUpdateCheck()` (always false, `cmd/root_custom.go`) in the condition of the update check: no "new version" hint in the fork, updates come with the add-on |
| `templates/definition/charger/homeassistant-switch.yaml` | `ratedpower` parameter |
| `server/http_config_helper.go` | `customTestResults` in `testInstance`: the config page shows the switch of each stage of a heater in stages (`server/http_config_custom.go`) |
| `server/http.go` | `addCustomSiteRoutes`: `api.Use(noCompressLogFiles)` before `handlers.CompressHandler` keeps the log file downloads uncompressed (`TestLogFileDownloadNotCompressed`); a route colliding with an evcc route is left out and logged; `setCustomAuth(auth)` in `RegisterSystemHandler` hands the authentication to the fork's configuration routes (see [Rules](#rules)); `addCustomDbRoutes(routes)` in the `api/db` block adds the EEG price routes and the feed-in routes of the debug area (`server/http_custom_db.go`; `GET`/`DELETE /api/db/metrics/feedin?from&to`, preview and set to 0, admin password like evcc's deletion routes; `TestFeedInRoutes`; `GET`/`POST /api/db/metrics/feedinrecalc?from&to`, recalculation from the energy balance, `TestFeedInRecalcRoutes`; `GET`/`POST /api/db/metrics/gapfill?from&to`, the gaps a restart left, `TestGapFillRoutes`), a colliding route is left out and logged |
| `assets/js/views/App.vue` | mounts `LoadManagement/GlobalModals.vue` |
| `assets/js/views/Battery.vue` | mounts the battery cards and the profile selection; `gridChargeVisible` passes evcc's own condition through `priceCardVisible` (`utils/gridChargeMode.ts`): the price card is hidden for grid charging by soc only; the soc card has a `v-if` (`socCardShown`) and, like one-time charging, needs a battery that offers the charge mode (`chargeSupported`) and one-time charging a card of its own (`BatteryGridChargeOnceCard`) for price only; contract test: `utils/gridChargeMode.test.ts` and `TestForkHooksInPlace` |
| `assets/js/views/Log.vue` | mounts `LogFile/LogFileButton.vue` next to the search field (`d-flex gap-2` on its column; beside the download button it did not fit on a phone); below `sm` the update and the search column get a row each (`col-12 col-sm-6`), so neither the update label nor the search is cut |
| `assets/js/views/Optimize.vue` | `<EegFeedInNote />` (`components/Optimize/EegFeedInNote.vue`) under the header card, one line `small text-muted` while the plan values the export at a blended price (state `eegOptimizerFeedIn`, [section 15](#15-energy-community-eeg); `forkUiHooks`, `TestForkHooksInPlace`) |
| `assets/js/views/Forecast.vue` | `<SnowCoverSwitch />` under the solar chart (one note line while snow on pv is on, no choice); evcc's *adjust* switch stays in the card header |
| `assets/js/views/Config.vue` | *Lastmanagement-Details* section, `LmConfigModals.vue`, the EEG card with its add button (`<EegCard :can-add>`, `EegCard.vue`), the *Debug* button in the System list (`openModal('debug')`, the dialog `DebugModal.vue` is mounted by `LmConfigModals.vue`; contract test `TestForkHooksInPlace`) |
| `assets/js/components/BottomTabs/MoreMenu.vue` | mounts `LoadManagement/MoreMenuItems.vue` |
| `assets/js/components/Config/LoadpointModal.vue` | mounts `PhaseSwitchFields.vue`, 3-phase labels and minimum while it is shown; default mode labels Aus/Smart/Ein for a heater in stages (`chargerIsStages`) |
| `assets/js/components/Loadpoints/Loadpoint.vue`, `Mode.vue` | `chargerStages` prop, mode labels Aus/Smart/Ein for a heater in stages; `chargePowerEstimate` shown as "≈ 6 kW" (whole kW, fits a phone), formatted by `fmtPowerEstimate` (`utils/lmEnergyflow.ts`) |
| `assets/js/components/Site/Site.vue` | energy flow gets `measuredLoadpoints(…)` (`utils/lmEnergyflow.ts`): a loadpoint with `chargePowerEstimated` is left out |
| `assets/js/components/Config/DeviceTags.vue` | value `stages` shown as "ein · ein · aus" |
| `assets/js/components/Config/TariffModal.vue` | planner price hint; `fixed-netz` after `fixed` in the generic list, `defaultPriceTemplate` and `priceTemplatesFor` (`utils/lmGridTariff.ts`): grid offers `fixed-netz` next to `fixed` and a new grid tariff starts with it, other types never offer it (contract test `TestGridFeeTemplateChoice`); `ref="lmBase"`, `provide` `lmGridFee` and `mounted` hand the entered grid fee to the zone form and summary, which show e.g. "10.2 ct − 20 % = 8.16 ct" |
| `assets/js/components/Config/PropertyField.vue` | `GridFeeZonesField` (`GridFeeZonesField.vue`) for the param `gridfeeZones` of the template `fixed-netz`, before evcc's zones field (contract test `TestGridFeeZonesHook`) |
| `assets/js/components/ChargingPlans/Preview.vue`, `PlansSettings.vue` | `PlanPowerHint` (`PlanPowerHint.vue`, "(Peak-Grenze)"/"(Lastmanagement)" behind the power of the plan preview, only with a reason), `PlansSettings` hands `plan.powerReason` on (contract tests `PlanPowerHint.test.ts`, `TestForkHooksInPlace`) |
| `assets/js/components/Energyflow/Energyflow.vue` | "(Netzladen)" label (`batteryChargeLabelKey` in `utils/lmEnergyflow.ts`) |
| `assets/js/views/Energy.vue`, `assets/js/components/Energy/GridStats.vue` | The fork's data, computed values, watcher and loaders of the page sit in the mixin `assets/js/components/Energy/energyFork.ts` (`mixins: [formatter, energyFork]`, one `loadFork` call in `fetchData`; a failed request of grid charging, EEG split or EEG summary shows one line below the summary, `forkLoadFailed`, `energy.forkData.loadFailed`); the page keeps only the template bindings and the calls inside evcc's own computed values. EEG split of the grid revenue tiles, meters without the EEG counters, the EEG import as a series and legend entry of the grid chart (`gridChartSeries`, `importEegLegends`; chart and legend of the export as upstream); the EEG revenue tile selects the export side; `loadFeedInSplit` also fetches `eegsummary`, both at once (`eegSummaryActive`, the `:eeg` prop of the summary); the logic (`feedInEegStats`, `isExportKey`, `feedInEegExportKey`, `importEegSeries`, `importEegLegends`, `loadFeedInSplit`) is in `feedInEeg.ts`, the files only call it; battery grid charging in orange: `gridChargeOverview` (the overview's series, `flowSeries`/`stackLegends`), `gridChargeUsage` (the usage view, `usageSeries`), `gridChargeSeries`, `gridChargeLegends`, `gridChargeCard`, `loadGridCharge` (cleared when a period starts to load; logic in `gridCharge.ts`, contract tests `gridCharge.test.ts`, `TestForkHooksInPlace`); the EEG import in blue out of the overview's self-consumption: `eegOverview` in `flowSeries`, `eegOverviewPart` in `stackLegends` (logic and tests in `eegSummary.ts`); in the day view a feed-in below 25 Wh per slot is no bar: `smallExport` in `flowSeries` (counted as self-use), `smallExportSeries` in `gridChartSeries` (logic and tests in `smallExport.ts`); a tap on an overview legend entry shows it alone and the axis follows (`overviewShown` as the chart's series, `focusLegend` in `stackLegends`, `pickOverviewLegend`, the card's title and parent; logic and tests in `overviewFocus.ts`) |
| `assets/js/components/Energy/FlowChart.vue` | the sankey's link grid > battery and its band in the battery node in orange (`gridChargeFlowColor` in `linkColor` and `sourceBands`, logic in `gridCharge.ts`); the EEG import as a blue source node *EEG-Bezug* (`EEG_SOURCE` in `SOURCES`, `LINK_ALPHA`, `nodeColors`, its label; the links come from `eegSankeyFlows`/`eegSankeyTotals` in `flowChartFlows`/`flowChartTotals` of `Energy.vue`, logic and tests in `eegSummary.ts`); the side margins fit the widest label (`flowMargin` for `left`/`right`, at least evcc's values, logic and tests in `flowLabels.ts`); every other flow as upstream; contract tests: `gridCharge.test.ts` (`gridChargeFlowColor`), `TestForkHooksInPlace` |
| `assets/js/components/Sessions/LegendList.vue`, `assets/js/components/Helper/DeviceColorDot.vue`, `assets/js/components/Energy/groups.ts`, `assets/js/components/Sessions/types.ts`, `assets/js/app.ts`, `assets/js/views/Energy.vue` | the colors of the fixed charts (section 15, *Colors of the fixed charts*): `LegendList` mixes in `chartColorLegend` (`legendItems`, `dotColors`) and its Enter/Space handlers ignore keys of the dot (`.self`); `Legend.chartColor` in `Sessions/types.ts`, set in `Energy.vue` (`overviewChartColor` in `stackLegends`, `chartColor` of the grid card's export and import); `DeviceColorDot` takes a `label` for its aria-label and title, saves a title with the prefix `chart:` through `saveChartColor` and leaves devices to evcc; `groupColor` takes pv and battery from `forkGroupColor`; `app.ts` calls `installChartColors`; contract tests: `chartColors.test.ts`, `TestForkHooksInPlace` |
| `assets/js/components/Energy/Summary.vue` | the summary of the energy page: `eeg` prop; `ring()` takes its total and parts from `eegRing` (the production ring shows the own pv and splits the export, the consumption ring gets the EEG import as a part of its own), the end of `stats` goes through `eegStats` (subline of the autarky, savings with the EEG import price), with the EEG a wrapped label keeps its dot on the first line (`eeg-dot`), the label of the production part is *Verbrauch* (`energy.eegSummary.consumption`; evcc's `selfConsumption` stays on the home page); the logic is in `eegSummary.ts`; the parts are taken by position (used, battery, export / pv, battery, grid), contract tests `eegSummary.test.ts`, `TestForkHooksInPlace` |
| `assets/js/components/Energy/GroupChart.vue` | `entryColors`: a series with a color of its own (`HistorySeries.color`, the EEG import) keeps it in a group without color picker, the other series are graded as before among themselves (`ownSeriesColors` in `feedInEeg.ts`); contract test `TestForkHooksInPlace` and `feedInEeg.test.ts` |
| `assets/js/i18n.ts` | `forkTexts` (`i18nFork.ts`) on the messages of every locale: evcc keys the fork words differently get the text of a fork key, the json files keep evcc's text; *Verbrauch* of the energy page (consumers card, overview legend) and of the optimizer chart reads *Hausverbrauch* (`energy.forkText.homeConsumption`): it is the house without loadpoints; contract tests `i18nFork.test.ts`, `TestForkHooksInPlace` |
| `assets/js/utils/version.ts`, `assets/js/components/AboutModal.vue` | `getShortVersion` drops a leading `v` before it sets one: the fork's tags (`v0.317.1-lm2`) carry it and the more menu and the about dialog showed `vv0.317.1-lm2`; the dialog shows the version as text, the evcc release page of the fork's tag does not exist (nightly keeps its commit link) |
| `assets/js/types/evcc.ts` | `State`/`ConfigLoadpoint` extend the types in `evcc-lm.ts`; `PlanWrapper.powerReason`; `Slot.absent`, `BatteryDetail.trips` ([section 25](#25-absences-and-trips)) |
| `assets/js/components/ChargingPlans/PlansSettings.vue`, `assets/js/components/ChargingPlans/Preview.vue`, `assets/js/components/Tariff/TariffChart.vue` | absences and trips: `<TripsSettings>` under the strategy, `absences` handed to the preview and on to `<TariffAbsences>` in the chart, `absent` per slot, the plan of an entry is named "Trip" ([section 25](#25-absences-and-trips); `forkUiHooks`, `TestForkHooksInPlace`) |
| `assets/js/components/Config/VehicleModal.vue` | `<TripsSettings>` in the slot `post-content` of a saved vehicle (second entry point, same component; `forkUiHooks`) |
| `assets/js/components/Optimize/SocChart.vue`, `assets/js/components/Optimize/BatteryConfigurationTable.vue`, `assets/js/views/Optimize.vue` | absences and trips on the optimizer page: shaded absence and labelled goal in `SocChart` (entry gets `trips`), `<TripRaisedHint>` in the goals cell (`forkUiHooks`) |
| `core/circuit/circuit_test.go`, `core/loadpoint_circuit_test.go`, `core/site_circuits_test.go`, `core/metrics/stats_test.go`, `assets/js/utils/version.test.ts` | evcc tests with the fork in them: the peak limit as a column of `TestHEMSConsumptionClamp`, the circuit calls of `core/lm` in the mocks, the battery among the circuit loads (`loadRecorder`), `TestCollectorDailyPeakEnergy` for the month peak, the fork tag with a v |
| `i18n/de.json`, `i18n/en.json` | added texts only |

## Own files

| Area | Files |
| --- | --- |
| load management | `core/lm/` (`lm.go`, `guard.go`, `status.go`, `follow.go`, `start.go`), `core/loadpoint_lm.go`, `core/site_lm.go`, `core/site_lm_priority.go`, `core/site_lm_guard.go`, `core/site_lm_follow.go`, `core/site_lm_status.go`, `core/site_lm_orphan.go`, `core/site_lm_phases.go`, `core/site_lm_grid_charge.go`, `core/site_lm_advanced.go`, `core/site_restore.go`, `core/circuit/circuit_custom.go` |
| switch devices, stages | `charger/switchsocket_lm.go`, `charger/switchstages.go`, `core/loadpoint_stages.go`, `core/loadpoint_pollwarn.go`, `server/http_config_custom.go`, `templates/definition/charger/homeassistant-stages.yaml` |
| phase switching | `core/loadpoint_phasecurrents.go`, `core/loadpoint/config_custom.go`, `core/keys/loadpoint_custom.go` |
| grid charging | `core/site_lm_once.go`, `core/site_lm_grid_mode.go` (soc-based in `core/site_lm.go`) |
| peak shaving | `core/peak/`, `core/site_peakshaving.go`, `core/site_peak_readings.go`, `core/site_peak_ext.go`, `core/site_peak_omni.go`, `core/site_peak_byd.go`, `core/site_peak_omni_hold.go`, `core/site_peak_shutdown.go`, `core/site_ha_guard.go`, `core/site_peak_limit.go`, `core/site_peak_stats.go`, `core/site_peak_tariff.go`, `core/site_peak_reset.go`, `core/metrics/peak_reset_custom.go`, `core/site_peak_month.go`, `core/metrics/peak_completed_custom.go`, `core/metrics/feedin_clear_custom.go`, `core/metrics/feedin_recalc_custom.go`, `core/site_lm_events.go`, `core/site_peak_status.go` |
| profiles | `core/lm/profile/`, `core/site_lm_profiles.go` |
| update hint | `cmd/root_custom.go` (`forkUpdateCheck`, off in the fork) |
| forecast | `core/site_load_weekday.go`, `core/site_load_manual.go`, `core/metrics/profile_custom.go` |
| battery identification | `core/site_battery_ident.go`, `core/metrics/slots_custom.go` |
| EEG | `core/site_eeg.go`, `core/site_feedin_eeg.go`, `core/site_import_eeg.go`, `core/site_battery_price.go`, `core/site_eeg_price.go`, `core/site_optimizer_eeg.go`, `core/metrics/feedin_eeg_custom.go`, `core/metrics/eeg_summary_custom.go`, `core/metrics/eeg_daily_custom.go`, `core/metrics/eeg_flow_custom.go`, `assets/js/components/Energy/feedInEeg.ts`, `assets/js/components/Energy/flowLabels.ts`, `assets/js/components/Energy/eegSummary.ts`, `assets/js/utils/eeg.ts`, `assets/js/components/Config/EegCard.vue`, `assets/js/components/Config/EegModal.vue`, `assets/js/components/Optimize/EegFeedInNote.vue` |
| peak from the circuit meter | `core/site_peak_circuit.go`, `core/metrics/grid_peak_custom.go` |
| log file | `util/logstash/file_custom.go`, `util/logstash/file_list_custom.go`, `core/site_logfile.go`, `assets/js/components/LogFile/` |
| statistics gaps | `core/site_gapfill.go`, `core/metrics/gap_fill_custom.go`, `core/metrics/collector_gap_custom.go`, `assets/js/utils/debugGapFill.ts` (the section itself is in `DebugModal.vue`) |
| snow on pv | `core/site_snow.go`, `core/site_snow_auto.go`, `core/testdata/open-meteo-snow-tirol.json` (recorded answer, added with `git add -f` as `*.json` is ignored), `assets/js/components/Forecast/SnowCoverSwitch.vue`, `assets/js/components/Config/DebugSnow.vue` (the section in the debug dialog) |
| split grid tariff | `templates/definition/tariff/fixed-netz.yaml`, `tariff/fixed_netz_test.go`, `assets/js/utils/lmGridTariff.ts`, `assets/js/components/Config/GridFeeZonesField.vue`, `GridFeeZoneForm.vue`, `GridFeeZoneSummary.vue` |
| absences and trips | `core/lm/trip.go`, `core/site_trips.go`, `core/loadpoint_trip.go`, `core/site_optimizer_trips.go`, `assets/js/utils/lmTrips.ts`, `assets/js/utils/lmTripsChart.ts`, `assets/js/components/ChargingPlans/TripsSettings.vue`, `TripEntry.vue`, `assets/js/components/Tariff/TariffAbsences.vue`, `assets/js/components/Optimize/TripRaisedHint.vue` |
| charge planner | `core/site_planpower.go`, `core/loadpoint_planpower.go`, `server/http_loadpoint_planpower.go`, `assets/js/components/ChargingPlans/PlanPowerHint.vue` |
| optimizer | `core/site_optimizer_lm.go`, `core/site_optimizer_gate.go`, `core/site_optimizer_reserve_pass.go`, `core/site_optimizer_soc_pass.go`, `core/site_lm_export_forecast.go`, `tariff/homeassistant_forecast.go`, `templates/definition/tariff/homeassistant-forecast.yaml` |
| test version | `core/devtransfer/`, `server/http_custom_devtransfer.go`, `assets/js/utils/debugDevTransfer.ts`, `assets/js/components/Config/DebugDevTransfer.vue` |
| api, keys | `core/site/api_custom.go`, `server/http_custom.go`, `core/keys/site_custom.go` |
| chart colors | `ui/colors_chart.go`, `server/http_custom_chartcolors.go`, `core/site_chartcolors.go`, `assets/js/chartColors.ts`, `assets/js/mixins/chartColorLegend.ts` |
| ui | `assets/js/types/evcc-lm.ts`, `assets/js/utils/lmPriorityOrder.ts`, `assets/js/utils/socSteps.ts`, `assets/js/utils/gridChargeMode.ts`, `assets/js/utils/optimizerAutomatic.ts`, `assets/js/components/LoadManagement/`, the battery cards in `assets/js/components/Battery/` (`PeakStatusModal`, `PeakStatusHero`, `PeakStatusLoads`, `peakStatus.ts`, `peakDialog.ts`, `BatterySocGridChargeCard`, `BatteryGridChargeOnce`, `BatteryGridChargeOnceCard`, `BatteryPeakShavingCard`, `BatteryProfileCard`, `ProfileIcon`), `components/Optimize/EegFeedInNote`, the config components in `assets/js/components/Config/` (`PeakShavingConfig`, `LmConfigModals` and its dialogs, `BatteryConfigModal` with `BatteryCircuitForm`, `BatteryGridChargeForm`, `BatteryIdentForm`, `EegCard`, `EegModal`, `PhaseSwitchFields`, `DebugModal`) |
| build | `.github/workflows/custom-image.yml` |
| start page | `.github/README.md` (GitHub shows it instead of the evcc `README.md`; its feature list follows part 1) |

## Dependencies

Which features build on each other, and which evcc behaviour the fork uses
without a hook. Changing a feature: check the features using it. Taking in an
evcc version: check the second table, a change there brings no merge conflict.

### Between fork features

| Feature | Builds on | What it takes |
|---|---|---|
| 2 battery in load management | 1, 7, 17 | priority and circuit like a load; phases for current accounting (`lmBatteryPhases`), hold-off for the peak pause only |
| 3, 4 switch devices, stages | 1 | loads of the priority order; the assumed heater power stays in the home consumption (`meteredPower`), so also in 13 |
| 5, 6 shed guard, not following | 1 | act on the loads of the priority order |
| 9 phase switching | 7 | the per phase limits are what the circuit checks and 16 (`circuitPower`) count with |
| 10 grid charging | 2, 11, 14 | every request passes `gridChargeGate`: circuit headroom (2), paused during a peak (11); one-time uses the identified charge power (14) |
| 11 peak shaving | 7, 8, 16 | peak from the root circuit's meter (`site_peak_circuit.go`); events in the dialog; Marstek and BYD hold for the optimizer (`site_peak_omni_hold.go`) |
| 12 profiles | 10 | set the soc thresholds of 10 and evcc's priority and buffer soc |
| 16 optimizer inputs | 1, 2, 7, 10, 11, 13, 14, 17, 19 | priorities, battery circuit (`lmGridChargeBlocked`), circuit power of the loadpoints, goals of 10, import limit and reserve of 11, the forecast of 13 (through evcc's `homeProfile`), battery identification, grid charge window, solar series 0 with snow |
| 16 automatic mode | 2, 10, 11 | `lmGateBatteryMode`: the optimizer's charge passes `gridChargeGate`, a peak (`peakNeedsBattery`) turns hold into normal, without a result the fork's grid charging of 10 applies |
| 17 advanced settings | – | read by 2 (phases, hold-off), 11 (`PeakFreeze`), 13, 16 (window, export forecast entity) |

Not used by other features: 15 EEG, 18 log file, 20 split grid tariff (a
tariff template; 16 plans with it only when it is the planner tariff).

### evcc behaviour used without a hook

| evcc part | Fork feature | Relies on | Test |
|---|---|---|---|
| `attribute`, `sinkSlots`, `flowSlot` (`core/metrics/db_flow.go`) | 15 | `QueryEegSummary` reads the slots like evcc's flow calculation and splits pv with `attribute`, without a hook | `TestQueryEegSummaryExample`, `TestQueryEegSummaryCapAndOrder` |
| order in `Site.update` (meters, `updatePower`, battery) | 2, 10, 11 | the fork's cycle after the power values, battery calls in order | `TestForkUpdateOrder` |
| `requiredBatteryMode`, `batterySuggestionMode` | 11, 16 | evcc's own decision on hold and the optimizer's mode for the first battery | `TestLmGate*`, peak reserve tests, `TestBatterySuggestionModeContract` |
| `GetGridPeakBaseline` (Externe Begrenzung → Netzbezugsspitze) | 11 | is the peak limit, 0 is off | `site_peak_limit_test.go` |
| `optimizerRequest`: `Ft` per slot, `PMaxImp` of the circuit, batteries moved in after the hook | 16, 19 | the series the fork changes are built before it | `TestForkOptimizerRequestOrder`, `TestSnowCoverOptimizerInput` |
| optimizer: a goal binds from step 1 | 10, 16 | goals are set from step 1 | `TestLmOptimizerScenarios` (only with optimizer) |
| `tariffs.Planner`, `currentRates` | 16 | planner tariff types, rates as evcc reads them | `site_optimizer_lm_test.go` |
| circuits (`config.Circuits`, `GetParent`, `GetMaxPower`, `GetMaxCurrent`) | 1, 2, 7, 11, 16 | the tree and its limits as evcc configures them | `site_lm*_test.go`, `site_peak_circuit_test.go` |
| `MaxActivePhases`, `GetCircuit` of the loadpoint | 9, 16 | phases and circuit of a loadpoint | `loadpoint_phases_test.go` |
| `homeassistant` connection of the add-on | 11, 16 (export forecast) | reads and writes states through it | local server tests |

A row without a test is checked by hand when evcc changed that part.

## Taking in a new evcc version

The fork takes in evcc **releases** only, never the commits between them. Every
day the issue *evcc-Update-Check* reviews evcc's newest release (see
[Tests](#tests)): what changed, which fork features evcc may now have itself,
which evcc commit causes which conflict, and whether the merge passes the
tests. The update itself is done locally (skill `upstream-update`, or the local
task `evcc-update-release`, which opens it as a PR); the workflow opens no PR.

1. `git fetch upstream --tags` and merge evcc's newest release tag (x.y.z) into
   `load-peak-features`, never `upstream/master`. A patch release lives on a
   release branch: where it only repeats master commits the fork already has,
   there is nothing to do; on conflicts with them keep the release version.
2. Resolve conflicts with the touch point table above. Also check whether evcc
   changed the logic the fork builds on (circuits, battery mode, tariffs,
   optimizer, phase switching) where nothing conflicts.
3. Rule 2: look through the new evcc commits for functions equal or similar to
   the fork's; take evcc's where the result is the same and remove ours.
4. Push: the fork tests run on GitHub; then the live checks.
5. Never press GitHub's "Sync fork" on `load-peak-features`: on conflicts it
   offers "Discard commits".

A setting or stored key that goes away is removed without a trace: no name
stays accepted, nothing is cleaned up in the database at start. All instances
run the current version; a stored field nobody reads is ignored.

## Tests

**Contract tests** pin what the hooks rely on and that the fork is inert while
unused:

- `TestForkHooksInPlace` parses every touched evcc file and checks that each
  hook from the table above is still there (Go: in the right function; ui: the
  mount). A hook lost in a merge fails here, while all other tests would stay
  green. A new hook gets a line in its table.
- `TestTouchPointTable` reads the table above: every file named in it exists and carries a
  `custom` marker in a comment (json files excepted). The other way round, an evcc file changed
  but missing in the table, the monthly skill `wartung` checks against the evcc tag (the
  checkout of the tests is shallow).
- `TestWatchJsonPathsExist`: every file of `.github/upstream-check/watch.json` exists, every
  `paths` entry is a directory or the start of an existing file name.
- Energy community (EEG): `TestEegPairRule` and `TestEegRoute` (a pair needs counter and price,
  one of them alone is refused and changes nothing, 0 is a price, settings survive a restart),
  `TestEegPersistPrices` and `TestPersistEegImportPrice` (prices once per slot, a later price
  joins the row), `TestQueryEegSummaryExample` (the example: pv 240 of which 60 EEG, export 50 of
  which 30 EEG, prices 30/11/14 ct, a battery giving 5 kWh: evcc's savings 37.05 become 35.25),
  `TestQueryEegSummaryCapAndOrder`, `TestQueryEegSummaryNoPrice`; ui: `utils/eeg.test.ts`,
  `eegSummary.test.ts` (the same example for rings and savings, without a pair nothing changes).
  Headless: `testtools/steps_eegsum.mjs` (scenario `eegsum`).
  EEG in the bills: `TestImportEegPower*` (power from the counter: steady, window,
  reset, stale), `TestBatteryPrice*` (units ct/kWh and EUR/kWh, wrong unit,
  unavailable, restart, once per slot), `TestEegEffectivePrice*`/`TestEegBlend`
  (charging price, evcc's without a pair and battery price),
  `TestEegChargingPriceScenario` (only EEG 11 ct, only battery 4.8 ct, own pv 0),
  `TestEegFlowPrice*` (corrections of the consumers add up to `costDelta`, battery
  at the slot's price, rollup), `TestMigrateEegPrices*`, `TestEegFeedInRates*`
  (blend per hour, fewer than 7 days, cached), scenario
  `TestLmOptimizerScenarios/export_at_the_EEG_price`; ui: `utils/eeg.test.ts`;
  headless `testtools/steps_eegbill_setup.mjs` once, then `steps_eegbill.mjs`
  (scenario `eegbill`, local optimizer, binary from `build-ldflags.sh`).
- `TestForkDeferHooks`: the hook in `restoreSettings` is a deferred call of the
  function body, with no return of evcc before it. A call at the end would be
  skipped by the first failing restore step, and the fork would start without its
  settings (`restoreSettings` does nothing in tests, so only the syntax tree can
  tell).
- `TestForkUpdateOrder`, `TestUpdateCustomCalls`: in `Site.update` `updateCustom` stands in the
  else block of the meter read after `updatePower`, the error branch does not
  return, the two battery calls of the fork are statements of the function level
  in order and evcc's originals are not called any more; `updateCustom` calls its
  four parts. Peak shaving's safeguard for a failing grid meter hangs on this.
- `TestForkHookCounts`: hooks placed at two lines of one function (the 3p limits in
  `fastChargingPhases` and `boostPower`) are counted, not only named. Behaviour:
  `TestFastChargingPhasesNoScaleUpWith1pMinOnly`, `TestBoostPowerBridgesWith3pMin`,
  `TestPvMaxCurrentUsesLimitsOfNewPhases`. The two lines in `fastChargingPhases`
  shield each other (either one holds the result), only the count tells one lost.
- Hooks with a name test only until now: `TestUpdateCircuitsIncludesBattery` (`circuitLoads`),
  `TestPreparePublishesPhaseSwitch` (`publishPhaseSwitch`),
  `TestGetLoadpointDynamicConfigPhaseSwitch` (`getLoadpointDynamicConfig`),
  the min and max power
  use of the per phase limits is in `forkHooks` and `TestEffectiveCurrent1p`.
- `TestSwitchTemplateRatedPower`: the template *Home Assistant Switch* renders `ratedpower`
  only when given, and the rendered config reaches `SwitchSocket` (the template carries
  `skiptest`, so evcc's template tests do not render it).
- `TestForkInertWhenUnused`, `TestEqualPrioritiesAreUpstream`,
  `TestCurrents1pInertWhenUnused`, `TestLmSMaxFromUpstream`: without
  configuration the fork changes nothing.
- `TestSetLimitUsesLmCircuit`, `TestPeakReserveKeepsExternalMode`,
  `TestLoadpointUsesSiteLoadManagement`, `TestMergeRoutesKeepsUpstream`: the
  hooks act on evcc's real control path.
- `TestLmGateInertWithoutAutomatic`, `TestLmGateHemsDimmed`: the hook in
  `updateBatteryMode` changes nothing without automatic mode and leaves evcc's
  checks after it in place; `TestLmGateOptimizerChargeRefused` shows a refused
  charge arriving as hold at the battery.
- `TestBatterySuggestionModeContract`: evcc's `batterySuggestionMode`, read by
  the gate without a hook, is not ok without a result and after it expired,
  returns each action of a result as its mode (an unknown one as normal) and
  finds the result under the battery's name.
- `TestRestoreCustomAfterRestart`: every fork setting survives a restart.
- `TestGridChargeOnceSurvivesRestartOnDisk`: the one-time order stored by its setter comes back from a database file after reopening it.
- `TestLmOptimizerResultExport`: the hook in `optimizerUpdate` passes a usable
  result (optimal, feasible) to the export forecast and nothing else;
  `TestExportForecast*` and `TestPublishExportForecast` cover the list, the
  write against a local server, no repeat of an unchanged list and no write
  without entity. `TestHAForecast*` read a local server: the list, an attribute of
  its own, no rates and no error (attribute missing, `unavailable`, not a list,
  entity missing or gone, stale, Home Assistant not answering), the sum with a
  second solar tariff while the entity is missing, the time window, the template
  render.
- `TestSnowCoverOptimizerInput`: the solar series is 0 with the switch on and
  the request unchanged with it off; it relies on evcc building `Ft` as one
  value per slot before `applyLmOptimizerInputs`.
- `TestSnowFall`, `TestSnowAutoRecordedForecast`, `TestSnowAutoTurnsOn`,
  `TestSnowAutoWhileOn`, `TestSnowAutoWithoutLocation`, `TestSnowAutoFailure`,
  `TestSnowAutoInterval`, `TestSnowAutoRestore`, `TestSnowCoordinates`: the rule
  on made-up and recorded weather (`core/testdata`, Innsbruck, 24 to 26 January
  2026), the location from the stored tariffs, no request without the setting or
  location, a failed request, the 30 minute interval. No network in the tests, a
  local server answers.
- `TestSnowAutoDefaultOn`, `TestSnowCoveredStep`, `TestSnowFallEndAndTemp`, `TestSnowCoverByMeasurement`,
  `TestSnowFreeDisarms`, `TestSnowArmedFromWeather`, `TestSnowCoverByMeasurementCurtailed`: the detection is on without a stored setting
  (an old `snowAuto` does nothing), the second way on (4 covered quarter hours, armed by snowfall, up to
  +3 °C, under 100 Wh neither counts nor resets, detection off, not while curtailed), the roof reported free by the
  measurement (switch off as well) or by hand, armed from the weather data and kept over a restart.
- `TestCustomRoutesMatch`: every api route reaches its handler; a new route
  needs a sample request there.
- `TestCustomRoutesAgainstEvccRouter`: in evcc's real route table each custom
  route is matched by itself and by no other (none: evcc has a route of the same
  name, the custom one was left out; two: overlap). `mergeRoutes` compares the
  path without the expressions of its variables (`TestPatternShape`), so the
  same route with another expression is reported as well.
- `TestCustomRoutesAuth`: every api route is in exactly one of the two lists;
  configuration routes answer 401 without login, with a wrong key, locked and
  without authentication set, and pass with the api key or `--disable-auth`;
  operating routes are never refused.

**Feature tests** live next to the code in `core`, `core/lm`, `core/peak`,
`core/lm/profile`, `core/circuit`, `core/metrics`, `core/loadpoint`, `charger`
and `server`; many replay logged situations. Two optimizer tests only run
against a running optimizer: `TestLmOptimizerScenarios` (`OPTIMIZER_URI`)
solves synthetic days and checks soc bounds, import limit, energy balance and
goals; `TestLmOptimizerReplay` (`OPTIMIZER_REPLAY`, `OPTIMIZER_URI`) replays a
recorded request. Without `OPTIMIZER_URI` both are skipped, so a green `ok` of
`./core/` alone proves nothing about them. The scenarios include the contract
test of the optimizer rule "a goal binds from step 1, one in step 0 is
ignored" (`goal_soc_binds_from_step_1`); the weekly check of a new optimizer
image runs them (`WSLTEST_ENV="OPTIMIZER_URI=http://localhost:<port>"
bash testtools/wsltest.sh ./core/ -- -test.run TestLmOptimizerScenarios`), so a
changed rule shows up there.

Tests touching the settings store call `noSettingsDB` (keeps it in memory, as
evcc's `newDeleteTestSite` leaves its database open) and `keepSettings`
(restores it afterwards), see `core/fork_helpers_test.go`. A test opening a
database closes it again. The fork's tests pass in any order (`-shuffle=on`).

**On GitHub** (`.github/workflows/`, standard runners, free for a public
repository):

- `fork-tests.yml` on every push and pull request: build, gofmt and
  `go mod tidy` (no diff allowed), vet, the whole Go
  testsuite (evcc's and the fork's), the race detector on the fork's packages (`core/lm`, `core/peak`,
  `core/metrics`, `core/circuit`, `core/loadpoint`, `core`, `server`,
  `util/logstash`, and the fork's tests in `charger` and `tariff`),
  the ui checks (format, lint, types, i18n, vitest, build) and a shuffled run
  that reports but does not block. On pull requests the job *Commit guard*
  (`.github/commit-guard/guard.sh`, selftest `guard-selftest.sh`) fails for an
  author other than the fork's owner and for issue numbers, evcc's organisation
  name with a slash or links to its repository in commit messages (first
  parent only), PR title or PR body; "evcc PR 123" in plain text passes. The
  local git hooks of the working folder use the same rule with their own script.
- `custom-image.yml` builds an add-on image from a tag only after these passed.
  All three fork workflows use actions at pinned commits (same versions as
  evcc's own workflows, comment with the tag); the image build checks out without
  stored credentials.
- `upstream-check.yml` daily at noon (10:00 UTC): fetches evcc's release tags
  read only and runs the review `.github/upstream-check/review.mjs` into the
  issue *evcc-Update-Check* for the newest release: a) the commits by area and
  the evcc files with fork hooks that changed, b) fork features evcc may now
  have itself (evcc PRs the fork waits for, names of the feature in evcc's
  added code, listed in `watch.json`; hints that need a review), c) each
  conflicting file with the evcc commit causing it (found with
  `git merge-tree`, commit by commit), d) the PRs to open. Without conflicts
  the merge is built and tested. It opens no PR. Never writes to evcc's repository; issue numbers
  in evcc's subjects become plain text ("evcc PR" and the number). The test output goes through
  `.github/upstream-check/clean-report.sh` (module path, organisation name,
  links); a line that still refers to evcc's repository is replaced by
  `[entfernt]` with a warning, the report is always posted (a red test is never
  lost). `clean-report-test.sh` runs in `fork-tests.yml`.

**Locally** the Go tests run in WSL (no Windows firewall prompts), the ui checks
in a checkout with `node_modules`. Live checks of a build with a simulated Home
Assistant and the ui checks with headless Edge stay local, as GitHub cannot
reach the test instances.
