import assert from "node:assert/strict";
import test from "node:test";

import { finishedTelemetry, liveTelemetry, modelReadout, recordedTelemetry } from "./telemetry.js";

test("live telemetry projects chunk age, reasoning, and a recent rate", () => {
  const session = { activity: { stream: { last_chunk_at: 3000, started_at: 1000, reasoning_chars: 9, has_chunk: true, done: false, rate: 2, rate_started_at: 1500 } } };
  assert.deepEqual(liveTelemetry(session, 4000), { ageSeconds: 1, reasoningTokens: 3, rate: 2, hasChunk: true });
});

test("live telemetry counts Unicode characters rather than UTF-16 units", () => {
  const session = { activity: { stream: { last_chunk_at: 2000, started_at: 1000, reasoning_chars: 4, has_chunk: true, done: false, rate: 1, rate_started_at: 1500 } } };
  assert.equal(liveTelemetry(session, 3000).reasoningTokens, 2);
});

test("snapshot directly carries active stream telemetry", () => {
  const session = { activity: { stream: { last_chunk_at: 2000, started_at: 1000, reasoning_chars: 8, has_chunk: true, done: false, rate: 2, rate_started_at: 1500 } } };
  assert.equal(session.activity.stream.reasoning_chars, 8);
  assert.equal(session.activity.stream.done, false);
});

test("replay telemetry is explicitly final recorded data", () => {
  const session = { timeline: [{
    type: "model.response",
    data: { reasoning_tokens: 1847, reasoning_tokens_estimated: true, timings: { predicted_per_second: 23.6 } },
  }] };
  assert.deepEqual(recordedTelemetry(session), { reasoningTokens: 1847, reasoningTokensEstimated: true, rate: 24 });
});

// Item 34p: the model row through waiting, prefill, streaming and done.
test("the model row shows this response's average rate, then the call's own figure", () => {
  const stream = (extra) => ({ activity: { stream: { started_at: 1000, last_chunk_at: 1000, reasoning_chars: 0, has_chunk: false, done: false, rate: 0, rate_started_at: 0, ...extra } } });
  assert.equal(modelReadout(stream({}), 4000), "waiting 3s · think ~0 · rate —");
  assert.equal(modelReadout({ ...stream({ has_chunk: true, last_chunk_at: 3000 }), activity: { ...stream({ has_chunk: true, last_chunk_at: 3000 }).activity, progress: { total: 2000, processed: 500 } } }, 4000), "prefill 500/2,000 · chunk 1s");
  const streaming = stream({ has_chunk: true, last_chunk_at: 9000, rate_started_at: 5000, rate: 25, reasoning_chars: 36 });
  assert.equal(modelReadout(streaming, 9500), "chunk 0s · think ~10 · ~25 tok/s");
  assert.doesNotMatch(modelReadout(streaming, 9500), /rate —/);
  assert.equal(modelReadout(stream({ done: true, has_chunk: true, rate_started_at: 5000, rate: 25, timings: { predicted_per_second: 31.6 } })), "32 tok/s");
  assert.equal(modelReadout(stream({ done: true, has_chunk: true, rate_started_at: 5000, rate: 25 })), "~25 tok/s");
  assert.equal(modelReadout(stream({ done: true, has_chunk: true })), "rate —");
  assert.deepEqual(finishedTelemetry(stream({ done: false })), null);
});
