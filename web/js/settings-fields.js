// split from settings.js (item 3bh): a pure move
import { store } from "./bus.js";
import { html } from "./settings-save.js";
import { attr, connectionList, contextDrafts, detailTexts, draftKinds, drafts, errors, fieldBaselines, fieldNotes, probeMessages, render, revealedKeys, serverDraftPaths, shownKeys } from "./settings.js";
import { draftValue, selectedSampling } from "./settings-change.js";
import { settingsState } from "./settings-state.js";

// No sentence rides on a row or a heading, not even on hover (item 30v).
export function row(label, control, extra = "") {
  return `<div class="setting-row ${extra}"><label>${html(label)}</label><div>${control}</div></div>`;
}

export function subhead(label) {
  return `<div class="settings-subhead">${html(label)}</div>`;
}

// the one action proposes what it learned as SOFT values
// in the fields — context size, reasoning cap, effort and whether
// thinking is supported — and proposes into a field the operator has NOT changed,
// so pressing it again is safe and nothing typed is overwritten. (a3): a server
// offering exactly one model has it selected. Nothing here saves.
// the label follows the model when the operator has not named the
// connection himself the rule), and the values Test learned are
// re-proposed for the model now chosen.
export function fillFromPickedModel(id, model) {
  const connection = connectionList().find((x) => x.id === id);
  if (!connection) return;
  const prefix = `connections.${id}.`;
  const displayName = String(model).split(/[\\/]/).pop();
  // Untouched means: never edited in this session, and still the name the Add button
  // generated. A label the operator chose is never overwritten.
  const untouched = !drafts.has(prefix + "label") && (!connection.label || connection.label === connection.id);
  if (untouched && displayName) {
    drafts.set(prefix + "label", displayName);
    draftKinds.set(prefix + "label", "text");
  }
  const discovered = probeMessages.get(id) || {};
  const known = (connection.models || []).some((item) => item.model === model);
  const modelDefaults = discovered.modelDefaults?.[model];
  if (!known && modelDefaults && discovered.samplingLookup) {
    modelDefaults.pending=selectedSampling(id,current(prefix+"base_url",connection.base_url),current(prefix+"api_key",""),model).then(pair=>{
      if(pair) modelDefaults.sampling=pair;
      if(settingsState.open && drafts.get(prefix+"model")===model) render();
    });
  }
  if (!known && modelDefaults && !drafts.has(prefix + "context.n_ctx")) {
    drafts.set(prefix + "context.n_ctx", String(modelDefaults.context.n_ctx));
    draftKinds.set(prefix + "context.n_ctx", "number");
  }
  render();
}

export function switchContextDraft(id, next) {
  const prefix = `connections.${id}.`;
  const previous = drafts.get(prefix + "model") ?? connectionList().find(connection => connection.id === id)?.model ?? "";
  if (previous.trim() === next.trim()) return;
  const path = prefix + "context.n_ctx";
  const key = JSON.stringify([id, previous.trim()]);
  if (drafts.has(path) && !proposedFields.has(path)) {
    contextDrafts.set(key, drafts.get(path));
    if (contextDrafts.size > 64) contextDrafts.delete(contextDrafts.keys().next().value);
  }
  discardConnectionDrafts([path]);
  const restored = JSON.stringify([id, next.trim()]);
  if (contextDrafts.has(restored)) {
    drafts.set(path, contextDrafts.get(restored));
    draftKinds.set(path, "number");
    contextDrafts.delete(restored);
  }
}

