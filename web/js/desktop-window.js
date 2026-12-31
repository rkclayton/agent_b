// Each document keeps its original destination, including late requests made
// during navigation. A stale handle must never fall through to the local API.
const key = "agentb.desktopWindow";
function readWindow() {
  try {
    const target = JSON.parse(globalThis.sessionStorage?.getItem(key) || "null");
    if (/^[a-f0-9]{32}$/.test(target?.handle) && /^[a-f0-9]{32}$/.test(target?.id)) return target;
  } catch {}
  return null;
}
export const remoteWindow = readWindow();
export function selectWindow(target) {
  if (target) sessionStorage.setItem(key, JSON.stringify(target));
  else sessionStorage.removeItem(key);
}
export function windowKey(name) {
  return remoteWindow ? name + "." + remoteWindow.id : name;
}
export function windowPath(path) {
  if (!remoteWindow || !path.startsWith("/api/")) return path;
  const route = path.split("?")[0];
  if (["/api/broker/desktop", "/api/broker/desktop/open", "/api/broker/desktop/close",
    "/api/speech", "/api/speech/stream", "/api/speech/stop", "/api/host-window", "/api/app-close", "/api/header-state", "/api/page-health"].includes(route)) return path;
  return "/api/broker/desktop/window/" + remoteWindow.handle + path;
}
