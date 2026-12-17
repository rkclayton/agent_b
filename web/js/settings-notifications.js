let context;

export function renderNotificationsPage(pageContext) {
	context = pageContext;
	const { notificationStatus, notificationBusy, notificationEditing, notificationMessage, notificationAlarm, row, subhead, html, store = { config: {} } } = context;
	const configured = !!notificationStatus?.configured;
	const webhook = configured && !notificationEditing ? "<span>set</span>" : '<input id="discord-webhook-url" type="password" autocomplete="off" placeholder="https://discord.com/api/webhooks/…" aria-label="Discord webhook URL">';
	const phone = notificationStatus?.phone || "not paired";
	const config = store.config?.notifications || {};
	const switchFor = (path, on) => `<button type="button" class="switch ${on ? "on" : ""}" role="switch" aria-checked="${on ? "true" : "false"}" data-action="config-toggle" data-path="${path}" data-value="${!on}"><span></span></button>`;
	const desktop = store.headless ? row("desktop notifications", "Unavailable on a headless Linux host.") : `
		${row("on", switchFor("notifications.desktop", config.desktop ?? !!notificationStatus?.desktop))}
		${row("needs you", switchFor("notifications.desktop_needs_you", config.desktop_needs_you !== false))}
		${row("finished", switchFor("notifications.desktop_finished", config.desktop_finished !== false))}
		${row("scheduled results", switchFor("notifications.desktop_scheduled", config.desktop_scheduled !== false))}
		${row("test", `<button type="button" data-action="test-notification" data-id="desktop" ${notificationBusy ? "disabled" : ""}>Send test</button>`)}`;
	return `${subhead("This PC")}${desktop}
		${subhead("Phone")}
		${row("state", `<span>${html(phone === "ready" ? "on · ready" : `off · ${phone}`)}</span>`)}
		${row("test", `<button type="button" data-action="test-notification" data-id="phone" ${notificationBusy ? "disabled" : ""}>Send test</button>`)}
		${subhead("Discord")}
		${row("webhook", `<div class="settings-actions notification-actions">
			${webhook}
			${configured ? `<button type="button" data-action="change-notification" aria-expanded="${!!notificationEditing}" ${notificationBusy ? "disabled" : ""}>Change</button>` : ""}
			<button type="button" data-action="test-notification" data-id="discord" ${notificationBusy ? "disabled" : ""}>Send test</button>
			<button type="button" data-action="clear-notification" data-confirm="the Discord webhook" ${notificationBusy || !configured ? "disabled" : ""}>Remove</button>
		</div>`, notificationAlarm ? "invalid" : "")}
		${notificationMessage ? `<p class="settings-note ${notificationAlarm ? "alarm" : ""}">${html(notificationMessage)}</p>` : ""}`;
}
import { actionTable } from "./settings-action-table.js";

export const notificationActions = actionTable([
  "test-notification", "change-notification", "clear-notification",
]);