function applyProposedValues(id, discovered) {
  const proposed = discovered?.proposed;
  if (!proposed) return;
  const prefix = `connections.${id}.`;
  const connection = connectionList().find((item) => item.id === id) || {};
  const propose = (path, value, kind, saved) => {
    if (value === undefined || value === null || value === "") return;
    if (drafts.has(prefix + path)) return;                       // the operator typed it
    if (saved !== undefined && saved !== null && saved !== "" && saved !== 0) return; // he saved it
    drafts.set(prefix + path, String(value));
    draftKinds.set(prefix + path, kind);
    proposedFields.add(prefix + path);
  };
  // the previously selected model STAYS selected when it is still offered —
  // a saved, working model is never replaced by the server listing, which would
  // silently rewrite a display name to a path and undo a tested connection. Only
  // an empty field is filled, and only when the server offers exactly one model.
  const models = Array.isArray(discovered.models) ? discovered.models : [];
  const saved = (connection.model || "").trim();
  const keeps = saved !== "" && (models.length === 0 || models.includes(saved));
  if (!keeps && !drafts.has(prefix + "model") && proposed.model_selected) {
    drafts.set(prefix + "model", proposed.model_selected);
    draftKinds.set(prefix + "model", "text");
  }
  if (proposed.context_source === "published" || proposed.context_source === "probed") {
    propose("context.n_ctx", proposed.n_ctx, "number", connection.context?.n_ctx);
    propose("reasoning.max_tokens", proposed.reasoning_max_tokens, "number", connection.reasoning?.max_tokens);
  }
  if (Array.isArray(proposed.valid_efforts) && proposed.effort) propose("reasoning.effort", proposed.effort, "text", "");
  // and the NAME, when the user has not given one. "server-2"
  // identifies nothing; the model it serves does. The same untouched rule as
  // fillFromPickedModel — never typed here, and still the id the Add button
  // generated — so pressing Test again never overwrites a name he chose.
  const labelUntouched = !drafts.has(prefix + "label") && (!connection.label || connection.label === connection.id);
  if (labelUntouched && proposed.label) {
    drafts.set(prefix + "label", proposed.label);
    draftKinds.set(prefix + "label", "text");
    proposedFields.add(prefix + "label");
  }
  if (proposedFields.size) settingsState.settingsSaveMessage = "Review proposed values";
}

export function applyRecommendedValues(id, answer) {
  const prefix = `connections.${id}.`;
  const labels = {
		"context.n_ctx": "context size",
		"reasoning.max_tokens": "reasoning cap",
		"reasoning.effort": "reasoning effort",
		reads_images: "reads images",
		"reasoning.preserve": "preserve",
	};
  const changed = [];
  for (const [path, value] of Object.entries(answer?.values || {})) {
    drafts.set(prefix + path, value);
    draftKinds.set(prefix + path, typeof value === "boolean" ? "boolean" : typeof value === "number" ? "number" : "text");
    fieldNotes.set(prefix + path, `Recommended: ${answer.sources?.[path] || "source unavailable"}`);
		changed.push(labels[path] || path.replaceAll("_", " "));
  }
  return changed;
}

export const proposedFields = new Set();
// which rows have just taken effect, so the row can say so.
export const appliedSettings = new Map();
export const actionDrafts = new Map();
// one anchored confirmation for every remove control. The operator:
// "the delete function the confirm is goofy dont change buttons like that in the
// same place, little pop up is fine very minimalistic."

export function current(path, fallback) {
  fieldBaselines.set(path, fallback);
  return drafts.has(path) ? drafts.get(path) : fallback ?? "";
}

export function currentValue(path, fallback) {
  fieldBaselines.set(path, fallback);
  if (!drafts.has(path)) return fallback;
  return draftValue(drafts.get(path), draftKinds.get(path));
}

export function issue(path) {
  return errors.get(path) || "";
}

function firstSentence(message) {
  const value = String(message || "").trim();
  const sentence = value.match(/^.*?[.!?](?:\s|$)/s);
  return (sentence ? sentence[0] : value.slice(0, 160)).trim();
}

export function errorMarkup(message, key, className = "field-error") {
  const full = String(message || "").trim();
  if (!full) return "";
  if (full.length <= 160) return `<p class="${attr(className)}">${html(full)}</p>`;
  detailTexts.set(key, full);
  return `<p class="${attr(className)}">${html(firstSentence(full))} <button type="button" class="error-details-link" data-action="error-details" data-detail-key="${attr(key)}">details</button></p>`;
}

export function discardConnectionDrafts(paths) {
  for (const path of paths) {
    serverDraftPaths.delete(path);
    drafts.delete(path);
    draftKinds.delete(path);
    proposedFields.delete(path);
    errors.delete(path);
  }
}

export function applySetting(path) {
  if (drafts.has(path) && settingsState.open) render();
}

