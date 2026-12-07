<template>
	<div class="col-6 col-lg-3 mb-3" data-testid="vehicle-trips">
		<div class="small text-uppercase evcc-gray text-truncate">{{ $t("trips.fieldTitle") }}</div>
		<a
			href="#"
			class="d-block text-decoration-underline text-primary"
			data-testid="vehicle-trips-open"
			@click.prevent="open"
		>
			{{ state ? $t("trips.entries", state.trips.length) : "…" }}
		</a>
		<div v-if="days" class="small evcc-gray text-truncate">{{ days }}</div>
	</div>
	<div class="col-6 col-lg-3 mb-3" data-testid="vehicle-trip-source">
		<div class="small text-uppercase evcc-gray text-truncate">
			{{ $t("trips.source.field") }}
		</div>
		<CustomSelect
			:id="`vehicleSettings-${vehicleName}-tripSource`"
			inline
			:options="sourceOptions"
			:selected="source"
			:ariaLabel="$t('trips.source.label')"
			data-testid="vehicle-trip-source-select"
			@change="changeSource"
		>
			<span class="text-decoration-underline text-primary">
				{{ $t(`trips.source.${source}`) }}
			</span>
		</CustomSelect>
		<div v-if="source === 'fixed'" class="d-flex align-items-center gap-1 mt-1">
			<input
				v-model="consumption"
				type="text"
				inputmode="decimal"
				class="form-control form-control-sm text-end px-1 flex-shrink-0 consumption"
				data-testid="vehicle-trip-consumption"
				:aria-label="$t('trips.source.consumption')"
				@change="saveSource"
			/>
			<span class="small lh-sm">kWh/100 {{ unit }}</span>
		</div>
		<div class="small evcc-gray" data-testid="vehicle-trip-source-info">{{ info }}</div>
	</div>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import api from "@/api";
import formatter from "@/mixins/formatter";
import CustomSelect from "../Helper/CustomSelect.vue";
import { distanceUnit, distanceValue } from "@/units";
import { SOURCES } from "@/utils/lmTrips";
import { openTripsModal } from "@/utils/lmTripsModal";
import type { SelectOption } from "@/types/evcc";
import type { LmTripSource, LmTripsState } from "@/types/evcc-lm";

// Custom extension: two fields of a vehicle in the vehicle settings: its absences and trips (opens
// their window) and where km become battery percent, see core/lm/README.md (absences and trips)
export default defineComponent({
	name: "LmVehicleTripFields",
	components: { CustomSelect },
	mixins: [formatter],
	props: {
		vehicleName: { type: String, required: true },
		vehicleTitle: { type: String, default: "" },
	},
	data() {
		return {
			state: null as LmTripsState | null,
			source: "sessions" as LmTripSource,
			consumption: undefined as number | string | undefined,
			request: 0,
		};
	},
	computed: {
		unit(): string {
			return distanceUnit();
		},
		sourceOptions(): SelectOption<string>[] {
			return SOURCES.map((s) => ({ value: s, name: this.$t(`trips.source.${s}`) }));
		},
		days(): string {
			const trips = (this.state?.trips || []).filter((t) => t.active);
			const parts = trips.map((t) =>
				t.weekdays?.length ? this.fmtWeekdaysRange(t.weekdays) : this.$t("trips.once")
			);
			return [...new Set(parts)].join(", ");
		},
		// km per percent of the chosen source, or why there is none
		info(): string {
			const s = this.state;
			if (!s) return "";
			const value = (v: number) => `${this.fmtNumber(distanceValue(v), 1)} ${this.unit}`;
			if (this.source === "sessions") {
				return s.learned
					? this.$t("trips.source.learned", {
							value: value(s.learned.kmPerPercent),
							drives: s.learned.drives,
						})
					: this.$t("trips.source.learnedNone");
			}
			if (s.kmPerPercent > 0)
				return this.$t("trips.source.per", { value: value(s.kmPerPercent) });
			return this.$t(`trips.source.${this.source === "range" ? "rangeNone" : "fixedNone"}`);
		},
	},
	watch: {
		vehicleName: {
			immediate: true,
			handler() {
				this.load();
			},
		},
	},
	methods: {
		url(path: string): string {
			return `vehicles/${encodeURIComponent(this.vehicleName)}/${path}`;
		},
		apply(state: LmTripsState): void {
			this.state = state;
			this.source = state.source;
			this.consumption = state.consumption || undefined;
		},
		async load(): Promise<void> {
			const request = ++this.request;
			try {
				const res = await api.get(this.url("trips"));
				if (request === this.request) this.apply(res.data as LmTripsState);
			} catch (e) {
				console.error(e);
			}
		},
		changeSource(event: Event): void {
			this.source = (event.target as HTMLSelectElement).value as LmTripSource;
			this.saveSource();
		},
		async saveSource(): Promise<void> {
			// a consumption that is not a number from 0 to 100 is not sent: the stored one stays
			const value = Number(String(this.consumption ?? "").replace(",", "."));
			if (this.source === "fixed" && (Number.isNaN(value) || value < 0 || value > 100)) {
				this.consumption = this.state?.consumption || undefined;
				return;
			}
			const request = ++this.request;
			try {
				const res = await api.post(this.url("tripsource"), {
					source: this.source,
					consumption: this.source === "fixed" ? value : this.state?.consumption || 0,
				});
				if (request === this.request) this.apply(res.data as LmTripsState);
			} catch (e) {
				console.error(e);
				await this.load();
			}
		},
		open(): void {
			openTripsModal(this.vehicleName, this.vehicleTitle, "vehicleSettingsModal");
		},
	},
});
</script>

<style scoped>
.consumption {
	max-width: 3rem;
}
</style>
