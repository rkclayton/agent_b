import { patternGroup } from "./settings-pattern.js";

let context;

export function renderNotificationsPage(pageContext) {
	context = pageContext;
	const { notificationStatus, notificationBusy, notificationEditing, notificationMessage, notificationAlarm, row, html, store = { config: {} } } = context;
	const configured = !!notificationStatus?.configured;
	const webhook = configured && !notificationEditing ? "<span>set</span>" : '<input id="discord-webhook-url" type="password" autocomplete="off" placeholder="https://discord.com/api/webhooks/…" aria-label="Discord webhook URL">';
	const phone = notificationStatus?.phone || "not paired";
	const config = store.config?.notifications || {};
	const switchFor = (path, on) => { on = context.currentValue(path, on); return `<button type="button" class="switch ${on ? "on" : ""}" role="switch" aria-checked="${on ? "true" : "false"}" data-action="config-toggle" data-path="${path}" data-value="${!on}"><span></span></button>`; };
	const test = id => `<button type="button" data-action="test-notification" data-id="${id}" ${notificationBusy ? "disabled" : ""}>Send test</button>`;
	const desktop = store.headless && !store.native_desktop ? "" : patternGroup("This PC",`
		${row("On", switchFor("notifications.desktop", config.desktop ?? !!notificationStatus?.desktop))}
		${row("Needs you", switchFor("notifications.desktop_needs_you", config.desktop_needs_you !== false))}
		${row("Finished", switchFor("notifications.desktop_finished", config.desktop_finished !== false))}
		${row("Scheduled results", switchFor("notifications.desktop_scheduled", config.desktop_scheduled !== false))}
		`,test("desktop"));
	return desktop + patternGroup("Phone",row("State", `<span class="account-status"><span class="lamp ${phone === "ready" ? "live" : ""}"></span>${html(phone === "ready" ? "on · ready" : `off · ${phone}`)}</span>`),test("phone")) + patternGroup("Discord",`
		${row("Webhook", `<div class="settings-actions notification-actions">
			${webhook}
			${configured ? `<button type="button" data-action="change-notification" aria-expanded="${!!notificationEditing}" ${notificationBusy ? "disabled" : ""}>Change</button>` : ""}
			${test("discord")}
			<button type="button" data-action="clear-notification" data-confirm="the Discord webhook" ${notificationBusy || !configured ? "disabled" : ""}>Remove</button>
		</div>`, notificationAlarm ? "invalid" : "")}
		${notificationMessage ? `<p class="settings-note ${notificationAlarm ? "alarm" : ""}">${html(notificationMessage)}</p>` : ""}`);
}
import { actionTable } from "./settings-action-table.js";

export const notificationActions = actionTable([
  "test-notification", "change-notification", "clear-notification",
]);
