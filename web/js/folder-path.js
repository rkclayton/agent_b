export function folderKey(path) {
  return path.replaceAll("\\", "/").replace(/\/+$/, "").toLowerCase();
}
