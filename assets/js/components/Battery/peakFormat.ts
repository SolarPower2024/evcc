import { defineComponent } from "vue";
import formatter from "@/mixins/formatter";
import { makeFmt } from "./peakStatus";

// Custom extension: translation and number formats shared by the parts of the
// peak status dialog, the pure functions of peakStatus.ts take both
export default defineComponent({
  mixins: [formatter],
  computed: {
    fmt() {
      return makeFmt(
        (watt: number) => this.fmtW(watt),
        (percent: number) => this.fmtPercentage(percent),
        (watt: number) => this.fmtW(watt, this.POWER_UNIT.KW, false)
      );
    },
  },
  methods: {
    tr(key: string, params?: Record<string, unknown>): string {
      return this.$t(key, params as Record<string, string>);
    },
  },
});
