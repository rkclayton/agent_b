export function renderMergeSummariesRow(context) {
  const path = "context.merge_summaries_after";
  const enabled = Number(context.currentValue(path, context.store.config.context?.merge_summaries_after ?? 0)) > 0;
  return context.row("Merge old summaries", `<button type="button" role="switch" aria-checked="${enabled}" aria-label="Merge old summaries" aria-describedby="merge-summaries-note" class="switch ${enabled ? "on" : ""}" data-action="config-toggle" data-path="${path}" data-kind="number" data-value="${enabled ? 0 : 10}"></button><span id="merge-summaries-note" class="control-note">When a long chat has ten summaries, the six oldest become one.</span>`, "merge-summaries-row");
}
