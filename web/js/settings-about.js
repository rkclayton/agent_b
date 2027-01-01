import { renderMarkdown } from "./markdown.js";
import { patternGroup } from "./settings-pattern.js";

const referenceSource = typeof document === "undefined" ? null : document.getElementById("reference-source");
if (referenceSource) renderMarkdown(document.getElementById("reference-text"), referenceSource.value);

let store, row, toggle, html, signInStart, pendingValue, effectivePromptEntry;
function useSettingsContext(context) {
  ({ store, row, toggle, html, signInStart, pendingValue = (_key, value) => value, effectivePromptEntry = "" } = context);
}
function telemetry() {
  return toggle("telemetry.enabled", "Anonymous diagnostics", store.config.telemetry?.enabled !== false);
}

function diagnosticsGroup() {
  return patternGroup("Diagnostics",telemetry()+row("Export diagnostics",'<button type="button" data-action="export-diagnostics">Export diagnostics</button>')+(effectivePromptEntry ? row("Effective prompt",effectivePromptEntry) : ""));
}

// item 36r: an update never restarts the app under a run in session.
function runInSession() {
  return Object.values(store.sessions || {}).some((session) => ["running", "stopping", "paused", "compacting"].includes(session?.run?.status));
}

function attrOf(value) {
  return String(value).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");
}

function signInRow() {
  const enabled = pendingValue("sign-in-start", !!signInStart?.enabled), error = signInStart?.error || "";
  const control = `<button type="button" role="switch" aria-checked="${enabled}" aria-label="Start when I sign in" class="switch ${enabled ? "on" : ""}" data-action="sign-in-start" ${signInStart?.busy || !signInStart?.loaded ? "disabled" : ""}></button>`;
  return row("Start when I sign in", `${control}${error ? `<span class="settings-update-note">${html(error)}</span>` : ""}`, error ? "invalid" : "");
}

function about() {
  const build = store.build || {};
  const tag = build.tag ? (String(build.tag).startsWith("v") ? build.tag : `v${build.tag}`) : "version unknown";
  const commit = String(build.commit || "unknown").slice(0, 7);
  const headlessInstall = store.headless ? patternGroup("This install",`${row("Version", `<code class="settings-build-text">${html(`${tag} · ${commit} · ${store.native_desktop ? "desktop" : "experimental headless"}`)}</code>`)}
      ${row("Release notes", '<a class="release-notes-link" href="/api/release-history" target="_blank" rel="noopener noreferrer">GitHub Releases</a>')}
      ${signInStart?.supported ? signInRow() : ""}`) : "";
  if (store.headless && !store.update?.current_version) {
    return headlessInstall + patternGroup("Updates", row("Update", store.native_desktop ? "Install the new desktop package to update." : "Download a new archive to update.")) + diagnosticsGroup();
  }
  const signatureStatus = store.signature?.status;
  const signatureWord = !signatureStatus ? "signature unverified" : signatureStatus === "Valid" ? "signed" : "unsigned";
  const update = store.update || {};
  const outcome = update.outcome;
  const waiting = update.installing || (update.step && !update.error);
  const checkFailed = update.error && !update.available && !outcome;
  const installFailed = outcome?.ok === false || (update.error && !checkFailed);
  const failure = installFailed ? "Update failed" : "";
  const fraction = update.total > 0 ? " " + Math.floor((update.processed || 0) * 100 / update.total) + "%" : "";
  const progress = {
    downloading: "Downloading" + fraction,
    verifying: "Checking the file",
    restarting: "Restarting",
  };
  const status = waiting ? progress[update.step] || "Installing"
    : outcome?.running ? "Restart agent_b to finish"
    : failure ? failure
    : outcome?.ok ? "Updated to " + outcome.version
    : update.available ? update.version + (runInSession() ? ", waits for the run to end" : " available")
    : update.enabled === false ? "Checks are off"
    : checkFailed ? "—" : update.checked_at ? "Up to date" : "Not checked yet";
  const detail = waiting ? "" : outcome?.running || (installFailed && (update.error || outcome?.error));
  const retryDescription = update.available && update.error
    ? `aria-description="${attrOf(`${update.version} available · update failed · ${update.error}`)}"`
    : "";
  const installAction = update.available
    ? `<button type="button" data-action="install-update" ${retryDescription} ${update.installing ? "disabled" : ""}>Update</button>`
    : "";
  const checked = update.checked_at ? new Date(update.checked_at).toLocaleString([], {
    year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit",
  }) : "Never";
  const reason = text => text ? `<span class="update-reason">${html(text)}</span>` : "";
  const started = store.server_started_at ? new Date(store.server_started_at).toLocaleString() : "unknown";
  const install = headlessInstall || patternGroup("This install",`${row("Version", `<code class="settings-build-text">${html(`${tag} · ${commit}${build.dirty ? " · dirty" : ""} · ${signatureWord}`)}</code>`)}
    ${row("Release notes", '<a class="release-notes-link" href="/api/release-history" target="_blank" rel="noopener noreferrer">GitHub Releases</a>')}
    ${row("Server", `<span class="settings-server-value">server started <time class="settings-server-started">${html(started)}</time>, ${html(tag)}</span>`)}
    ${signInRow()}`);
  return install + patternGroup("Updates",`
    ${toggle("updates.auto_check", "Check for updates", store.config.updates?.auto_check !== false)}
    ${row("Checked", `<span class="update-value">${checkFailed ? "Check failed" : `<time class="settings-update-checked">${html(checked)}</time>`}</span><button type="button" data-action="check-update" ${update.checking ? "disabled" : ""}>${update.checking ? "Checking…" : "Check now"}</button>${reason(checkFailed && update.error)}`, "update-row" + (checkFailed ? " invalid" : ""))}
    ${row("Update", `<span class="update-value"${waiting ? ` data-update-wait="1" data-update-line="${attrOf(status)}" data-update-processed="${Number(update.processed || 0)}" data-update-total="${Number(update.total || 0)}"` : ""}>${html(status)}</span>${installAction}${reason(detail)}`, "update-row" + (detail ? " invalid" : ""))}
    `) + diagnosticsGroup();
}
export function renderAboutPage(context) {
  useSettingsContext(context);
  return about();
}
import { actionTable } from "./settings-action-table.js";

export const aboutActions = actionTable([
  "install-update", "check-update", "sign-in-start", "export-diagnostics",
]);
