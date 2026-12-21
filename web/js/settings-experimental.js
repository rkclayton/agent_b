// Item 3c0: the experimental "Merge summaries after" number, under Experimental on the About
// page. It lives in its own module because `context` is a per-profile setting and this is the
// only page that edits it here.
export function renderMergeSummariesRow(context) {
  const { store, row, attr } = context;
  const value = context.currentValue("context.merge_summaries_after", store.config.context?.merge_summaries_after || 0);
  return row("Merge summaries after", `<input class="setting-input number" type="number" min="0" step="1" aria-label="Merge summaries after" data-path="context.merge_summaries_after" data-kind="number" value="${attr(value || 0)}"><span class="control-note">0 = off · May help a long chat stay coherent through repeated compaction.</span>`);
}
