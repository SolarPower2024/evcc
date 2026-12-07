<template>
	<div class="trip-entry" data-testid="trip-entry">
		<div class="row">
			<div class="col-12 col-lg-6 mb-3">
				<label :for="formId('occasion')" class="form-label">{{
					$t("trips.occasion")
				}}</label>
				<div class="d-flex align-items-center gap-3">
					<select
						:id="formId('occasion')"
						v-model="local.occasion"
						class="form-select mx-0"
						data-testid="trip-occasion"
						@change="update()"
					>
						<option v-for="o in occasions" :key="o" :value="o">
							{{ $t(`trips.occasions.${o}`) }}
						</option>
					</select>
					<div class="form-check form-switch mb-0 flex-shrink-0">
						<input
							:id="formId('active')"
							v-model="local.active"
							class="form-check-input"
							type="checkbox"
							role="switch"
							:aria-label="$t('trips.active')"
							data-testid="trip-active"
							@change="update()"
						/>
					</div>
					<button
						type="button"
						class="btn btn-sm btn-outline-secondary border-0 flex-shrink-0"
						:aria-label="$t('trips.remove')"
						data-testid="trip-remove"
						@click="$emit('removed')"
					>
						<shopicon-regular-trash
							size="s"
							class="flex-shrink-0"
						></shopicon-regular-trash>
					</button>
				</div>
			</div>
			<div class="col-12 col-lg-6 mb-3">
				<label :for="formId('weekdays')" class="form-label">{{ $t("trips.repeat") }}</label>
				<MultiSelect
					:id="formId('weekdays')"
					:modelValue="local.weekdays || []"
					:options="dayOptions"
					:selectAllLabel="$t('main.chargingPlan.selectAll')"
					data-testid="trip-weekdays"
					@update:model-value="changeWeekdays"
				>
					{{ weekdaysLabel }}
				</MultiSelect>
			</div>
			<div class="col-6 col-lg-3 mb-3">
				<label :for="formId('depart')" class="form-label">{{
					$t("trips.departure")
				}}</label>
				<input
					v-if="repeating"
					:id="formId('depart')"
					v-model="local.time"
					type="time"
					step="900"
					class="form-control mx-0 text-start"
					data-testid="trip-depart"
					required
					@change="update()"
				/>
				<input
					v-else
					:id="formId('depart')"
					type="datetime-local"
					step="900"
					class="form-control mx-0 text-start"
					:class="{ 'is-invalid': !orderOk }"
					data-testid="trip-depart"
					:value="startInput"
					required
					@change="changeStart"
				/>
			</div>
			<div class="col-6 col-lg-3 mb-3">
				<label :for="formId('return')" class="form-label">{{ $t("trips.return") }}</label>
				<input
					v-if="repeating"
					:id="formId('return')"
					v-model="local.endTime"
					type="time"
					step="900"
					class="form-control mx-0 text-start"
					data-testid="trip-return"
					required
					@change="update()"
				/>
				<input
					v-else
					:id="formId('return')"
					type="datetime-local"
					step="900"
					class="form-control mx-0 text-start"
					:class="{ 'is-invalid': !orderOk }"
					data-testid="trip-return"
					:value="endInput"
					required
					@change="changeEnd"
				/>
			</div>
		</div>
		<div class="row">
			<div class="col-6 col-lg-3 mb-3">
				<label :for="formId('km')" class="form-label">{{ $t("trips.distance") }}</label>
				<div class="input-group">
					<input
						:id="formId('km')"
						v-model.number="kmInput"
						type="number"
						min="0"
						max="5000"
						step="1"
						class="form-control text-end"
						data-testid="trip-km"
						:disabled="kmPerPercent <= 0"
						@change="changeKm"
					/>
					<span class="input-group-text">{{ unit }}</span>
				</div>
				<div class="form-check form-switch mt-2">
					<input
						:id="formId('round')"
						v-model="local.roundTrip"
						class="form-check-input"
						type="checkbox"
						role="switch"
						data-testid="trip-round"
						:disabled="kmPerPercent <= 0"
						@change="update()"
					/>
					<label class="form-check-label" :for="formId('round')">
						{{ $t("trips.roundTrip") }}
					</label>
				</div>
			</div>
			<div v-if="kmPerPercent <= 0" class="col-6 col-lg-3 mb-3">
				<label :for="formId('percent')" class="form-label">{{
					$t("trips.tripPercent")
				}}</label>
				<select
					:id="formId('percent')"
					v-model.number="local.percent"
					class="form-select mx-0"
					data-testid="trip-percent"
					@change="update()"
				>
					<option :value="0">–</option>
					<option v-for="p in percents" :key="p" :value="p">{{ p }} %</option>
				</select>
			</div>
			<div class="col-6 col-lg-3 mb-3">
				<label :for="formId('arrival')" class="form-label">{{ $t("trips.arrival") }}</label>
				<select
					:id="formId('arrival')"
					v-model.number="arrival"
					class="form-select mx-0"
					data-testid="trip-arrival"
					@change="update()"
				>
					<option v-for="p in arrivals" :key="p" :value="p">
						{{ p === 0 ? $t("trips.arrivalDefault", { soc: reserve }) : `${p} %` }}
					</option>
				</select>
			</div>
		</div>
		<div
			class="small evcc-gray"
			data-testid="trip-summary"
			:class="{ 'text-warning': unknown }"
		>
			<div v-if="summary.head" class="fw-bold text-body">{{ summary.head }}</div>
			<div>{{ summary.rest }}</div>
		</div>
		<div v-if="repeating" class="mt-2">
			<button
				type="button"
				class="btn btn-link btn-sm p-0 border-0"
				data-testid="trip-skip"
				@click="$emit('skip', !trip.skipped)"
			>
				{{ trip.skipped ? $t("trips.skipUndo") : $t("trips.skipNext") }}
			</button>
		</div>
	</div>
