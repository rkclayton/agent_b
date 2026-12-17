// item 388: a run's time reads 48s, 32m 01s, 1h 05m wherever a run time is shown
export function formatRunTime(milliseconds) {
  const seconds = Math.max(0, Math.floor(Number(milliseconds || 0) / 1000));
  const pad = (value) => String(value).padStart(2, "0");
  if (seconds < 60) return `${seconds}s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ${pad(seconds % 60)}s`;
  return `${Math.floor(seconds / 3600)}h ${pad(Math.floor(seconds / 60) % 60)}m`;
}

export function formatEndedRunTime(milliseconds) {
  const value = Number(milliseconds);
  if (!Number.isFinite(value) || value < 60_000) return "<1 min";
  const minutes = Math.round(value / 60_000);
  if (minutes < 60) return `${minutes} min`;
  const remainder = minutes % 60;
  return `${Math.floor(minutes / 60)} hr${remainder ? ` ${remainder} min` : ""}`;
}

export function formatDuration(milliseconds) {
  if (milliseconds === undefined || milliseconds === null || !Number.isFinite(Number(milliseconds))) return "";
  const value = Math.max(0, Number(milliseconds));
  return value >= 1000 ? `${(value / 1000).toFixed(1)} s` : `${Math.round(value)} ms`;
}
