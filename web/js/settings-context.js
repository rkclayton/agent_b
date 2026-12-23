import { patternGroup } from "./settings-pattern.js";

let store, connectionList, number, choices, row, html;
function useSettingsContext(context) {
  ({ store, connectionList, number, choices, row, html } = context);
}

function context(active) {
  const connection = connectionList().find((x) => x.id === active?.connection_id);
  const choice = store.config.context?.accounting || "auto";
  const summary = Number(((store.config.context?.summary_pct ?? .90) * 100).toPrecision(12));
  const automatic = summary === 90;
  let actual = "estimated — no active connection";
  if (connection) {
    actual = choice === "estimated"
      ? "estimated — by choice"
      : connection.capabilities?.tokenize
        ? "exact — /tokenize available"
        : "estimated — no /tokenize on this connection";
  }
  const facts = store.serving_facts || {};
  const blocked = ["yes", "partial"].includes(facts.tokenize_blocks_on_slot);
  return patternGroup("Defaults for every model",`<div data-context-defaults class="settings-pattern-card">${number("context.summary_pct", "Compact at (%)", automatic ? "" : summary, "any", false, automatic ? "90% · auto" : "", false, "automatic-summary")}
    ${row("Usable context", `<span class="setting-readout"><output>${active?.budget?.ceiling?.toLocaleString() ?? "—"}</output><span class="control-note">${html(connection?.label || "no active model")}</span></span>`)}
    ${row("Reply room", `<span class="setting-readout"><output>${active?.budget?.reserve?.toLocaleString() ?? "—"}</output><span class="control-note">auto</span></span>`)}
    ${choices("context.accounting", "Count tokens", ["auto", "exact", "estimated"], choice)}</div>
    `, "", `${html(actual)}${blocked ? ` · /tokenize measured ${html(facts.tokenize_busy_ms || "?")} ms busy and may occupy the generation slot` : ""}`);
}


export function renderContextPage(active, pageContext) {
  useSettingsContext(pageContext);
  return context(active);
}
