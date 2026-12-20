<template>
	<GenericModal
		id="debugModal"
		ref="modal"
		:title="$t('config.lmdebug.title')"
		data-testid="debug-modal"
		config-modal-name="debug"
		@open="open"
	>
		<p>{{ $t("config.lmdebug.description") }}</p>
		<p v-if="error" class="text-danger" data-testid="debug-error">{{ error }}</p>

		<div v-for="s in sections" :key="s.name" class="mb-4" :data-testid="`debug-${s.name}`">
			<h6>{{ $t(`config.lmdebug.${s.name}.title`) }}</h6>
			<p class="mb-2">{{ s.description }}</p>

			<div v-if="s.name === 'gapFill'" class="form-check form-switch mb-2">
				<input
					id="debug-gapfill-auto"
					class="form-check-input"
					type="checkbox"
					role="switch"
					:checked="gapFillAuto"
					:disabled="busy"
					data-testid="debug-gapfill-auto"
					@change="setGapFillAuto"
				/>
				<label class="form-check-label" for="debug-gapfill-auto">
					{{ $t("config.lmdebug.gapFill.auto") }}
				</label>
			</div>

			<div v-if="s.name === 'gapFill'" class="d-flex gap-2 mb-2">
				<div class="flex-fill min-w-0">
					<label class="form-label mb-1" :for="`debug-${s.name}-from`">
						{{ $t("config.lmdebug.gapFill.from") }}
					</label>
					<input
						:id="`debug-${s.name}-from`"
						v-model="from"
						type="date"
						class="form-control"
						:max="latest"
						:data-testid="`debug-${s.name.toLowerCase()}-from`"
						@change="rangeChanged"
					/>
				</div>
				<div class="flex-fill min-w-0">
					<label class="form-label mb-1" :for="`debug-${s.name}-to`">
						{{ $t("config.lmdebug.gapFill.to") }}
					</label>
					<input
						:id="`debug-${s.name}-to`"
						v-model="to"
						type="date"
						class="form-control"
						:min="from"
						:max="latest"
						:data-testid="`debug-${s.name.toLowerCase()}-to`"
						@change="rangeChanged"
					/>
				</div>
			</div>

			<p
				v-if="done === s.name"
				class="text-success mb-0"
				:data-testid="`debug-${s.name}-done`"
			>
				{{ $t("config.lmdebug.done") }}
			</p>

			<button
				v-else-if="confirming !== s.name"
				type="button"
				class="btn btn-outline-danger"
				:disabled="busy || !s.enabled"
				:data-testid="`debug-${s.name}-action`"
				@click="ask(s.name)"
			>
				{{ $t(`config.lmdebug.${s.name}.action`) }}
			</button>

			<form v-else class="border rounded p-3" @submit.prevent="submit(s.name)">
				<template v-if="s.name === 'gapFill'">
					<PasswordInput
						v-if="!authDisabled"
						v-model:password="password"
						:error="passwordError"
						:iframe-hint="iframeHint"
					/>
					<div v-if="gapPreview" class="mb-3" data-testid="debug-gapfill-preview">
						<p
							v-if="!gapPreview.length"
							class="fw-bold mb-0"
							data-testid="debug-gapfill-none"
						>
							{{ $t("config.lmdebug.gapFill.none") }}
						</p>
						<div
							v-for="gap in gapPreview"
							:key="`${gap.start}-${gap.slots}`"
							class="mb-2"
							data-testid="debug-gapfill-gap"
						>
							<div class="fw-bold">
								{{ fmtFullDateTime(new Date(gap.start)) }},
								{{ fmtDurationLong(gapSeconds(gap.slots), "short") }}
							</div>
							<div
								v-for="g in sortGapGroups(gap.groups)"
								:key="g.group"
								class="d-flex justify-content-between gap-3"
								data-testid="debug-gapfill-group"
							>
								<span>{{ groupLabel(g.group) }}</span>
								<span class="text-nowrap">{{ groupValue(g) }}</span>
							</div>
						</div>
					</div>
				</template>
				<p
					v-if="(s.name !== 'gapFill' || gapPreview) && !(s.name === 'gapFill' && noGaps)"
					class="mb-3"
				>
					{{ $t("config.lmdebug.confirm") }}
				</p>

				<div class="d-flex justify-content-between gap-2 flex-wrap">
					<button
						type="button"
						class="btn btn-outline-secondary"
						:disabled="busy"
						@click="cancel"
					>
						{{ $t("config.general.cancel") }}
					</button>
					<button
						v-if="!(s.name === 'gapFill' && noGaps)"
						type="submit"
						class="btn btn-danger"
						:disabled="busy"
						:data-testid="`debug-${s.name}-confirm`"
					>
						<span
							v-if="busy"
							class="spinner-border spinner-border-sm"
							role="status"
							aria-hidden="true"
						></span>
						{{
							s.name === "gapFill" && !gapPreview
								? $t("config.lmdebug.gapFill.check")
								: $t(`config.lmdebug.${s.name}.action`)
						}}
					</button>
				</div>
			</form>
		</div>

		<DebugSnow />
	</GenericModal>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import GenericModal from "../Helper/GenericModal.vue";
