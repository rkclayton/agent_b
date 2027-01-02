// The list of machines this one trusts, and what removing one does.
export function removeMachine(store, id) {
  const kept = store.machines.filter((machine) => machine.id !== id);
  if (kept.length === store.machines.length) return { removed: false, machines: kept };
  store.machines = kept;
  return { removed: true, machines: kept };
}
