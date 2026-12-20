import { readdir, readFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";

const settings = await readFile(new URL("../../web/js/settings.js", import.meta.url), "utf8");
const settingsDirectory = new URL("../../web/js/", import.meta.url);
const settingsViews = (await Promise.all(
  (await readdir(settingsDirectory))
    .filter((name) => name.startsWith("settings-") && name.endsWith(".js"))
    .map((name) => readFile(new URL(name, settingsDirectory), "utf8")),
)).join("\n");
const shell = await readFile(new URL("../../web/js/shell.js", import.meta.url), "utf8");

const settingsActions = [
  "agent-add", "adopt-instructions", "broker-cancel",
  "broker-confirm", "broker-pair", "broker-revoke", "check-update",
  "clear-notification", "close", "close-error-details",
  "close-session", "config-choice", "config-toggle", "connection-toggle", "copy",
  "create-profile", "credential-add", "credential-device-code", "credential-entra-add", "credential-login-add",
  "credential-remove", "credential-sign-in", "credential-sign-out", "delete-all-chats",
  "duplicate-connection", "empty-operator-attachments",
  "error-details", "export-diagnostics", "install-update",
  "local-network-toggle", "measure-connection", "detect-connection-models", "check-model-window",
  "new-session", "open-setup", "probe",
  "profile-memory-note-toggle", "agent-tab", "recommended-connection",
  "remove-agent-memory",
  "remove-connection", "rename-profile", "reset-session",
  "revoke-all-standing-grants", "revoke-standing-grant", "save-notification",
  "session-tool-toggle",
  "setting-menu-toggle", "settings-section", "show-key",
  "sign-in-start", "skill-add-confirm", "skill-add-pick", "skill-import",
  "skill-remove", "skill-rescan", "skill-row-toggle", "skill-toggle", "tool-row-toggle", "tool-toggle",
  "switch-profile", "test-notification",
  "trusted-folder-add", "trusted-folder-delete",
  ];

test("Settings keeps every button action wired before its handlers move", () => {
  for (const action of settingsActions) {
    expect(settings, `${action} has a dispatch branch`).toContain(`action === "${action}"`);
  }
  expect(settings + settingsViews).toContain("data-action=");
  expect(settings + settingsViews).not.toContain('data-action="revoke-workspace-policy"');
});

test("the shell keeps the controls whose wiring is split into named parts", () => {
  for (const control of [
    "chat-list-search", "chat-list-new",
    "chat-list-handle", "chat-list-resize", "shell-session-title",
  ]) expect(shell, control).toContain(control);
  for (const event of ["click", "keydown", "pointerdown", "pointermove", "pointerup"])
    expect(shell, event).toContain(event);
});
