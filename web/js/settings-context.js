let store, connectionList, number, choices, row, subhead, html;
function useSettingsContext(context) {
  ({ store, connectionList, number, choices, row, subhead, html } = context);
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
  return `${subhead("Default model context")}<div class="settings-field-grid" data-context-defaults>${number("context.summary_pct", "Default compact at (%)", automatic ? "" : summary, "any", false, automatic ? "90%" : "", false, "automatic-summary")}
    ${choices("context.accounting", "Count tokens", ["auto", "exact", "estimated"], choice, `<span class="control-note">${html(actual)}</span>`)}
    ${blocked ? `<p class="settings-note">/tokenize measured ${html(facts.tokenize_busy_ms || "?")} ms busy and may occupy the generation slot</p>` : ""}
    ${row("reserve", `<output>${active?.budget?.reserve ?? 0}</output>`)}
    ${row("ceiling", `<output>${active?.budget?.ceiling ?? 0}</output><span class="control-note">from connection ${html(connection?.label || "none")}</span>`)}</div>`;
}


export function renderContextPage(active, pageContext) {
  useSettingsContext(pageContext);
  return context(active);
}
