<template>
	<div data-testid="trips-settings">
		<hr class="my-4" />
		<h5 class="fw-bold fs-6 mb-3">{{ $t("trips.title") }}</h5>
		<template v-if="state">
			<TripEntry
				v-for="(trip, index) in state.trips"
				:key="trip.id"
				:trip="trip"
				:number="index + 1"
				:km-per-percent="state.kmPerPercent"
				:reserve="state.reserve"
				:form-id-prefix="formIdPrefix"
				@updated="updateTrip(index, $event)"
				@removed="removeTrip(index)"
				@skip="skipTrip(trip, $event)"
			/>
			<div class="d-flex align-items-center pb-4">
				<button
					type="button"
					class="d-flex btn btn-sm btn-outline-secondary border-0 align-items-center gap-2 evcc-gray add-trip"
					data-testid="trip-add"
					tabindex="0"
					@click="addTrip"
				>
					<shopicon-regular-plus size="s" class="flex-shrink-0"></shopicon-regular-plus>
					{{ $t("trips.add") }}
				</button>
			</div>
			<div class="row align-items-baseline" data-testid="trip-source">
				<label :for="`${formIdPrefix}-source`" class="col-form-label col-12 col-lg-3">
					{{ $t("trips.source.label") }}
				</label>
				<div class="col-12 col-lg-3 mb-2">
					<select
						:id="`${formIdPrefix}-source`"
						v-model="source"
						class="form-select mx-0"
						data-testid="trip-source-select"
						@change="saveSource"
					>
						<option v-for="s in sources" :key="s" :value="s">
							{{ $t(`trips.source.${s}`) }}
						</option>
					</select>
				</div>
				<div v-if="source === 'fixed'" class="col-12 col-lg-3 mb-2">
					<div class="input-group">
						<input
							v-model.number="consumption"
							type="number"
							min="0"
							max="100"
							step="0.1"
							class="form-control text-end"
							data-testid="trip-consumption"
							:aria-label="$t('trips.source.consumption')"
							@change="saveSource"
						/>
						<span class="input-group-text">kWh/100 {{ unit }}</span>
					</div>
				</div>
			</div>
			<p class="small text-muted mt-1" data-testid="trip-source-info">{{ sourceInfo }}</p>
		</template>
		<p v-else-if="failed" class="small text-warning">{{ $t("trips.loadFailed") }}</p>
	</div>
</template>

<script lang="ts">
import "@h2d2/shopicons/es/regular/plus";
import { defineComponent } from "vue";
import api from "@/api";
import formatter from "@/mixins/formatter";
import { distanceUnit, distanceValue } from "@/units";
import { SOURCES, newTrip } from "@/utils/lmTrips";
import TripEntry from "./TripEntry.vue";
import type { LmTrip, LmTripSource, LmTripView, LmTripWindow, LmTripsState } from "@/types/evcc-lm";

// the absences and trips of one vehicle: the entries and where km become battery percent,
// see core/lm/README.md (absences and trips). One component for the charging plan dialog and
// for the vehicle's dialog in the configuration.
export default defineComponent({
	name: "TripsSettings",
	components: { TripEntry },
	mixins: [formatter],
	props: {
		vehicleName: { type: String, required: true },
		formIdPrefix: { type: String, default: "trips" },
	},
	emits: ["windows"],
	data() {
		return {
			state: null as LmTripsState | null,
			failed: false,
			source: "sessions" as LmTripSource,
			consumption: undefined as number | undefined,
			sources: SOURCES,
			request: 0,
		};
	},
	computed: {
		unit(): string {
			return distanceUnit();
		},
		sourceInfo(): string {
			const s = this.state;
			if (!s) return "";
			// kilometres per percent in the user's unit
			const per = (v: number) => `${this.fmtNumber(distanceValue(v), 1)} ${this.unit}`;
			const parts: string[] = [];

			if (s.learned) {
				parts.push(
					this.$t("trips.source.learned", {
						value: per(s.learned.kmPerPercent),
						drives: s.learned.drives,
					})
				);
			} else if (this.source === "sessions") {
				parts.push(this.$t("trips.source.learnedNone"));
			}
			if (s.range) {
				parts.push(this.$t("trips.source.rangeValue", { value: per(s.range) }));
			} else if (this.source === "range") {
				parts.push(this.$t("trips.source.rangeNone"));
			}
			if (this.source === "fixed") {
				parts.push(
					s.kmPerPercent > 0
						? this.$t("trips.source.fixedValue", { value: per(s.kmPerPercent) })
						: this.$t("trips.source.fixedNone")
				);
			}
			if (s.kmPerPercent <= 0) {
				parts.push(this.$t("trips.source.missing"));
			}
			return parts.join(" ");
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
		url(path = ""): string {
			return `vehicles/${encodeURIComponent(this.vehicleName)}/${path}`;
		},
		apply(state: LmTripsState): void {
			this.state = state;
			this.source = state.source;
			this.consumption = state.consumption || undefined;
			this.$emit("windows", state.windows || ([] as LmTripWindow[]));
		},
		async load(): Promise<void> {
			const request = ++this.request;
			try {
				const res = await api.get(this.url("trips"));
				if (request === this.request) {
					this.failed = false;
					this.apply(res.data as LmTripsState);
				}
			} catch (e) {
				console.error(e);
				this.failed = true;
			}
		},
		async post(path: string, body?: unknown): Promise<void> {
			const request = ++this.request;
			try {
				const res = await api.post(this.url(path), body);
				if (request === this.request) this.apply(res.data as LmTripsState);
			} catch (e) {
				console.error(e);
				await this.load();
			}
		},
		// the list as saved: entries without what they come to
		plain(trips: LmTripView[]): LmTrip[] {
			return trips.map((t) => {
				const { need, needKnown, reserve, goal, next, nextDepart, skipped, ...rest } = t;
				void [need, needKnown, reserve, goal, next, nextDepart, skipped];
				return rest;
			});
		},
		async save(trips: LmTrip[]): Promise<void> {
			await this.post("trips", trips);
		},
		async addTrip(): Promise<void> {
			if (!this.state) return;
			await this.save([
				...this.plain(this.state.trips),
				newTrip(new Date(), this.timezone()),
			]);
		},
		async updateTrip(index: number, trip: LmTrip): Promise<void> {
			if (!this.state) return;
			const trips = this.plain(this.state.trips);
			trips.splice(index, 1, trip);
			await this.save(trips);
		},
		async removeTrip(index: number): Promise<void> {
			if (!this.state) return;
			const trips = this.plain(this.state.trips);
			trips.splice(index, 1);
			await this.save(trips);
		},
		async skipTrip(trip: LmTripView, skip: boolean): Promise<void> {
			const request = ++this.request;
			try {
				const url = this.url(`trips/${trip.id}/skip`);
				const res = skip ? await api.post(url) : await api.delete(url);
				if (request === this.request) this.apply(res.data as LmTripsState);
			} catch (e) {
				console.error(e);
				await this.load();
			}
		},
		async saveSource(): Promise<void> {
			await this.post("tripsource", {
				source: this.source,
				consumption:
					this.source === "fixed"
						? Number(this.consumption) || 0
						: this.state?.consumption || 0,
			});
		},
	},
});
</script>

<style scoped>
.add-trip {
	margin-left: -0.5rem;
}
</style>
