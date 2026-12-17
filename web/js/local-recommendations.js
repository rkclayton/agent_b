export const recommendationTableVersion = "2026-12-16";

export const recommendationTable = [
  { memory_class: "under 4 GiB", min_gib: 0, max_gib: 3, model: "qwen3.5:0.8b", package_size: "1.0 GB", use: "light assistant" },
  { memory_class: "4–5 GiB", min_gib: 4, max_gib: 5, model: "qwen3.5:2b", package_size: "2.7 GB", use: "small assistant" },
  { memory_class: "6–11 GiB", min_gib: 6, max_gib: 11, model: "qwen3.5:4b", package_size: "3.4 GB", use: "everyday assistant" },
  { memory_class: "12–19 GiB", min_gib: 12, max_gib: 19, model: "qwen3.5:9b", package_size: "6.6 GB", use: "strong assistant" },
  { memory_class: "20–23 GiB", min_gib: 20, max_gib: 23, model: "qwen3.8:27b", package_size: "18 GB", use: "local main model" },
  { memory_class: "24 GiB or more", min_gib: 24, max_gib: null, model: "qwen4:35b-a3b", package_size: "37 GB", use: "local main model" },
];

export function recommendationForBytes(bytes) {
  const gib = Math.floor(Number(bytes || 0) / (1024 ** 3));
  return recommendationTable.find((row) => gib >= row.min_gib && (row.max_gib === null || gib <= row.max_gib)) || recommendationTable[0];
}

// The install step preselects the largest model that fits; unknown memory preselects nothing.
export function largestFitting(models, availableGiB) {
  return availableGiB ? models.filter((item) => availableGiB >= item.min_gib).at(-1) : undefined;
}

export function localModelIndex(models, preferred, available) {
  const match = models.findIndex(item => item.name === preferred);
  if (match >= 0) return match;
  let selected = 0, size = 0;
  models.forEach((model, index) => {
    if (model.size > size && model.size <= available) { selected = index; size = model.size; }
  });
  return selected;
}
