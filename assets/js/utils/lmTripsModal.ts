// Custom extension: the window of a vehicle's absences and trips (components/Vehicles/LmTripsModal.vue),
// opened from the vehicle settings and from the charging plan window, see core/lm/README.md
// (absences and trips). Bootstrap shows one window at a time: the one it is opened from is hidden
// first and shown again when it closes.

import Modal from "bootstrap/js/dist/modal";
import { reactive } from "vue";

export const TRIPS_MODAL_ID = "lmTripsModal";

export const tripsModal = reactive({
  vehicleName: "",
  vehicleTitle: "",
  back: "",
});

function modal(id: string): Modal | undefined {
  const el = document.getElementById(id);
  return el ? Modal.getOrCreateInstance(el) : undefined;
}

/** Opens the window of the vehicle; back is the id of the open window to return to. */
export function openTripsModal(vehicleName: string, vehicleTitle: string, back = ""): void {
  tripsModal.vehicleName = vehicleName;
  tripsModal.vehicleTitle = vehicleTitle;
  tripsModal.back = back;

  const show = () => modal(TRIPS_MODAL_ID)?.show();
  const from = back ? document.getElementById(back) : null;
  if (from?.classList.contains("show")) {
    from.addEventListener("hidden.bs.modal", show, { once: true });
    modal(back)?.hide();
  } else {
    show();
  }
}

/** After the window closed: the one it was opened from again. */
export function returnFromTripsModal(): void {
  const back = tripsModal.back;
  tripsModal.back = "";
  if (back) modal(back)?.show();
}
