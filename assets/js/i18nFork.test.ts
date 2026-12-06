import { describe, expect, test } from "vite-plus/test";
import de from "../../i18n/de.json";
import en from "../../i18n/en.json";
import { FORK_TEXTS, forkTexts } from "./i18nFork";

describe("forkTexts", () => {
  test("puts the fork's wording into evcc's keys", () => {
    const out = forkTexts(de) as typeof de;
    expect(out.energy.group.consumer).toBe("Hausverbrauch");
    expect(out.energy.flow.home).toBe("Hausverbrauch");
    expect((forkTexts(en) as typeof en).energy.group.consumer).toBe("Home consumption");
  });

  test("leaves the input and other keys alone", () => {
    const out = forkTexts(de) as typeof de;
    expect(de.energy.group.consumer).toBe("Verbrauch");
    expect(out.energy.group.pv).toBe(de.energy.group.pv);
  });

  test("keeps evcc's text without the fork key", () => {
    const fr = { energy: { group: { consumer: "Consommation" } } };
    expect(forkTexts(fr)).toBe(fr);
  });

  // contract: every evcc key and every fork key still exists in de and en
  test.each(Object.entries(FORK_TEXTS))("%s exists", (key, forkKey) => {
    for (const messages of [de, en]) {
      const get = (k: string) =>
        k.split(".").reduce<any>((n, p) => (n ? n[p] : undefined), messages);
      expect(typeof get(key)).toBe("string");
      expect(typeof get(forkKey)).toBe("string");
    }
  });
});
