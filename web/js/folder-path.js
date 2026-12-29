export function folderKey(path) {
  return path.replaceAll("\\", "/").replace(/\/+$/, "").toLowerCase();
}

export const DEFAULT_FOLDER = "Default";

export function folderParts(path) {
  const parts = path.replace(/[\\/]+$/, "").split(/[\\/]/);
  return { name: parts.at(-1) || path, parent: parts.at(-2) || (parts.length > 1 ? "/" : "") };
}

export function folderLabel(path, duplicate = false) {
  if (!path) return DEFAULT_FOLDER;
  const { name, parent } = folderParts(path);
  return parent && (duplicate || name.toLowerCase() === DEFAULT_FOLDER.toLowerCase()) ? `${name} · ${parent}` : name;
}
