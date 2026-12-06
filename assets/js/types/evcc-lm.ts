// Custom extension: the types of this fork's state and config fields, kept out
// of evcc.ts so upstream changes there merge without conflicts. evcc.ts extends
// State and ConfigLoadpoint with them and re-exports everything.

// a load taking part in load management, see core/site_lm.go
export interface LmPriority {
  /** Config name, e.g. db:3, or "battery". */
  name: string;
  /** Loadpoint title, empty for the battery. */
  title: string;
  /** Shed priority 0-10, lower is shed first. */
  priority: number;
  battery?: boolean;
}

// advanced load management settings, see core/site_lm_advanced.go
export interface LmHomeProfile {
  /** File name of the upload. */
  name: string;
  /** Time of the upload. */
  uploaded: string;
  /** Months the file gave, 1..12, the others take the nearest. */
  months: number[];
  /** Average kWh per day by month. */
  daily: number[];
}

export interface LmAdvanced {
  /** Battery grid charge hold-off in minutes. */
  holdOff: number;
  /** Unserved demand expiry in minutes. */
  timeout: number;
  /** Battery phases for current accounting. */
  phases: number;
  /** Minute of the quarter hour from which the peak budget no longer grows. */
  peakFreeze: number;
  /** Home consumption forecast: 0 evcc, 1 per weekday, 2 from the uploaded load profile. */
  homeForecast?: number;
  /** Hours the optimizer may take to reach the stop soc of soc-based grid charging. */
  gridChargeWindow: number;
  /** Home Assistant entity the optimizer's planned grid export is written to, empty = off. */
  exportForecastEntity?: string;
  /** The battery's circuit has a current limit and the battery phases are not set: no grid charging. */
  phasesMissing?: boolean;
}

// a battery profile, see core/lm/profile. Values left out are not changed.
export interface LmProfile {
  id: string;
  name: string;
  icon?: string;
  gridCharge?: boolean;
  gridChargeStart?: number;
  gridChargeStop?: number;
  prioritySoc?: number;
  bufferSoc?: number;
  bufferStartSoc?: number;
  dischargeControl?: boolean;
  peakShaving?: boolean;
  peakReserve?: number;
  /** In W. */
  peakLimit?: number;
  /** Solar share in % by loadpoint name. */
  solarShare?: Record<string, number>;
}

// one month of peak statistics, see core/site_peak_stats.go
export interface PeakMonth {
  /** YYYY-MM */
  month: string;
  /** Highest quarter hour average of the grid draw in W. */
  peak: number;
  peakAt: string;
  /** The same without the battery. */
  demand: number;
  demandAt: string;
  /** Peaks the battery covered. */
  interventions: number;
  /** W, the highest limit set by hand in the month, absent = none. */
  baseline?: number;
}

export interface PeakTariffMonth {
  /** YYYY-MM */
  month: string;
  /** kW billed. */
  billed: number;
  /** Capacity cost of the month with the battery. */
  cost: number;
  /** The same without the battery. */
  costWithout: number;
  /** W, the month's highest limit set by hand, 0 = none. */
  baseline: number;
  /** What the battery saved above the baseline, negative when grid charging raised the peak above it. */
  saving: number;
}

export interface PeakTariff {
  /** Per kW and year up to the threshold, 0 = off. */
  price: number;
  threshold: number;
  priceAbove: number;
  agreed: number;
  minShare: number;
  minimum: number;
  months: PeakTariffMonth[];
}

// load management overview, see core/site_lm_status.go
export interface LmLoadStatus {
  name: string;
  title: string;
  battery?: boolean;
  priority: number;
  /** Protected by the shed guard. */
  protected?: boolean;
  /** Drawn now in W. */
  power: number;
  state: "running" | "throttled" | "shed" | "waiting" | "paused" | "off";
  /** Asked for in W. */
  requested?: number;
  /** Allowed in W. */
  allowed?: number;
  /** Shed or paused until. */
  until?: string;
  /** The optimizer decides this load, load management limits it. */
  optimizer?: boolean;
}

export interface LmEvent {
  at: string;
  type:
    | "shed"
    | "resumed"
    | "throttled"
    | "gridChargePaused"
    | "gridChargeDenied"
    | "peak"
    | "notFollowing"
    | "peakEnd"
    | "reserveBelow"
    | "reserveAbove"
    | "batteryMode"
    | "peakSwitch"
    | "meter"
    | "storage";
  load?: string;
  a: number;
  b: number;
}

