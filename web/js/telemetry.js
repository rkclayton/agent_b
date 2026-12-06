const CHARS_PER_TOKEN = 3.6;

export function liveTelemetry(session, now = Date.now()) {
  const telemetry = session?.activity?.stream;
  if (!telemetry || telemetry.done) return null;
  const ageSeconds = Math.max(0, Math.floor((now - telemetry.last_chunk_at) / 1000));
  const reasoningTokens = Math.ceil(telemetry.reasoning_chars / CHARS_PER_TOKEN);
  // item 34p: the average of this response since its first token; before the
  // first token there is no figure yet.
  const rate = telemetry.has_chunk && Number(telemetry.rate_started_at) > 0 ? Number(telemetry.rate || 0) : null;
  return { ageSeconds, reasoningTokens, rate, hasChunk: telemetry.has_chunk };
}

// item 34p: a finished call keeps a figure — the server's own recorded rate
// where it gave one (exact), else the last average of the stream (estimated).
export function finishedTelemetry(session) {
  const telemetry = session?.activity?.stream;
  if (!telemetry?.done) return null;
  const recorded = Number(telemetry.timings?.predicted_per_second);
  if (Number.isFinite(recorded) && recorded > 0) return { rate: Math.round(recorded), exact: true };
  const average = Number(telemetry.rate);
  return Number(telemetry.rate_started_at) > 0 && average > 0 ? { rate: average, exact: false } : { rate: null, exact: false };
}

export function recordedTelemetry(session) {
  const response = [...(session?.timeline || [])]
    .reverse()
    .find((event) => event.type === "model.response");
  if (!response) return null;
  const data = response.data || {};
  const rawRate = Number(data.timings?.predicted_per_second);
  return {
    reasoningTokens: Number(data.reasoning_tokens || 0),
    reasoningTokensEstimated: !!data.reasoning_tokens_estimated,
    rate: Number.isFinite(rawRate) && rawRate > 0 ? Math.round(rawRate) : null,
  };
}

// The Activity panel's model row while a call runs and once it has ended
// (item 34p): waiting before the first chunk, prefill while the prompt loads,
// the response's average rate while it streams, then the call's own figure.
export function modelReadout(session, now = Date.now(), number = (value) => Number(value || 0).toLocaleString("en-US")) {
  const telemetry = liveTelemetry(session, now);
  if (telemetry) {
    if (!telemetry.hasChunk)
      return `waiting ${telemetry.ageSeconds}s · think ~0 · rate —`;
    const progress = session?.activity?.progress;
    if (telemetry.rate === null && telemetry.reasoningTokens === 0 && progress?.total)
      return `prefill ${number(progress.cache || progress.processed || 0)}/${number(progress.total)} · chunk ${telemetry.ageSeconds}s`;
    const rate = telemetry.rate === null ? "rate —" : `~${telemetry.rate} tok/s`;
    return `chunk ${telemetry.ageSeconds}s · think ~${number(telemetry.reasoningTokens)} · ${rate}`;
  }
  const finished = finishedTelemetry(session);
  if (finished) return finished.rate === null ? "rate —" : `${finished.exact ? "" : "~"}${finished.rate} tok/s`;
  return "";
}
