let store, connectionList, number, choices, row, subhead, html;
function useSettingsContext(context) {
  ({ store, connectionList, number, choices, row, subhead, html } = context);
}

function context(active) {
  const connection = connectionList().find((x) => x.id === active?.connection_id);
  const choice = store.config.context?.accounting || "auto";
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
  return `${subhead("Context")}<div data-context-advanced>${number("context.summary_pct", "summary threshold (%)", Math.round((store.config.context?.summary_pct || 0) * 100), "1", false, "", false, "percent")}</div>
    ${choices("context.accounting", "accounting", ["auto", "exact", "estimated"], choice, `<span class="control-note">${html(actual)}</span>`)}
    ${blocked ? `<p class="settings-note">/tokenize measured ${html(facts.tokenize_busy_ms || "?")} ms busy and may occupy the generation slot</p>` : ""}
    ${row("reserve", `<output>${active?.budget?.reserve ?? 0}</output>`)}
    ${row("ceiling", `<output>${active?.budget?.ceiling ?? 0}</output><span class="control-note">from connection ${html(connection?.label || "none")}</span>`)}`;
}


export function renderContextPage(active, pageContext) {
  useSettingsContext(pageContext);
  return context(active);
}