/** What peak shaving does with the battery, see core/site_peak_status.go. */
export type PeakState =
  | "off"
  | "storage"
  | "meter"
  | "gridCharge"
  | "gridDischarge"
  | "holdShaving"
  | "hold"
  | "shaving"
  | "saving"
  | "free";

export interface PeakStatus {
  /** Empty = peak shaving is not set up. */
  state: PeakState | "";
  type?: "byd" | "marstek";
  soc: number;
  /** Reserve in %. */
  reserve: number;
  /** Soc from which the battery is free again (hysteresis, byd only). */
  freeAt?: number;
  /** Peak limit in W. */
  limit: number;
  /** Grid power in W. */
  grid: number;
  /** Grid power plus battery power in W. */
  house: number;
  /** Battery power in W, + discharging. */
  battery: number;
  /** Discharge power evcc passes on in W. */
  setpoint: number;
  /** The discharge is limited to the setpoint. */
  limited: boolean;
  /** evcc holds the battery. */
  held: boolean;
  chargePower?: number;
  batteryMode: string;
  storageOk: boolean;
  storageHint?: "noSoc" | "modeStuck";
  window?: { avg: number; allowed: number; start: string; end: string };
  month?: { peak: number; peakAt: string; interventions: number };
}

export interface LmStatus {
  loads: LmLoadStatus[];
  /** Newest first. */
  events: LmEvent[];
}

/** The fixed chart colors that can be set, see ui/colors_chart.go. */
export type ChartColorKey = "pv" | "battery" | "grid" | "export" | "gridCharge" | "eeg";

export interface ChartColorEntry {
  key: ChartColorKey;
  color: string;
}

/** The energy community (EEG), see core/site_eeg.go. Prices in currency per kWh, null = not set. */
export interface EegState {
  importEntity: string;
  importPrice: number | null;
  exportEntity: string;
  exportPrice: number | null;
  /** Home Assistant entity with the mixed price per kWh of the home battery's energy, empty = off. */
  batteryPriceEntity?: string;
  /** Its current value in currency per kWh, null = no value. */
  batteryPrice?: number | null;
}

/** What the optimizer plans the export with, see core/site_optimizer_eeg.go. */
export interface EegOptimizerFeedIn {
  /** Share of the export that is EEG, 0 to 1, on average. */
  share: number;
  /** EEG price, currency per kWh. */
  eegPrice: number;
  /** Mean feed-in tariff of the plan, currency per kWh. */
  feedInPrice: number;
}

