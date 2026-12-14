<template>
	<div data-testid="trips-summary">
		<hr class="my-4" />
		<h5 class="fw-bold fs-6 mb-2">{{ $t("trips.title") }}</h5>
		<template v-if="state">
			<div
				v-for="trip in state.trips"
				:key="trip.id"
				class="d-flex justify-content-between gap-3 py-2 border-bottom"
				:class="{ 'opacity-50': !trip.active }"
				data-testid="trips-summary-entry"
			>
				<div class="overflow-hidden">
					<div class="fw-semibold">{{ $t(`trips.occasions.${trip.occasion}`) }}</div>
					<div class="small evcc-gray">{{ when(trip) }}</div>
				</div>
				<div class="small evcc-gray text-end flex-shrink-0">
					<div v-if="distance(trip)">{{ distance(trip) }}</div>
					<div v-if="!trip.active">{{ $t("trips.inactive") }}</div>
					<div v-else-if="trip.goal > 0">
						{{ $t("trips.departMin", { goal: trip.goal }) }}
					</div>
				</div>
			</div>
			<p v-if="!state.trips.length" class="small evcc-gray mb-0">{{ $t("trips.none") }}</p>
			<a
				href="#"
				class="d-inline-block mt-3 mb-4"
				data-testid="trips-edit"
				@click.prevent="edit"
			>
				{{ $t(state.trips.length ? "trips.edit" : "trips.addFirst") }}
			</a>
		</template>
		<p v-else-if="failed" class="small text-warning">{{ $t("trips.loadFailed") }}</p>
	</div>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import api from "@/api";
import formatter from "@/mixins/formatter";
import { distanceUnit, distanceValue } from "@/units";
import { openTripsModal } from "@/utils/lmTripsModal";
import { dayKey } from "@/utils/time";
import type { LmTripView, LmTripWindow, LmTripsState } from "@/types/evcc-lm";

// the absences and trips of the vehicle in the charging plan window, in short: they are edited in
// their own window (LmTripsModal), see core/lm/README.md (absences and trips)
export default defineComponent({
	name: "TripsSummary",
	mixins: [formatter],
	props: {
		vehicleName: { type: String, required: true },
		vehicleTitle: { type: String, default: "" },
		back: { type: String, default: "" },
	},
	emits: ["windows"],
	data() {
		return { state: null as LmTripsState | null, failed: false, request: 0 };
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
		async load(): Promise<void> {
			const request = ++this.request;
			try {
				const res = await api.get(`vehicles/${encodeURIComponent(this.vehicleName)}/trips`);
				if (request !== this.request) return;
				this.failed = false;
				this.state = res.data as LmTripsState;
				this.$emit("windows", this.state.windows || ([] as LmTripWindow[]));
			} catch (e) {
				console.error(e);
				this.failed = true;
			}
		},
		when(t: LmTripView): string {
			if (t.weekdays?.length) {
				return `${this.fmtWeekdaysRange(t.weekdays)} ${t.time} – ${t.endTime}`;
			}
			if (!t.start || !t.end) return "";
			const start = new Date(t.start);
			const end = new Date(t.end);
			const sameDay = dayKey(start) === dayKey(end);
			const until = sameDay ? this.fmtHourMinute(end) : this.fmtWeekdayDayTime(end);
			return `${this.fmtWeekdayDayTime(start)} – ${until}`;
		},
		distance(t: LmTripView): string {
			const km = (t.km || 0) * (t.roundTrip ? 2 : 1);
			return km > 0 ? `${this.fmtNumber(distanceValue(km), 0)} ${distanceUnit()}` : "";
		},
		edit(): void {
			openTripsModal(this.vehicleName, this.vehicleTitle, this.back);
		},
	},
});
</script>