export function field(path, label, control, alarm = false) {
  const problem = issue(path);
  const state = !problem && appliedSettings.has(path)
    ? '<span class="setting-applied" aria-live="polite">applied</span>' : "";
  const note = fieldNotes.get(path) ? `<p class="settings-note">${html(fieldNotes.get(path))}</p>` : "";
  return `${row(label, control + state, alarm || problem ? "invalid" : "")}${problem ? errorMarkup(problem, `field:${path}`) : note}`;
}

export function text(path, label, value, kind = "text") {
  return field(path, label, `<input class="setting-input" data-path="${attr(path)}" data-kind="${kind}" value="${attr(current(path, value))}">`);
}

export function number(path, label, value, step = "1", disabled = false, note = "", alarm = false, kind = "number") {
  const control = note ? `<span class="setting-number-shell">${numberControl(path, value, step, disabled, kind)}<span class="control-note">${html(note)}</span></span>` : numberControl(path, value, step, disabled, kind);
  return field(path, label, control, alarm);
}

export function numberControl(path, value, step = "1", disabled = false, kind = "number") {
  if (path.includes(".sampling.")) kind = "sampling";
  return `<input class="setting-input number" type="number" ${kind === "sampling" ? 'placeholder="server default"' : ""} step="${step}" data-path="${attr(path)}" data-kind="${kind}" value="${attr(current(path, value) ?? "")}" ${disabled ? "disabled" : ""}>`;
}

export function textarea(path, label, value) {
  return field(path, label, `<textarea class="setting-input" rows="8" data-path="${attr(path)}" data-kind="text">${html(current(path, value))}</textarea>`);
}

export function secret(connection, group, ids) {
  const id = connection.id;
  const path = `connections.${id}.api_key`;
  const shown = shownKeys.has(id);
  const value = drafts.get(path) ?? (shown ? revealedKeys.get(id) || "" : "");
  const stored = String(connection.api_key || "").includes("••••");
  return `<span class="secret-control"><input aria-label="API key" class="setting-input" type="${shown ? "text" : "password"}"
    autocomplete="off" data-server-key="${attr(group)}" data-server-ids="${attr(ids)}" data-server-field="api_key"
    data-kind="secret" value="${attr(value)}" placeholder="${stored ? "stored" : ""}"><button type="button" data-action="show-key"
    data-id="${attr(id)}">${shown ? "Hide" : "Show"}</button></span>`;
}

export function toggle(path, label, value, beside = "") {
  const selected = !!currentValue(path, value);
  return field(path, label, `<button type="button" role="switch" aria-checked="${selected}" aria-label="${attr(label)}" class="switch ${selected ? "on" : ""}" data-action="config-toggle" data-path="${attr(path)}" data-value="${selected ? "false" : "true"}"></button>${beside || ""}`);
}

export function choices(path, label, values, selected, beside = "") {
  if (values.length > 4) return selectSetting(path, label, values.map(value => [value, value]), selected);
  selected = currentValue(path, selected);
  return field(path, label, `<span class="choice-row">${values.map((value) => `<button type="button" class="${value === selected ? "selected" : ""}" data-action="config-choice" data-path="${attr(path)}" data-value="${attr(value)}">${html(value)}</button>`).join("")}</span>${beside || ""}`);
}

export function menuSetting(path, label, options, selected, extra = "") {
  selected = currentValue(path, selected);
  const appearance = (option) => `${option.face ? ` data-setting-face="${attr(option.face)}"` : ""}${option.color ? ` data-setting-colour="${attr(option.color)}"` : ""}`;
  if (!options.some(option => option.value === selected)) options = [...options, { value: selected, label: selected }];
  const color = options.find(option => option.value === selected)?.color;
  const swatch = color ? `<span class="setting-colour-swatch" data-colour-swatch="${attr(path)}" style="background-color:${attr(color)}" aria-hidden="true"></span>` : "";
  const select = `<select aria-label="${attr(label)}" class="setting-input ${extra}" data-path="${attr(path)}" data-kind="text">${options.map(option => `<option value="${attr(option.value)}" ${option.value === selected ? "selected" : ""}${appearance(option)}>${html(option.label)}${option.missing ? " · missing" : ""}</option>`).join("")}</select>`;
  return field(path,label,swatch ? `<span class="setting-colour-control">${swatch}${select}</span>` : select);
}