/** State fields added by this fork. */
export interface LmState {
  /** Snow on pv: the optimizer plans without solar yield, see core/site_snow.go. */
  snowCover?: boolean;
  /** Snow on pv was turned on by the detection from the weather, see core/site_snow_auto.go. */
  snowCoverAuto?: boolean;
  /** The detection of snow on pv from the weather is switched off (default: on). */
  snowAutoOff?: boolean;
  /** An Open-Meteo solar forecast gives the location for the detection. */
  snowAutoAvailable?: boolean;
  /** The gap after a restart is filled automatically, default on, see core/site_gapfill.go. */
  gapFillAuto?: boolean;
  /** Soc-based grid charging of the home battery is enabled. */
  batterySocGridCharge?: boolean;
  /** Soc in % at or below which soc-based grid charging starts. */
  batterySocGridChargeStart?: number;
  /** Soc in % at or above which soc-based grid charging stops. */
  batterySocGridChargeStop?: number;
  /** What grid charging goes by: soc thresholds, evcc price limit or both (default), see core/site_lm_grid_mode.go. */
  batteryGridChargeMode?: "both" | "soc" | "price";
  /** One-time grid charging up to target soc, right away or by until. */
  batteryGridChargeOnce?: {
    target: number;
    until?: string | null;
    active?: boolean;
    last?: number;
  };
  /** Battery peak shaving is enabled. */
  peakShaving?: boolean;
  /** Grid peak limit in W the battery reserve is used to stay below. */
  peakShavingLimit?: number;
  /** Soc in % below which the battery is reserved for demand peaks. */
  peakShavingReserve?: number;
  /** Assumed grid charge power in W entered by the user, 0 = derived. */
  peakShavingChargePower?: number;
  /** Grid charge power in W actually used by the peak check, 0 = not determinable. */
  peakShavingChargePowerEffective?: number;
  /** Where the effective charge power came from: setting, meter or unknown. */
  peakShavingChargePowerSource?: string;
  /** Battery reserve is currently being held for peaks. */
  peakShavingActive?: boolean;
  /** Battery power in W currently requested by peak shaving, or the free-discharge signal. */
  peakShavingPower?: number;
  /** Circuit the battery draws from, links it into load management. */
  peakShavingCircuit?: string;
  /** Battery type: marstek drives Omnibattery and switches it to manual control while grid charging, byd drives the integration evcc Peak Fronius. Its scripts of the battery modes set the request of the integration. */
  peakShavingBatteryType?: "byd" | "marstek";
  /** Home Assistant switch of the manual control (marstek). */
  peakShavingManualEntity?: string;
  /** Home Assistant select of the forced mode None, Charge, Discharge (marstek). */
  peakShavingModeEntity?: string;
  /** Home Assistant switch of the peak shaving controller (Omnibattery, evcc Peak Fronius). */
  peakShavingProtSwitch?: string;
  /** Home Assistant number entity of its limit, receives the allowed grid power. */
  peakShavingProtLimit?: string;
  /** Home Assistant number entity of its soc threshold, receives the reserve. */
  peakShavingProtSoc?: string;
  /** Forced mode evcc holds on a marstek battery, empty = not controlling. */
  peakShavingManual?: "" | "None" | "Charge" | "Discharge";
  /** Average grid power in W of the running 15 minute metering window. */
  peakShavingWindowAvg?: number;
  /** Grid power that keeps the window's average at the limit, in W. */
  peakShavingAllowed?: number;
  /** End of the running 15 minute window. */
  peakShavingWindowEnd?: string;
  /** Where the window's energy comes from. */
  peakShavingSource?: "circuit" | "meter" | "power";
  /** Home Assistant grid import counter, used when the grid meter has none. */
  /** Monthly peak statistics, newest first. */
  peakMonths?: PeakMonth[];
  /** Capacity tariff with each month's cost with and without the battery, a zero price is off. */
  peakTariff?: PeakTariff;
  /** Battery capacity and efficiency learned from the stored slots. */
  batteryIdent?: {
    use: boolean;
    updated: string;
    batteries: {
      name: string;
      title: string;
      /** kWh, datasheet */
      configured: number;
      /** kWh measured, 0 = not yet */
      capacity: number;
      /** round trip 0..1, 0 = not yet */
      efficiency: number;
      charges: number;
      discharges: number;
      valid: boolean;
    }[];
  };
  /** Home Assistant number entity receiving the grid charge power, empty = on/off charging. */
  peakShavingChargeEntity?: string;
  /** Grid charge power in W currently written to that entity, 0 = not charging. */
  peakShavingChargeSetpoint?: number;
  /** Loads taking part in load management with their shed priority, lower is shed first. */
  lmPriorities?: LmPriority[];
  /** Minutes a protected loadpoint stays off after load management shed it, 0 = off. */
  lmShedGuard?: number;
  /** Config names of the loadpoints the shed guard protects. */
  lmShedProtected?: string[];
  /** Advanced load management settings in effect. */
  lmAdvanced?: LmAdvanced;
  /** Uploaded load profile for the home consumption forecast, null = none. */
  lmHomeProfile?: LmHomeProfile | null;
  /** Colors set for the fixed chart colors, none = the standard. */
  chartColors?: ChartColorEntry[];
  /** The energy community (EEG): counter and price of the import and the export, a pair counts with both. */
  eeg?: EegState;
  /** The optimizer plans the export at a blended price, null while it does not. */
  eegOptimizerFeedIn?: EegOptimizerFeedIn | null;
  /** Load management overview, only while circuits are configured. */
  lmStatus?: LmStatus;
  /** What peak shaving does with the battery, shown in the dialog of the battery page. */
  peakStatus?: PeakStatus;
  /** Battery profiles. */
  lmProfiles?: LmProfile[];
  /** Id of the profile applied last, empty = none. */
  lmProfileActive?: string;
  /** Loadpoints a profile can set the solar share of, heating devices left out. */
  lmProfileWallboxes?: { name: string; title: string; solarShare: number }[];
}

/** Loadpoint config fields added by this fork, see core/loadpoint/config_custom.go. */
export interface LmConfigLoadpoint {
  minCurrent1p?: number; // 1p current limits, 0/empty = minCurrent
  maxCurrent1p?: number; // 1p current limits, 0/empty = maxCurrent
  phaseScale3pDelay?: number; // ns before scaling up, 0/empty = enable delay
  phaseScale1pDelay?: number; // ns before scaling down, 0/empty = disable delay
}

/** A file of the log folder, see util/logstash/file_list_custom.go. */
export interface LogFileEntry {
  name: string;
  /** YYYY-MM-DD */
  day: string;
  /** Bytes. */
  size: number;
  /** Packed, a day before. */
  gz: boolean;
  /** The file being written now, none while the log file is off. */
  current: boolean;
}

