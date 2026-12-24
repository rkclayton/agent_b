import { readFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { splitSource } from "../split-sources.mjs";

const settings = splitSource("settings.js");
const shell = await readFile(new URL("../../web/js/shell.js", import.meta.url), "utf8");

test("the shell keeps the controls whose wiring is split into named parts", () => {
  for (const control of [
    "chat-list-search", "chat-list-new",
    "chat-list-handle", "chat-list-resize", "shell-session-title",
  ]) expect(shell, control).toContain(control);
  for (const event of ["click", "keydown", "pointerdown", "pointermove", "pointerup"])
    expect(shell, event).toContain(event);
});
