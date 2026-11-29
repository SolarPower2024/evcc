import { describe, expect, test } from "vite-plus/test";
import {
  eegActive,
  eegBattery,
  eegBatteryStatus,
  eegConfigured,
  eegFeedInPercent,
  eegPairStatus,
  eegPairValid,
  eegPriceFromInput,
  eegPriceInputValid,
  eegPriceToInput,
} from "./eeg";

const empty = { importEntity: "", importPrice: null, exportEntity: "", exportPrice: null };

describe("eeg pairs", () => {
  test("a pair needs counter and price, 0 is a price", () => {
    expect(eegPairStatus(undefined, "import")).toBe("none");
    expect(eegPairStatus(empty, "export")).toBe("none");
    expect(eegPairStatus({ ...empty, importEntity: "sensor.a" }, "import")).toBe("incomplete");
    expect(eegPairStatus({ ...empty, importPrice: 0.14 }, "import")).toBe("incomplete");
    expect(eegPairStatus({ ...empty, importEntity: "sensor.a", importPrice: 0 }, "import")).toBe(
      "set"
    );
  });

  test("the sides are separate", () => {
    const eeg = { ...empty, exportEntity: "sensor.x", exportPrice: 0.08 };
    expect(eegActive(eeg, "export")).toBe(true);
    expect(eegActive(eeg, "import")).toBe(false);
    expect(eegConfigured(eeg)).toBe(true);
    expect(eegConfigured(empty)).toBe(false);
    expect(eegConfigured({ ...empty, importPrice: 0.1 })).toBe(true);
  });

  test("valid when both or none", () => {
    expect(eegPairValid("", null)).toBe(true);
    expect(eegPairValid("sensor.a", 0)).toBe(true);
    expect(eegPairValid("sensor.a", null)).toBe(false);
    expect(eegPairValid(" ", 0.1)).toBe(false);
  });
});

describe("eeg price input", () => {
  test("ct to currency and back", () => {
    expect(eegPriceFromInput("14", 100)).toBe(0.14);
    expect(eegPriceFromInput("8,2", 100)).toBe(0.082);
    expect(eegPriceFromInput("0", 100)).toBe(0);
    expect(eegPriceFromInput("", 100)).toBeNull();
    expect(eegPriceFromInput("-1", 100)).toBeNull();
    expect(eegPriceToInput(0.14, 100)).toBe("14");
    expect(eegPriceToInput(0.082, 100)).toBe("8.2");
    expect(eegPriceToInput(null, 100)).toBe("");
    expect(eegPriceToInput(0.1, 1)).toBe("0.1");
  });

  test("validity", () => {
    expect(eegPriceInputValid("")).toBe(true);
    expect(eegPriceInputValid("0")).toBe(true);
    expect(eegPriceInputValid("x")).toBe(false);
    expect(eegPriceInputValid("-2")).toBe(false);
  });
});

describe("battery price and optimizer note", () => {
  test("the battery price is its own entry, it needs no pair", () => {
    expect(eegBatteryStatus(undefined)).toBe("none");
    expect(eegBatteryStatus(empty)).toBe("none");
    expect(eegBatteryStatus({ ...empty, batteryPriceEntity: "sensor.mix" })).toBe("noValue");
    expect(
      eegBatteryStatus({ ...empty, batteryPriceEntity: "sensor.mix", batteryPrice: 0.048 })
    ).toBe("set");
    expect(eegBatteryStatus({ ...empty, batteryPriceEntity: "sensor.mix", batteryPrice: 0 })).toBe(
      "set"
    );
    expect(eegBattery({ ...empty, batteryPriceEntity: "sensor.mix", batteryPrice: 0.048 })).toEqual(
      {
        entity: "sensor.mix",
        price: 0.048,
      }
    );
    // the card shows with the battery price alone
    expect(eegConfigured({ ...empty, batteryPriceEntity: "sensor.mix" })).toBe(true);
    expect(eegConfigured(empty)).toBe(false);
  });

  test("percent of the export, rest to 100", () => {
    expect(eegFeedInPercent(0.75)).toEqual({ eeg: 75, rest: 25 });
    expect(eegFeedInPercent(0)).toEqual({ eeg: 0, rest: 100 });
    expect(eegFeedInPercent(1)).toEqual({ eeg: 100, rest: 0 });
    expect(eegFeedInPercent(0.666)).toEqual({ eeg: 67, rest: 33 });
    expect(eegFeedInPercent(1.2)).toEqual({ eeg: 100, rest: 0 });
  });
});
