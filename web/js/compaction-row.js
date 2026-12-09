// Item 36m: a prune's row says how many files have no read left and, opened, which ones —
// the same list the agent's context line names.
export function compactionFilesSummary(data) {
  const total = Number(data?.files_without_read) || 0;
  if (!total) return null;
  const files = Array.isArray(data.files_without_read_named) ? data.files_without_read_named.filter((one) => typeof one === "string") : [];
  const more = total > files.length ? `and ${total - files.length} more` : "";
  return { label: `${total} ${total === 1 ? "file" : "files"} no longer read`, files, more };
}