/** Log file setting and state, see core/site_logfile.go. */
export interface LogFileState {
  enabled: boolean;
  /** Level of the file: error, warn, info, debug or trace. */
  level: string;
  /** Days the files are kept. */
  days: number;
  /** Folder of the files, set by evcc. */
  dir: string;
  files: number;
  /** Bytes of all files. */
  size: number;
  /** The files of the folder, newest first. */
  list: LogFileEntry[];
  /** Why the file is off, empty = none. */
  error?: string;
}

/** The feed-in a deletion of a time range removes, see Konfiguration → System → Debug. */
export interface FeedInSummary {
  /** kWh */
  energy: number;
  /** In the configured currency. */
  revenue: number;
}

/** The feed-in of a time range before and after a recalculation from the energy balance, see Konfiguration → System → Debug. */
export interface FeedInRecalcSummary {
  /** kWh */
  oldEnergy: number;
  /** kWh */
  newEnergy: number;
  /** In the configured currency. */
  oldRevenue: number;
  /** In the configured currency. */
  newRevenue: number;
  /** Quarter hours without home consumption, left as stored. */
  skipped: number;
}

/** The energy of a group spread over a gap, see Konfiguration → System → Debug. */
export interface GapEnergy {
  group: string;
  /** kWh, draw or production */
  energy: number;
  /** kWh, feed-in or discharge */
  returnEnergy: number;
}

/** A gap of the statistics: missing quarter hours from start on, up to the catch-up slot. */
export interface Gap {
  /** RFC 3339 */
  start: string;
  /** Missing quarter hours. */
  slots: number;
  groups: GapEnergy[];
}

/** The gaps of a time range, see core/metrics/gap_fill_custom.go. */
export interface GapFillSummary {
  gaps: Gap[];
}

/** What can be handed back to evcc custom, see Konfiguration → System → Debug (test version). */
export type DevTransferItem = "sessions" | "energy" | "peak" | "devices" | "settings";

/** The last give back of a test version, stored in the real database. */
export interface DevTransferApplied {
  /** RFC 3339 */
  at: string;
  items: DevTransferItem[];
}

/** State of the data exchange between evcc custom and the test version. */
export interface DevTransferStatus {
  /** Only the test version has it. */
  enabled: boolean;
  livePath?: string;
  /** RFC 3339, last change of the real database. */
  liveChanged?: string;
  /** The real database was not found. */
  notFound?: boolean;
  /** RFC 3339, start of the test time, set once data was taken over. */
  since?: string;
  outdated?: boolean;
  /** How the test version restarts after the take over. */
  restart?: "supervisor" | "exit";
  applied?: DevTransferApplied;
}

/** The test time a give back would hand over. */
export interface DevTransferSummary {
  /** RFC 3339 */
  since: string;
  /** RFC 3339 */
  to: string;
  sessions: number;
  slots: number;
  months: number;
}

/** What a give back handed over. */
export interface DevTransferResult {
  sessions: number;
  slots: number;
  prices: number;
  months: number;
}

// Absences and trips of a vehicle, see core/lm/README.md (absences and trips)

export type LmTripOccasion = "work" | "shopping" | "leisure" | "trip" | "other";
export type LmTripSource = "sessions" | "range" | "fixed";

/** An entry as saved. Weekdays empty = once (start, end), else weekly (time, endTime). */
export interface LmTrip {
  id: number;
  occasion: LmTripOccasion;
  active: boolean;
  weekdays?: number[];
  tz?: string;
  time?: string;
  endTime?: string;
  start?: string;
  end?: string;
  km?: number;
  roundTrip: boolean;
  percent?: number;
  arrivalSoc?: number;
  skipDate?: string;
}

export interface LmTripWindow {
  start: string;
  end: string;
}

/** An entry with what it comes to. */
export interface LmTripView extends LmTrip {
  need: number;
  needKnown: boolean;
  reserve: number;
  goal: number;
  next?: LmTripWindow;
  nextDepart?: string;
  skipped?: boolean;
}

export interface LmTripsState {
  trips: LmTripView[];
  source: LmTripSource;
  consumption: number;
  kmPerPercent: number;
  learned?: { kmPerPercent: number; drives: number };
  range?: number;
  reserve: number;
  windows: LmTripWindow[];
}

/** An entry in the optimizer's details. */
export interface LmTripDetail {
  occasion: LmTripOccasion;
  depart: string;
  return: string;
  km?: number;
  percent: number;
  reserve: number;
  goal: number;
}

export interface LmTripsDetail {
  entries: LmTripDetail[];
  raised?: number;
}
