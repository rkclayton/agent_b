// What the app knows about an update, and what it offers.
export function availableUpdate(state) {
  if (!state.auto_check) return { available: false, reason: "automatic checks are off" };
  if (!state.found) return { available: false, reason: state.error || "nothing found yet" };
  return { available: true, version: state.found, source: state.source };
}