import PasswordInput from "../Auth/PasswordInput.vue";
import DebugSnow from "./DebugSnow.vue";
import formatter from "@/mixins/formatter";
import store from "@/store";
import api from "@/api";
import { isLoggedIn } from "../Auth/auth";
import type { Gap, GapEnergy } from "@/types/evcc-lm";
import {
	gapFillAnswer,
	gapSeconds,
	hasBothDirections,
	isKnownGapGroup,
	loginMissing,
	sortGapGroups,
} from "@/utils/debugGapFill";
import { addDays, dayKey, fromKeys } from "@/utils/time";

type Section = "peakReset" | "gapFill" | "events" | "guard";

// 200 and the errors answered here, so the global handler neither opens the login
// nor raises a message for a wrong password
const validateStatus = (code: number) => [200, 204, 400, 401, 403].includes(code);

const yesterday = () => dayKey(addDays(new Date(), -1));

// The latest day: the slots of a restart are complete today as well
const today = () => dayKey(new Date());

// Midnight of a YYYY-MM-DD day as the RFC 3339 time the api takes. The days are in
// the time zone of the instance, the end day is included: the range ends at the
// midnight after it.
const dayStart = (day: string, plus = 0) => addDays(fromKeys(day), plus).toISOString();

// Custom extension: corrections for faulty readings and tests, under
// Konfiguration → System → Debug, see core/lm/README.md. Every function asks
// before it runs; the gap fill cannot be undone and asks for the admin password
// as the backup dialog does (api/db).
export default defineComponent({
	name: "DebugModal",
	components: { GenericModal, PasswordInput, DebugSnow },
	mixins: [formatter],
	data() {
		return {
			latest: today(),
			from: yesterday(),
			to: yesterday(),
			confirming: "" as Section | "",
			done: "" as Section | "",
			busy: false,
			error: "",
			passwordError: "",
			iframeHint: false,
			password: "",
			gapPreview: null as Gap[] | null,
			guardCount: 0,
		};
	},
	computed: {
		authDisabled(): boolean {
			return store.state?.authDisabled || false;
		},
		limit(): string {
			return this.fmtW(store.state?.gridPeakBaseline ?? 0);
		},
		gapFillAuto(): boolean {
			return store.state?.gapFillAuto !== false;
		},
		rangeValid(): boolean {
			return !!this.from && !!this.to && this.from <= this.to && this.to <= this.latest;
		},
		// the preview has nothing to write
		noGaps(): boolean {
			return this.gapPreview?.length === 0;
		},
		sections(): { name: Section; description: string; enabled: boolean }[] {
			const t = (key: string, p: Record<string, unknown> = {}) =>
				this.$t(`config.lmdebug.${key}.description`, p);
			return [
				{
					name: "peakReset",
					description: t("peakReset", { limit: this.limit }),
					enabled: true,
				},
				{ name: "gapFill", description: t("gapFill"), enabled: this.rangeValid },
				{ name: "events", description: t("events"), enabled: true },
				{
					name: "guard",
					description: t("guard", { count: this.guardCount }),
					enabled: this.guardCount > 0,
				},
			];
		},
	},
	methods: {
		gapSeconds,
		sortGapGroups,
		groupLabel(group: string): string {
			if (!isKnownGapGroup(group)) return group;
			return this.$t(`config.lmdebug.gapFill.group.${group}`);
		},
		groupValue(g: GapEnergy): string {
			const energy = this.fmtKWh(g.energy);
			return hasBothDirections(g.group)
				? `${energy} / ${this.fmtKWh(g.returnEnergy)}`
				: energy;
		},
		async setGapFillAuto(e: Event) {
			const input = e.target as HTMLInputElement;
			this.error = "";
			try {
				await api.post(`gapfillauto/${input.checked}`);
			} catch (err) {
				const res = err as { response?: { data?: { error?: string } }; message?: string };
				input.checked = this.gapFillAuto;
				this.error = res?.response?.data?.error || res?.message || "";
			}
		},
		open() {
			this.latest = today();
			this.from = this.to = yesterday();
			this.reset();
			this.done = "";
			this.loadGuardCount();
		},
		reset() {
			this.confirming = "";
			this.busy = false;
			this.error = "";
			this.passwordError = "";
			this.iframeHint = false;
			this.password = "";
			this.gapPreview = null;
		},
		async loadGuardCount() {
			try {
				this.guardCount = (await api.get("lmguardcount")).data;
			} catch (e) {
				console.error(e);
				this.guardCount = 0;
			}
		},
		rangeChanged() {
			// another range, another preview
			if (this.confirming === "gapFill") this.reset();
		},
		ask(name: Section) {
			this.reset();
			this.done = "";
			this.confirming = name;

			// without a password there is nothing to ask first
			if (name === "gapFill" && this.authDisabled) this.submit(name);
		},
		cancel() {
			this.reset();
		},
		async submit(name: Section) {
			this.busy = true;
			this.error = "";

			try {
				if (name === "gapFill") {
					await this.fillGaps();
				} else {
					await this.run(name);
				}
			} catch (e) {
				const err = e as { response?: { data?: { error?: string } }; message?: string };
				this.error = err?.response?.data?.error || err?.message || "";
			}

			this.busy = false;
		},
		async run(name: Exclude<Section, "gapFill">) {
			if (name === "peakReset") {
				await api.post("peakreset");
			} else if (name === "events") {
				await api.delete("lmevents");
			} else {
				await api.post("lmguardrelease");
				await this.loadGuardCount();
			}

			this.finish(name);
		},
		// the preview first, the second submit fills the gaps
		async fillGaps() {
			// checked before sending, a change that went through must not end in a hint
			if (loginMissing(isLoggedIn(), this.authDisabled)) {
				this.iframeHint = true;
				return;
			}

			const params = { from: dayStart(this.from), to: dayStart(this.to, 1) };
			const headers = { "X-Admin-Password": this.password };
			const config = { params, headers, validateStatus };

			const confirmed = !!this.gapPreview;
			const url = "/db/metrics/gapfill";
			// one call for both methods: post takes a body before the config
			const res = await api.request({ method: confirmed ? "post" : "get", url, ...config });
			const answer = gapFillAnswer(res.status);
			if (answer === "password") {
				this.passwordError = this.$t("loginModal.invalid");
				return;
			}
			if (answer === "error") {
				this.error = res.data?.error || "";
				return;
			}

			if (confirmed) {
				this.finish("gapFill");
			} else {
				this.gapPreview = res.data?.gaps ?? [];
			}
		},
		finish(name: Section) {
			this.reset();
			this.done = name;
		},
	},
});
</script>
<style scoped>
/* two date fields side by side must be able to shrink below their natural width on a phone */
.min-w-0 {
	min-width: 0;
}
</style>
