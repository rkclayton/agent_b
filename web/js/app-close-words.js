// Item 36r: the close prompt's words, apart from the page so they can be tested alone.
export function workingFor(ms) {
  const minutes = Math.floor(Number(ms || 0) / 60000);
  if (minutes < 1) return "under a minute";
  if (minutes < 60) return `${minutes} min`;
  return `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
}

export function closeQuestion(asked) {
  const runs = Array.isArray(asked?.runs) ? asked.runs : [];
  const update = asked?.source === "update";
  const ends = update ? "Updating restarts the app and ends" : "Closing ends";
  const question = `${update ? "Update" : "Close"} agent_b and end the ${runs.length === 1 ? "run" : "runs"}?`;
  if (runs.length === 1) {
    const run = runs[0];
    return { question, message: `“${run.label || "Untitled chat"}” has been working ${workingFor(run.working_ms)}. ${ends} the run.`, confirmLabel: "Close and end the run" };
  }
  return { question, message: `${runs.length} runs are working. ${ends} them.`, confirmLabel: "Close and end the runs" };
}
