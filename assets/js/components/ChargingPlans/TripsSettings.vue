<template>
	<div data-testid="trips-settings">
		<template v-if="state">
			<p
				v-if="state.kmPerPercent <= 0"
				class="small evcc-gray"
				data-testid="trip-source-info"
			>
				{{ $t("trips.source.missing") }}
			</p>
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
			<div class="d-flex align-items-center">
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
		</template>
		<p v-else-if="failed" class="small text-warning">{{ $t("trips.loadFailed") }}</p>
	</div>
</template>

<script lang="ts">
import "@h2d2/shopicons/es/regular/plus";
import { defineComponent } from "vue";
import api from "@/api";
import formatter from "@/mixins/formatter";
import { newTrip, plainTrip } from "@/utils/lmTrips";
import TripEntry from "./TripEntry.vue";
import type { LmTrip, LmTripView, LmTripWindow, LmTripsState } from "@/types/evcc-lm";

// the entries of the absences and trips of one vehicle, in their own window (LmTripsModal);
// where km become battery percent is set in the vehicle settings (LmVehicleTripFields),
// see core/lm/README.md (absences and trips)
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
			request: 0,
		};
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
		async send(method: "post" | "delete", path: string, data?: LmTrip[]): Promise<void> {
			const request = ++this.request;
			try {
				const res = await api.request({ method, url: this.url(path), data });
				if (request === this.request) this.apply(res.data as LmTripsState);
			} catch (e) {
				console.error(e);
				await this.load();
			}
		},
		async save(trips: LmTrip[]): Promise<void> {
			await this.send("post", "trips", trips);
		},
		async addTrip(): Promise<void> {
			if (!this.state) return;
			await this.save([
				...this.state.trips.map(plainTrip),
				// the time zone of the instance, as evcc's plans
				newTrip(new Date()),
			]);
		},
		async updateTrip(index: number, trip: LmTrip): Promise<void> {
			if (!this.state) return;
			const trips = this.state.trips.map(plainTrip);
			trips.splice(index, 1, trip);
			await this.save(trips);
		},
		async removeTrip(index: number): Promise<void> {
			if (!this.state) return;
			const trips = this.state.trips.map(plainTrip);
			trips.splice(index, 1);
			await this.save(trips);
		},
		async skipTrip(trip: LmTripView, skip: boolean): Promise<void> {
			await this.send(skip ? "post" : "delete", `trips/${trip.id}/skip`);
		},
	},
});
</script>

<style scoped>
.add-trip {
	margin-left: -0.5rem;
}
</style>
