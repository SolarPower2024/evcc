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

		<div class="mb-4" data-testid="debug-peakReset">
			<h6>{{ $t("config.lmdebug.peakReset.title") }}</h6>
			<p class="mb-2">{{ $t("config.lmdebug.peakReset.description", { limit }) }}</p>

			<p v-if="done" class="text-success mb-0" data-testid="debug-peakReset-done">
				{{ $t("config.lmdebug.done") }}
			</p>

			<button
				v-else-if="!confirming"
				type="button"
				class="btn btn-outline-danger"
				data-testid="debug-peakReset-action"
				@click="ask"
			>
				{{ $t("config.lmdebug.peakReset.action") }}
			</button>

			<form v-else class="border rounded p-3" @submit.prevent="submit">
				<p class="mb-3">{{ $t("config.lmdebug.confirm") }}</p>

				<div class="d-flex justify-content-between gap-2 flex-wrap">
					<button
						type="button"
						class="btn btn-outline-secondary"
						:disabled="busy"
						@click="reset"
					>
						{{ $t("config.general.cancel") }}
					</button>
					<button
						type="submit"
						class="btn btn-danger"
						:disabled="busy"
						data-testid="debug-peakReset-confirm"
					>
						<span
							v-if="busy"
							class="spinner-border spinner-border-sm"
							role="status"
							aria-hidden="true"
						></span>
						{{ $t("config.lmdebug.peakReset.action") }}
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
import DebugSnow from "./DebugSnow.vue";
import formatter from "@/mixins/formatter";
import store from "@/store";
import api from "@/api";

// Custom extension: corrections for faulty readings and tests, under
// Konfiguration → System → Debug, see core/lm/README.md. The reset asks before it
// runs.
export default defineComponent({
	name: "DebugModal",
	components: { GenericModal, DebugSnow },
	mixins: [formatter],
	data() {
		return { confirming: false, done: false, busy: false, error: "" };
	},
	computed: {
		limit(): string {
			return this.fmtW(store.state?.gridPeakBaseline ?? 0);
		},
	},
	methods: {
		open() {
			this.reset();
			this.done = false;
		},
		reset() {
			this.confirming = false;
			this.busy = false;
			this.error = "";
		},
		ask() {
			this.reset();
			this.confirming = true;
		},
		async submit() {
			this.busy = true;
			this.error = "";

			try {
				await api.post("peakreset");
				this.reset();
				this.done = true;
			} catch (e) {
				const err = e as { response?: { data?: { error?: string } }; message?: string };
				this.error = err?.response?.data?.error || err?.message || "";
			}

			this.busy = false;
		},
	},
});
</script>
