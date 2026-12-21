// The gap fill of Konfiguration → System → Debug (DebugModal.vue): the preview lists
// each gap with the energy spread per group, see core/metrics/gap_fill_custom.go.
import type { GapEnergy } from "@/types/evcc-lm";

/** The order of the groups in a preview: sources first, the home last. */
const GROUP_ORDER = ["grid", "pv", "battery", "eeg", "loadpoint", "meter", "consumer", "home"];

/** Groups with two directions: draw and feed-in, charge and discharge. */
const BOTH_DIRECTIONS = ["grid", "battery", "eeg"];

const SLOT_SECONDS = 15 * 60;

/** The groups in the order of the preview, unknown ones last by name. */
export function sortGapGroups(groups: GapEnergy[]): GapEnergy[] {
  const rank = (g: string) => {
    const i = GROUP_ORDER.indexOf(g);
    return i === -1 ? GROUP_ORDER.length : i;
  };
  return [...groups].sort(
    (a, b) => rank(a.group) - rank(b.group) || a.group.localeCompare(b.group)
  );
}

/** Whether the energy of the group has a second direction to show. */
export function hasBothDirections(group: string): boolean {
  return BOTH_DIRECTIONS.includes(group);
}

/** Whether the group has a text of its own. */
export function isKnownGapGroup(group: string): boolean {
  return GROUP_ORDER.includes(group);
}

/** The length of a gap of the given number of missing quarter hours, in seconds. */
export function gapSeconds(slots: number): number {
  return slots * SLOT_SECONDS;
}

/** Without a login (e.g. the add-on's ingress frame, which holds no cookie) the request cannot succeed: say so before sending it. */
export function loginMissing(loggedIn: boolean, authDisabled: boolean): boolean {
  return !authDisabled && !loggedIn;
}

export type GapFillAnswer = "password" | "error" | "ok";

/** What an answer of the api means; any 200 is a success, whatever the login looks like now. */
export function gapFillAnswer(status: number): GapFillAnswer {
  if (status === 401 || status === 403) return "password";
  if (status >= 400) return "error";
  return "ok";
}
