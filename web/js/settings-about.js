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
 // AN ERROR IS SHOWN WHETHER OR NOT AN UPDATE IS STILL OFFERED.
  //
  // The operator pressed Update, saw "downloading and verifying", and was returned
 // to "available" with nothing said. This line is why: the error branch
  // sat BELOW the available branch, so a failed install — which leaves the update
  // available, because it is still available — could never reach it. The reason is
  // the updater's own words and it stays until the next check replaces it.
  const failure = update.error
    ? update.available
      // The version stays named in the line, so the reason does not cost the
      // reader the one fact the line used to carry. No new control is added.
      ? `${update.version} available · update failed · ${update.error}`
      : `Check failed · ${update.error}`
    : "";
 // THE OUTCOME IS STATED WHERE THE CONTROL WAS.
  //
 // The operator's update to worked, and he reported it as a failure: his
  // window closed under him and the new one came back on the old chat with nothing
  // saying what had happened. The instance reading this line IS the result of that
  // update, and the updater read the installer's own finish before this page loaded,
  // so the row can say so until the next check replaces it.
  const outcome = update.outcome || null;
  const outcomeAt = outcome?.at ? new Date(outcome.at) : null;
  const outcomeTime = outcomeAt && !Number.isNaN(outcomeAt.getTime())
    ? outcomeAt.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
    : "";
 // AND THE VERSION THAT DID NOT CHANGE IS SAID IN THOSE WORDS. An
  // install can finish and leave this window serving the old build — it did, on
  // 2026-09-26, and the operator was eleven releases behind before a report told
  // him. (c): every one of these names the install it is about.
  const outcomeWhere = outcome?.application_root ? ` · ${outcome.application_root}` : "";
  const outcomeLine = !outcome ? ""
    : outcome.running
      ? `${outcome.version} was installed${outcomeTime ? ` at ${outcomeTime}` : ""}, but this window is still running ${outcome.running} — the version did not change here${outcomeWhere}`
      : outcome.ok
        ? `updated to ${outcome.version}${outcomeTime ? ` at ${outcomeTime}` : ""}${outcomeWhere}`
        : `update to ${outcome.version || "the new version"} failed at ${outcome.phase || "install"}: ${outcome.error}${outcome.transcript && !String(outcome.error || "").includes(outcome.transcript) ? ` · ${outcome.transcript}` : ""}${outcomeWhere}`;
  // (c): a warning is a note under the outcome, not the result. The migration line
  // the installer wrote after the finish is the one this exists for.
  const notes = Array.isArray(outcome?.warnings) ? outcome.warnings : [];
  const noteMarkup = notes.map((note) => `<span class="settings-update-note">${html(note)}</span>`).join("");
  // (a): ONE WAIT ELEMENT, and the line on it is the stage in hand — download with
  // bytes of total, verify, stopping, the installer's own phases, restart. The seat
  // is filled by settings.js, because the element is built, not written as markup.
  const waiting = update.installing || (update.step && !update.error);
  // (b): HOW FAR BEHIND, where he already looks. One published release is one thing
  // he did not get, so it is a count of releases and not a difference of versions.
  const behind = Number(update.releases_behind || 0);
  const behindText = behind > 1 ? ` · ${behind} releases behind` : behind === 1 ? " · 1 release behind" : "";
  // (d): an updater that is switched off says so rather than checking silently
  // forever. Check now still works, because asking once is not the same as asking
  // every hour.
  const status = waiting ? (update.line || "starting the update")
    : update.checking ? "Checking…"
    : failure ? failure
    : outcome?.ok === false ? outcomeLine
    : update.enabled === false ? "update checks are off"
    : update.available ? `${update.version} available${behindText}${runInSession() ? " · waits for the run to end" : ""}${update.notes ? ` · ${update.notes}` : ""}`
    : outcomeLine ? outcomeLine
    : update.checked_at ? "Up to date" : update.enabled === false ? "update checks are off" : "Not checked yet";
  const installAction = update.available
    ? `<button type="button" data-action="install-update" ${update.installing ? "disabled" : ""}>${update.installing ? "Starting…" : "Update"}</button>`
    : "";
  const checked = update.checked_at ? new Date(update.checked_at).toLocaleString() : "never";
  const started = store.server_started_at ? new Date(store.server_started_at).toLocaleString() : "unknown";
  const install = headlessInstall || patternGroup("This install",`${row("Version", `<code class="settings-build-text">${html(`${tag} · ${commit}${build.dirty ? " · dirty" : ""} · ${signatureWord}`)}</code>`)}
    ${row("Release notes", '<a class="release-notes-link" href="/api/release-history" target="_blank" rel="noopener noreferrer">GitHub Releases</a>')}
    ${row("Server", `<span class="settings-server-value">server started <time class="settings-server-started">${html(started)}</time>, ${html(tag)}</span>`)}
    ${signInRow()}`);
  return install + patternGroup("Updates",`
    ${toggle("updates.auto_check", "Check for updates", store.config.updates?.auto_check !== false)}
    ${row("Checked", `<span>checked <time class="settings-update-checked">${html(checked)}</time></span><button type="button" data-action="check-update" ${update.checking ? "disabled" : ""}>${update.checking ? "Checking…" : "Check now"}</button>`, update.error ? "invalid" : "")}
    ${row("Update", `<span${waiting ? ` data-update-wait="1" data-update-line="${attrOf(status)}" data-update-processed="${Number(update.processed || 0)}" data-update-total="${Number(update.total || 0)}"` : ""}>${html(status)}</span>${outcomeLine && update.available && status !== outcomeLine ? `<span class="settings-update-note">${html(outcomeLine)}</span>` : ""}${noteMarkup}${installAction}`, (update.error || outcome?.ok === false || outcome?.running) ? "invalid" : "")}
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

export function renderMergeSummariesRow(context) {
  const path = "context.merge_summaries_after";
  const enabled = Number(context.currentValue(path, context.store.config.context?.merge_summaries_after ?? 0)) > 0;
  return context.row("Merge old summaries", `<button type="button" role="switch" aria-checked="${enabled}" aria-label="Merge old summaries" aria-describedby="merge-summaries-note" class="switch ${enabled ? "on" : ""}" data-action="config-toggle" data-path="${path}" data-kind="number" data-value="${enabled ? 0 : 10}"></button><span id="merge-summaries-note" class="control-note">When a long chat has ten summaries, the six oldest become one.</span>`);
}