</template>

<script lang="ts">
import "@h2d2/shopicons/es/regular/trash";
import { defineComponent, type PropType } from "vue";
import MultiSelect from "../Helper/MultiSelect.vue";
import formatter from "@/mixins/formatter";
import { distanceUnit, distanceValue, distanceValueReverse } from "@/units";
import {
	OCCASIONS,
	arrivalOptions,
	fromLocalInput,
	percentOptions,
	roundTimeToQuarter,
	roundToQuarter,
	toLocalInput,
	withWeekdays,
} from "@/utils/lmTrips";
import type { LmTrip, LmTripView } from "@/types/evcc-lm";
import type { SelectOption } from "@/types/evcc";

function copyTrip(t: LmTripView): LmTrip {
	return {
		id: t.id,
		occasion: t.occasion,
		active: t.active,
		weekdays: t.weekdays,
		tz: t.tz,
		time: t.time,
		endTime: t.endTime,
		start: t.start,
		end: t.end,
		km: t.km,
		roundTrip: t.roundTrip,
		percent: t.percent,
		arrivalSoc: t.arrivalSoc,
		skipDate: t.skipDate,
	};
}

function kmToDisplay(km?: number): number | undefined {
	return km ? Math.round(distanceValue(km)) : undefined;
}

// an entry of the absences and trips of a vehicle, see core/lm/README.md (absences and trips)
export default defineComponent({
	name: "TripEntry",
	components: { MultiSelect },
	mixins: [formatter],
	props: {
		trip: { type: Object as PropType<LmTripView>, required: true },
		number: { type: Number, required: true },
		kmPerPercent: { type: Number, default: 0 },
		reserve: { type: Number, default: 20 },
		formIdPrefix: String,
	},
	emits: ["updated", "removed", "skip"],
	data() {
		return {
			local: copyTrip(this.trip),
			kmInput: kmToDisplay(this.trip.km),
			arrival: this.trip.arrivalSoc || 0,
			occasions: OCCASIONS,
			arrivals: arrivalOptions(),
			percents: percentOptions(),
		};
	},
	computed: {
		repeating(): boolean {
			return (this.local.weekdays?.length || 0) > 0;
		},
		unit(): string {
			return distanceUnit();
		},
		dayOptions(): SelectOption<number>[] {
			return this.getWeekdaysList("long");
		},
		weekdaysLabel(): string {
			return this.repeating
				? this.fmtWeekdaysRange(this.local.weekdays || [])
				: this.$t("trips.once");
		},
		startInput(): string {
			return this.local.start ? toLocalInput(new Date(this.local.start)) : "";
		},
		endInput(): string {
			return this.local.end ? toLocalInput(new Date(this.local.end)) : "";
		},
		orderOk(): boolean {
			if (this.repeating || !this.local.start || !this.local.end) return true;
			return new Date(this.local.end) > new Date(this.local.start);
		},
		unknown(): boolean {
			// a distance without a consumption and without percent entered
			return !this.trip.needKnown && (this.trip.km || 0) > 0;
		},
		// the goal at the departure first, then what the trip takes and when it is next
		summary(): { head: string; rest: string } {
			const t = this.trip;
			const parts: string[] = [];
			const km = (t.km || 0) * (t.roundTrip ? 2 : 1);
			let head = "";

			if (km > 0 && t.needKnown) {
				const dist = `${this.fmtNumber(distanceValue(km), 0)} ${this.unit}`;
				head = this.$t("trips.departMinLong", { goal: t.goal });
				parts.push(this.$t("trips.summaryKm", { km: dist, need: t.need }));
			} else if (km > 0) {
				parts.push(this.$t("trips.unknownConsumption"));
			} else if (t.need > 0) {
				head = this.$t("trips.departMinLong", { goal: t.goal });
				parts.push(this.$t("trips.summaryPercent", { need: t.need }));
			} else {
				parts.push(this.$t("trips.noGoal"));
			}

			if (t.active && t.nextDepart) {
				const when = this.fmtWeekdayTime(new Date(t.nextDepart));
				parts.push(
					this.$t(t.skipped ? "trips.skippedTime" : "trips.nextTime", { time: when })
				);
			} else if (t.active && t.next) {
				parts.push(
					this.$t("trips.nextTime", { time: this.fmtWeekdayTime(new Date(t.next.start)) })
				);
			}
			return { head, rest: parts.join(" · ") };
		},
	},
	watch: {
		trip: {
			deep: true,
			handler(next: LmTripView) {
				this.local = copyTrip(next);
				this.kmInput = kmToDisplay(next.km);
				this.arrival = next.arrivalSoc || 0;
			},
		},
	},
	methods: {
		formId(name: string): string {
			return `${this.formIdPrefix}-${this.number}-${name}`;
		},
		changeWeekdays(weekdays: number[]): void {
			this.local = withWeekdays(this.local, weekdays, new Date());
			this.update();
		},
		changeStart(e: Event): void {
			const d = fromLocalInput((e.target as HTMLInputElement).value);
			if (d) this.local.start = roundToQuarter(d).toISOString();
			this.update();
		},
		changeEnd(e: Event): void {
			const d = fromLocalInput((e.target as HTMLInputElement).value);
			if (d) this.local.end = roundToQuarter(d).toISOString();
			this.update();
		},
		changeKm(): void {
			const value = Number(this.kmInput) || 0;
			this.local.km = value > 0 ? distanceValueReverse(value) : 0;
			this.update();
		},
		update(): void {
			if (!this.orderOk) return;
			const trip: LmTrip = { ...this.local, arrivalSoc: this.arrival || 0 };
			// the times of an entry are on the quarter hour, a time typed in is rounded
			if (trip.time) trip.time = roundTimeToQuarter(trip.time);
			if (trip.endTime) trip.endTime = roundTimeToQuarter(trip.endTime);
			if (!trip.km) delete trip.km;
			this.$emit("updated", trip);
		},
	},
});
</script>

<style scoped>
.trip-entry {
	margin-bottom: 1rem;
	padding: 0.75rem 0.75rem 0.5rem;
	border: 1px solid var(--evcc-gray-25);
	border-radius: 0.75rem;
}
</style>
