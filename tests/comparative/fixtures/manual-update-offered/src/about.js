// The update row on the About page.
import { availableUpdate } from "./updates.mjs";

export function updateRow(state) {
  const update = availableUpdate(state);
  return {
    detail: update.available ? `Update ${update.version} is available` : "Up to date",
    controls: state.auto_check ? "both" : "none",
  };
}
