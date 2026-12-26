// What battery grid charging goes by, see core/site_lm_grid_mode.go: evcc's price
// limit (dynamic tariff), the soc thresholds of the fork, or both (default).
export type GridChargeMode = "both" | "soc" | "price";

const MODES: GridChargeMode[] = ["both", "soc", "price"];

// the mode as published, anything unknown or missing reads as both
export function gridChargeMode(raw?: string | null): GridChargeMode {
  return MODES.find((m) => m === raw) ?? "both";
}

// The modes the select offers. Price needs a dynamic tariff; a price already
// stored stays in the list, so the select can show it.
export function gridChargeModeOptions(
  smartCostAvailable: boolean,
  current: GridChargeMode
): { value: GridChargeMode }[] {
  return MODES.filter((m) => m !== "price" || smartCostAvailable || current === "price").map(
    (value) => ({ value })
  );
}

// evcc's price card (visible with a dynamic tariff or a limit set) is hidden for soc
// only, unless a limit is still set: it stays visible so it can be removed
export function priceCardVisible(
  evccVisible: boolean,
  raw?: string | null,
  limitSet = false
): boolean {
  return evccVisible && (gridChargeMode(raw) !== "soc" || limitSet);
}

// the card of the soc thresholds is hidden for price only, unless the switch is on
// (set through the api): it stays visible so it can be turned off
export function socCardVisible(raw?: string | null, socEnabled = false): boolean {
  return gridChargeMode(raw) !== "price" || socEnabled;
}

// price only: one-time charging stays reachable as a card of its own, otherwise
// it is part of the soc card
export function onceCardVisible(raw?: string | null): boolean {
  return gridChargeMode(raw) === "price";
}

// With peak shaving on, soc-based grid charging serves to refill the reserve. A
// stop above the reserve charges energy the house draws down to the reserve
// again, losses only: the soc card shows a note.
export function socStopAboveReserve(
  socEnabled: boolean,
  peakShaving: boolean,
  reserve: number,
  stop: number
): boolean {
  return socEnabled && peakShaving && reserve > 0 && stop > reserve;
}

// the smallest grid charge setpoint in W, minGridChargePower in core/site_lm.go
export const MIN_GRID_CHARGE_POWER = 500;

// With a charge power entity evcc writes no setpoint below the minimum: a battery set to
// charge with less never charges from the grid, the setting shows a note.
export function chargePowerTooLow(entitySet: boolean, power: number): boolean {
  return entitySet && power > 0 && power < MIN_GRID_CHARGE_POWER;
}

// Why grid charging is asked for and does not run, see core/site_lm_grid_blocked.go
export type GridChargeBlockReason = "optimizer" | "soc" | "meter" | "peak" | "setup" | "circuit";

export interface GridChargeBlocked {
  soc: boolean;
  reason: GridChargeBlockReason | "";
  until?: string | null;
}

// the text of the reason, with the end of the hold-off if there is one
export function gridChargeBlockedKey({ reason, until }: GridChargeBlocked): string {
  return `battery.socGridCharge.blocked.${reason}${until ? "Until" : ""}`;
}
