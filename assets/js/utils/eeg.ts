// Custom extension: the energy community (EEG), see core/site_eeg.go. Two pairs
// of Home Assistant counter and price, import and export. A pair counts only
// with both, with one of them alone evcc calculates as without the community.
import type { EegState } from "@/types/evcc-lm";

export type EegSide = "import" | "export";

export type EegPairStatus = "set" | "none" | "incomplete";

/** Entity and price of one side, as the state carries them. */
export function eegPair(eeg: EegState | undefined, side: EegSide) {
  const entity = (side === "import" ? eeg?.importEntity : eeg?.exportEntity) || "";
  const price = (side === "import" ? eeg?.importPrice : eeg?.exportPrice) ?? null;
  return { entity, price };
}

/** A pair counts with counter and price, 0 is a price. */
export function eegPairStatus(eeg: EegState | undefined, side: EegSide): EegPairStatus {
  const { entity, price } = eegPair(eeg, side);
  if (entity && price !== null) return "set";
  if (!entity && price === null) return "none";
  return "incomplete";
}

/** Entity and current price of the home battery, price null = no value (feed-in tariff counts). */
export function eegBattery(eeg: EegState | undefined) {
  return { entity: eeg?.batteryPriceEntity || "", price: eeg?.batteryPrice ?? null };
}

/** The battery price is entered with an entity, it has a value or not (yet). */
export function eegBatteryStatus(eeg: EegState | undefined): "set" | "none" | "noValue" {
  const { entity, price } = eegBattery(eeg);
  if (!entity) return "none";
  return price === null ? "noValue" : "set";
}

/** Something is entered, a pair (complete or not) or the battery price: the card shows. */
export function eegConfigured(eeg: EegState | undefined): boolean {
  return (
    eegPairStatus(eeg, "import") !== "none" ||
    eegPairStatus(eeg, "export") !== "none" ||
    eegBatteryStatus(eeg) !== "none"
  );
}

/** The share of the export that is EEG in whole percent, and the rest. */
export function eegFeedInPercent(share: number): { eeg: number; rest: number } {
  const eeg = Math.min(100, Math.max(0, Math.round(share * 100)));
  return { eeg, rest: 100 - eeg };
}

/** The pair affects the calculation. */
export function eegActive(eeg: EegState | undefined, side: EegSide): boolean {
  return eegPairStatus(eeg, side) === "set";
}

/** Counter and price go together: both or none. */
export function eegPairValid(entity: string, price: number | null): boolean {
  return !!entity.trim() === (price !== null);
}

/** Price as typed in the currency subunit (ct), to currency per kWh. Empty = none. */
export function eegPriceFromInput(input: string | number | null, factor: number): number | null {
  if (input === null || input === "") return null;
  const v = typeof input === "number" ? input : Number(String(input).replace(",", "."));
  if (!Number.isFinite(v) || v < 0) return null;
  return Math.round((v / factor) * 1e6) / 1e6;
}

/** Price in currency per kWh to the input, in the currency subunit (ct). */
export function eegPriceToInput(price: number | null, factor: number): string {
  if (price === null) return "";
  return String(Math.round(price * factor * 1e4) / 1e4);
}

/** Whether the typed price is a number at least 0 (empty is fine, it is no price). */
export function eegPriceInputValid(input: string | number | null): boolean {
  if (input === null || input === "") return true;
  const v = typeof input === "number" ? input : Number(String(input).replace(",", "."));
  return Number.isFinite(v) && v >= 0;
}
