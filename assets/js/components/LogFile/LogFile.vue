<template>
	<button
		type="button"
		class="btn flex-grow-0 d-flex align-items-center gap-2 text-nowrap"
		:class="buttonClass"
		:aria-label="$t('logFile.title')"
		data-testid="logfile-button"
		data-bs-toggle="modal"
		data-bs-target="#logFileModal"
	>
		<shopicon-regular-note size="s" class="icon flex-shrink-0"></shopicon-regular-note>
		<span class="d-none d-xl-inline" data-testid="logfile-status">{{ status }}</span>
	</button>
	<GenericModal
		id="logFileModal"
		:title="$t('logFile.title')"
		data-testid="logfile-modal"
		@open="load"
	>
		<p>{{ $t("logFile.description") }}</p>
		<p v-if="error" class="text-danger" data-testid="logfile-error">{{ error }}</p>

		<form @submit.prevent="save">
			<div class="form-check form-switch mb-3">
				<input
					id="logFileEnabled"
					v-model="values.enabled"
					class="form-check-input"
					type="checkbox"
					role="switch"
					data-testid="logfile-enabled"
				/>
				<label class="form-check-label" for="logFileEnabled">
					{{ $t("logFile.enabledLabel") }}
				</label>
			</div>

			<FormRow id="logFileLevel" :label="$t('logFile.levelLabel')">
				<select
					id="logFileLevel"
					v-model="values.level"
					class="form-select"
					data-testid="logfile-level"
				>
					<option v-for="l in LEVELS" :key="l" :value="l">{{ l.toUpperCase() }}</option>
				</select>
			</FormRow>

			<FormRow id="logFileDays" :label="$t('logFile.daysLabel')">
				<div class="input-group">
					<input
						id="logFileDays"
						v-model.number="values.days"
						type="number"
						step="any"
						class="form-control"
						data-testid="logfile-days"
					/>
					<span class="input-group-text">{{ $t("logFile.daysUnit") }}</span>
				</div>
			</FormRow>

			<div v-if="state" class="mt-4" data-testid="logfile-list">
				<div class="small mb-2">
					<p v-if="state.error" class="text-danger" data-testid="logfile-failure">
						{{ $t("logFile.failed") }}: {{ state.error }}
					</p>
					<div class="text-break">
						{{ $t("logFile.folder") }}:
						<span data-testid="logfile-dir">{{ state.dir || "-" }}</span>
					</div>
					<div>
						{{ $t("logFile.files") }}:
						<span data-testid="logfile-files">{{ state.list.length }}</span>,
						<span data-testid="logfile-size">{{ fmtSize(totalSize) }}</span>
					</div>
				</div>
				<div v-if="!state.list.length" class="small" data-testid="logfile-nofiles">
					{{ $t("logFile.noFiles") }}
				</div>
				<div
					v-for="f in showAll ? state.list : state.list.slice(0, MAX_ROWS)"
					:key="f.name"
					class="d-flex align-items-center gap-3 py-1 border-bottom text-nowrap"
					data-testid="logfile-row"
				>
					<span>
						{{ fmtDayMonthYear(fromKeys(f.day)) }}
						<template v-if="f.current">({{ $t("logFile.today") }})</template>
					</span>
					<span class="evcc-gray" data-testid="logfile-filesize">{{
						fmtSize(f.size)
					}}</span>
					<a
						class="btn btn-sm btn-outline-secondary ms-auto"
						:href="url(f)"
						:aria-label="$t('logFile.download')"
						:title="$t('logFile.download')"
						download
						data-testid="logfile-download"
						@click="handleDownloadClick($event, url(f))"
					>
						<shopicon-regular-download
							size="s"
							class="icon"
						></shopicon-regular-download>
					</a>
				</div>
				<button
					v-if="state.list.length > MAX_ROWS && !showAll"
					type="button"
					class="btn btn-link btn-sm px-0"
					data-testid="logfile-showall"
					@click="showAll = true"
				>
					{{ $t("logFile.showAll") }}
				</button>
			</div>

			<div class="mt-4 d-flex justify-content-between gap-2 flex-column flex-sm-row">
				<button
					type="button"
					class="btn btn-link text-muted btn-cancel"
					data-bs-dismiss="modal"
				>
					{{ $t("config.general.cancel") }}
				</button>
				<button
					type="submit"
					class="btn btn-primary order-1 order-sm-2 flex-grow-1 flex-sm-grow-0 px-4"
					:disabled="saving || !changed"
					data-testid="logfile-save"
				>
					{{ $t("config.general.save") }}
				</button>
			</div>
		</form>
	</GenericModal>
</template>

<script lang="ts">
import "@h2d2/shopicons/es/regular/note";
import "@h2d2/shopicons/es/regular/download";
import { defineComponent } from "vue";
import api from "@/api";
import formatter from "@/mixins/formatter";
import type { LogFileEntry, LogFileState } from "@/types/evcc-lm";
import { handleDownloadClick } from "@/utils/native";
import { fromKeys } from "@/utils/time";
import FormRow from "../Config/FormRow.vue";
import GenericModal from "../Helper/GenericModal.vue";

const settings = ({ enabled, level, days }: Omit<LogFileState, "dir" | "list">) => ({
	enabled,
	level,
	days,
});

// Custom extension: the log in daily files, see core/logfile. The button on the log page shows
// whether it is written and opens the dialog.
export default defineComponent({
	name: "LogFile",
	components: { FormRow, GenericModal },
	mixins: [formatter],
	data() {
		return {
			LEVELS: ["error", "warn", "info", "debug", "trace"],
			MAX_ROWS: 7,
			state: null as LogFileState | null,
			values: { enabled: false, level: "debug", days: 14 },
			error: "",
			saving: false,
			showAll: false,
		};
	},
	computed: {
		status(): string {
			if (this.state?.error) return this.$t("logFile.failed");
			return this.state?.enabled ? this.state.level : this.$t("logFile.off");
		},
		buttonClass(): string {
			if (this.state?.error) return "btn-outline-danger";
			return this.state?.enabled ? "btn-secondary" : "btn-outline-secondary";
		},
		changed(): boolean {
			return (
				!this.state || JSON.stringify(settings(this.state)) !== JSON.stringify(this.values)
			);
		},
		totalSize(): number {
			return this.state?.list.reduce((sum, f) => sum + f.size, 0) ?? 0;
		},
	},
	mounted() {
		this.load();
	},
	methods: {
		handleDownloadClick,
		fromKeys: (day: string) => fromKeys(day),
		url: (f: LogFileEntry) => `./api/logfile/files/${f.name}`,
		fmtSize(bytes: number) {
			return bytes < 1e6
				? this.fmtNumber(bytes / 1e3, 1, "kilobyte")
				: this.fmtNumber(bytes / 1e6, 1, "megabyte");
		},
		load() {
			this.showAll = false;
			return this.request(() => api.get("logfile"));
		},
		async save() {
			if (
				!Number.isInteger(this.values.days) ||
				this.values.days < 1 ||
				this.values.days > 90
			) {
				this.error = this.$t("logFile.invalidDays", { min: 1, max: 90 });
				return;
			}
			this.saving = true;
			await this.request(() => api.post("logfile", this.values));
			this.saving = false;
		},
		async request(call: () => Promise<{ data: LogFileState }>) {
			this.error = "";
			try {
				this.state = (await call()).data;
				this.values = settings(this.state);
			} catch (e: any) {
				this.error = e.response?.data?.error || e.message;
			}
		},
	},
});
</script>
