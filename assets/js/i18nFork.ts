// Custom extension: evcc texts the fork words differently. The fork's wording sits
// in its own keys (energy.forkText), the evcc keys stay untouched in the json files
// and get the fork's text when the messages are set, see assets/js/i18n.ts. A
// locale without the fork key keeps evcc's text.

// evcc key -> fork key
export const FORK_TEXTS: Record<string, string> = {
  // the house consumption without loadpoints (core/site.go homePower), not the total
  "energy.group.consumer": "energy.forkText.homeConsumption",
  "energy.flow.home": "energy.forkText.homeConsumption",
};

type Messages = Record<string, unknown>;

function lookup(messages: Messages, key: string): unknown {
  return key
    .split(".")
    .reduce<unknown>(
      (node, part) => (node && typeof node === "object" ? (node as Messages)[part] : undefined),
      messages
    );
}

/** The messages with the fork's wording in place of evcc's, the input unchanged. */
export function forkTexts<T>(messages: T): T {
  if (!messages || typeof messages !== "object") return messages;
  let out: Messages | undefined;
  for (const [key, forkKey] of Object.entries(FORK_TEXTS)) {
    const text = lookup(messages as Messages, forkKey);
    if (typeof text !== "string" || !text) continue;
    const path = key.split(".");
    const last = path.pop()!;
    out ||= structuredClone(messages as Messages);
    const parent = lookup(out, path.join(".")) as Messages | undefined;
    if (parent && typeof parent[last] === "string") parent[last] = text;
  }
  return (out ?? messages) as T;
}
