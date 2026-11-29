import { describe, expect, test } from "vite-plus/test";
import {
  eegActive,
  eegConfigured,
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
