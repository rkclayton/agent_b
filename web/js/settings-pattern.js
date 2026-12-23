// Shared Settings layout. Labels are the page's existing static headings;
// body, actions and notes are rendered by the owning page.
export function patternGroup(label, body, action = "", note = "") {
  return `<section class="settings-pattern-group"><header class="settings-pattern-label"><h3>${label}</h3>${action}</header><div class="settings-pattern-card">${body}</div>${note ? `<p class="settings-pattern-note">${note}</p>` : ""}</section>`;
}

export function patternHeader(name, line, disabled) {
  return `<header class="settings-pattern-header"><div><h2>${name}</h2>${line}</div><div class="settings-pattern-actions"><span data-settings-change-count aria-live="polite"></span><button type="button" data-action="settings-discard" ${disabled ? "disabled" : ""}>Discard</button><button type="button" data-action="settings-save" ${disabled ? "disabled" : ""}>Save</button></div></header>`;
}

export function patternListRow(name, detail, controls, attributes = "") {
  return `<div class="settings-pattern-list-row" ${attributes}><div><strong>${name}</strong>${detail ? `<small>${detail}</small>` : ""}</div><div class="settings-pattern-list-actions">${controls}</div></div>`;
}
