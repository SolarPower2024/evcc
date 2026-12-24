<template>
	<div
		class="mt-4 d-flex"
		:class="
			cancel ? 'justify-content-between gap-2 flex-column flex-sm-row' : 'justify-content-end'
		"
	>
		<button
			v-if="cancel"
			type="button"
			class="btn btn-link text-muted btn-cancel"
			data-bs-dismiss="modal"
		>
			{{ $t("config.general.cancel") }}
		</button>

		<button
			type="submit"
			class="btn btn-primary flex-grow-1 flex-sm-grow-0 px-4"
			:class="{ 'order-1 order-sm-2': cancel }"
			:disabled="saving || disabled"
			:data-testid="testid"
		>
			<span
				v-if="saving"
				class="spinner-border spinner-border-sm"
				role="status"
				aria-hidden="true"
			></span>
			{{ $t("config.general.save") }}
		</button>
	</div>
</template>

<script lang="ts">
import { defineComponent } from "vue";

// Custom extension: the save bar of the fork's settings dialogs, submits the
// surrounding form. cancel adds the button that closes the modal.
export default defineComponent({
	name: "SaveFooter",
	props: {
		saving: Boolean,
		disabled: Boolean,
		cancel: Boolean,
		testid: String,
	},
});
</script>