export function selectSetting(path, label, options, selected) {
	selected = currentValue(path, selected);
	return field(path, label, `<select class="setting-input" data-path="${attr(path)}" data-kind="text">${options.map(([value, text]) => `<option value="${attr(value)}" ${value === selected ? "selected" : ""}>${html(text)}</option>`).join("")}</select>`);
}

export function approvalChoices(selected) {
  selected = currentValue("approval.mode", selected);
  const displayed = selected === "off" ? "boundary-only" : selected;
  const modes = [
    ["boundary-only", "Tools run without generic confirmation; Windows still gates anything outside your permissions."],
    ["mutating", "Confirm every file write, edit, and shell command."],
    ["all", "Confirm every tool call."],
  ];
  const labels = { "boundary-only": "Outside the chat's folder", mutating: "File changes and commands", all: "Every tool" };
  return field("approval.mode", "Ask about", `<span class="choice-row">${modes.map(([value]) => `<button type="button" class="${value === displayed ? "selected" : ""}" data-action="config-choice" data-path="approval.mode" data-value="${value}">${labels[value]}</button>`).join("")}</span>`);
}

export function copyRow(label, value) {
  return row(label, `<span class="copy-value"><code title="${attr(value)}">${html(value || "—")}</code><button type="button" data-action="copy" data-value="${attr(value)}">copy</button></span>`);
}

export function connectionReason(connection) {
  const caps = connection.capabilities || {};
  const nctx = connection.context?.n_ctx || connection.capabilities?.n_ctx || store.connection_health?.[connection.id]?.window;
  if (!nctx) return "context unknown — enter the size";
  if (!caps.tool_calls) return "tool calling unavailable";
  if (caps.overflow_behavior === "truncate") return "server truncates context";
  if (!caps.streaming) return "streaming unavailable";
  if (store.config.context?.accounting === "exact" && !caps.tokenize)
    return "exact accounting requested but this server has no /tokenize";
  return "";
}

// item 34g: an info mark's tooltip is placed inside the window, at most 280px
// wide, before it opens on hover or keyboard focus.
// The nearest ancestor that makes a fixed element relative to itself (a
// transform, filter or containment), or the window.
function fixedFrame(node) {
	for (let element = node.parentElement; element; element = element.parentElement) {
		const style = getComputedStyle(element);
		if (style.transform !== "none" || style.filter !== "none" || /paint|layout|strict|content/.test(style.contain) || /transform|filter/.test(style.willChange)) {
			return element.getBoundingClientRect();
		}
	}
	return { left: 0, top: 0, right: innerWidth, bottom: innerHeight, width: innerWidth, height: innerHeight };
}

export function placeSettingTip(event) {
	const mark = event.target?.closest?.(".setting-tip");
	if (!mark) return;
	const place = () => {
		const rect = mark.getBoundingClientRect(), frame = fixedFrame(mark);
		const lo = { x: Math.max(0, frame.left) + 8, y: Math.max(0, frame.top) + 4 };
		const hi = { x: Math.min(innerWidth, frame.right) - 8, y: Math.min(innerHeight, frame.bottom) - 4 };
		const width = Math.min(280, hi.x - lo.x);
		const height = parseFloat(getComputedStyle(mark, "::after").height) || 96;
		const x = Math.max(lo.x, Math.min(rect.right - width, hi.x - width));
		// below the mark when it fits, otherwise above, always inside the frame
		const below = rect.bottom + 4, above = rect.top - 4 - height;
		const y = below + height <= hi.y || above < lo.y ? Math.max(lo.y, Math.min(below, hi.y - height)) : above;
		mark.style.setProperty("--tip-width", `${width}px`);
		mark.style.setProperty("--tip-x", `${x - frame.left}px`);
		mark.style.setProperty("--tip-y", `${y - frame.top}px`);
		mark.dataset.tipLeft = String(Math.round(x));
		mark.dataset.tipTop = String(Math.round(y));
	};
	place();
	requestAnimationFrame(place); // again once the tip is open and its height is known
}
