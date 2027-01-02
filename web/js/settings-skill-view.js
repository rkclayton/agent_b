import { patternGroup } from "./settings-pattern.js";

const stamp = value => value ? new Date(value).toLocaleString() : "Never";
const dateOf = id => `${id.slice(0,4)}-${id.slice(4,6)}-${id.slice(6,11)}:${id.slice(11,13)}:${id.slice(13,15)}Z`;

export function skillDocument(view, context, skill, owner, on) {
  const { html, attr } = context;
  const { doc, draft, editing, version, error } = view;
  const button = (label, action, id = "") => `<button type="button" data-action="document-${action}" data-id="${attr(id)}">${html(label)}</button>`;
  const actions = [button("Back", "back")];
  if (doc && !version) {
    actions.push(button("Open folder", "folder"), editing ? button("Cancel", "cancel") : button("Edit", "edit"));
    if (doc.Override && !editing) actions.push(button("Go back to the included one", "reset"));
  }
  if (version) actions.push(button("Restore this", "restore"));
  const alert = [error, skill?.reason, ...(skill?.warnings || [])].filter(Boolean).map(line => `<p class="alarm" role="alert">${html(line)}</p>`).join("");
  const wrap = body => patternGroup(html(view.name), `<div class="skill-document">${alert}${body}</div>`, `<div class="settings-actions skill-controls">${actions.join("")}</div>`);
  if (!doc) return wrap(error ? "" : "Loading…");
  const text = (key, value, label) => editing
    ? `<textarea aria-label="${attr(label)}" data-skill-text="${attr(key)}" rows="8" spellcheck="false">${html(draft.get(key) ?? value).replace(/^\n/, "\n\n")}</textarea>`
    : `<pre>${html(value).replace(/^\n/, "\n\n")}</pre>`;
  const desc = editing ? `<label>Description <textarea data-skill-text="" rows="4">${html(draft.get("") ?? doc.Description)}</textarea></label>` : `<p>${html(doc.Description)}</p>`;
  const origin = version ? "Earlier version · " + stamp(dateOf(version))
    : owner ? `Written by ${owner.name} · ${new Date(doc.Modified).toLocaleDateString()}`
    : doc.Included ? "Included with agent_b" : doc.Override ? "Changed by you. Updates to agent_b no longer change this skill." : "Added by you";
  const dest = skill?.capture_kind?.destination;
  const fields = (items = []) => items.map(f => `<li>${html(f.name)} · ${html(f.type)}${f.required ? " · required" : ""}${f.fields ? `<ul>${fields(f.fields)}</ul>` : ""}</li>`).join("");
  const capture = dest ? `<h4>Fields</h4><ul>${fields(doc.Fields || [])}</ul><p>Sends to ${html(dest.service || dest.folder || "Captures/" + dest.name)} ${dest.service && !version ? '<button type="button" data-action="settings-section" data-id="credentials">Connectors</button>' : ""}</p>` : "";
  const files = (doc.Files || []).map(f => {
    const opened = view.file === f.Name;
    const name = f.Text == null ? html(f.Name) : button(opened ? "Close " + f.Name : f.Name, "file", f.Name);
    return `<div>${name} · ${f.Size} bytes${f.Script ? "<p>The agent can run this. Your approval rule for commands applies.</p>" : ""}${opened ? text(f.Name, f.Text, f.Name) : ""}</div>`;
  }).join("");
  const versions = !editing && !version && doc.Versions?.length ? `<h4>Earlier versions</h4><div class="skill-versions">${doc.Versions.map(id => button(stamp(dateOf(id)), "version", id)).join("")}</div>` : "";
  return wrap(`${desc}<p>${html(origin)}</p><p>On for · ${html(on || "None")}</p><p>Last read · ${html(stamp(skill?.last_read))}</p>${capture}<h4>Instructions</h4>${text("SKILL.md", doc.Instructions, "Instructions")}${files ? "<h4>Files</h4>" + files : ""}${versions}`);
}
