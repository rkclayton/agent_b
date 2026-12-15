// Item 35e: a failed request is named in telemetry by its path family — the first word after
// /api/, from this fixed list — and never by its path, an id or a query. The program's routes
// and internal/web/ui_error_family.go hold the same list; a test keeps the three equal.
export const REQUEST_FAMILIES = Object.freeze(["agent-memory", "agents", "app-close", "approve", "attachments", "broker", "browser-data", "browser-session", "chat-mirror", "chats", "code", "config", "connections", "connectors", "credentials", "delivered-svg", "diagnostics", "eval", "events", "exchange-files", "feedback", "file-undo", "files", "folder-picker", "fonts", "hardening", "header-state", "host-window", "images", "local-detection", "message", "model", "model-install", "navigation-measurements", "navigation-starts", "navigation-suppressions", "notifications", "open-file", "open-folder", "operator-files", "page-health", "phone-access", "profiles", "prompt-inspection", "release-history", "repositories", "runs", "schedules", "service-account", "sessions", "shell-credential", "sign-in-start", "skills", "speech", "standing-grants", "state", "stats", "stop", "storage-usage", "tools", "ui-errors", "update", "visualization-workbook", "workspaces"]);

const known = new Set(REQUEST_FAMILIES);

export function requestFamily(path) {
	const match = /^\/api\/([a-z0-9_-]+)/.exec(String(path || ""));
	return match && known.has(match[1]) ? match[1] : "other";
}
