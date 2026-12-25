import { mount, config } from "@vue/test-utils";
import { beforeEach, describe, expect, test } from "vite-plus/test";
import store from "@/store";
import FastPeakHint from "./FastPeakHint.vue";

config.global.mocks["$i18n"] = { locale: "de-DE" };
config.global.mocks["$t"] = (key: string, params?: { limit: string }) => `${key} ${params?.limit}`;

const hint = (props: Record<string, unknown>) =>
  mount(FastPeakHint, { props }).find("[data-testid=fast-peak-hint]");

describe("fast mode peak hint", () => {
  beforeEach(() => {
    store.state.gridPeakBaseline = 9000;
    store.state.gridPeak = 5000;
  });

  test("names the limit a vehicle in fast mode lifts", () => {
    expect(hint({ mode: "now" }).text()).toBe("lmoverview.fastPeakHint 9,0 kW");
  });

  test("names the month's peak once it is higher", () => {
    store.state.gridPeak = 12090;
    expect(hint({ mode: "now" }).text()).toBe("lmoverview.fastPeakHint 12,1 kW");
  });

  test.each(["off", "smart", undefined])("nothing in mode %s", (mode) => {
    expect(hint({ mode }).exists()).toBe(false);
  });

  test("nothing for a heater or integrated device, they keep the limit", () => {
    expect(hint({ mode: "now", heating: true }).exists()).toBe(false);
    expect(hint({ mode: "now", integratedDevice: true }).exists()).toBe(false);
  });

  test.each([0, undefined])("nothing without a limit (%s)", (baseline) => {
    store.state.gridPeakBaseline = baseline;
    expect(hint({ mode: "now" }).exists()).toBe(false);
  });
});
