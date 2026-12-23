// Item 3cx: a local model's score, the same in the first run and in Settings.
// The numbers and words come from the PC (internal/score); docs/SCORE.md is the formula.
export const html = (value) => String(value ?? "").replace(/[&<>\x22\x27]/g, (character) => `&#${character.charCodeAt(0)};`);
const tone = (share) => share >= 60 ? "good" : share >= 30 ? "warn" : "bad";
const kilo = (tokens) => tokens >= 1024 ? `${Math.round(tokens / 1024)}k` : String(tokens);

export function scoreRows(facts = {}) {
  const left = facts.memory_left_bytes;
  return [
    ["speed", facts.tokens_per_second > 0 ? `${facts.tokens_per_second >= 10 ? Math.round(facts.tokens_per_second) : facts.tokens_per_second.toFixed(1)} tok/s` : ""],
    ["first answer", facts.first_answer_ms > 0 ? `${(facts.first_answer_ms / 1000).toFixed(1)} s` : ""],
    ["room to think", facts.context_tokens > 0 ? kilo(facts.context_tokens) : ""],
    ["tool use", facts.tool_calls >= 0 ? `${facts.tool_calls} / 10` : ""],
    ["memory left", left >= 0 ? `${(left / 2 ** 30).toFixed(1)} GB` : ""],
  ];
}

export function scoreView(result, error = "", tag = "h1") {
  const score = result?.score;
  if (!score) return `<${tag}>It is connected, but not measured</${tag}><p class="first-run-warn">${html(error || result?.no_score || "The test did not finish.")}</p>`;
  const head = result.scored
    ? `<div class="score-number ${tone(score.score)}">${score.score}</div><${tag} class="score-line">${html(score.line)}</${tag}>`
    : `<${tag} class="score-line">No score: ${html(result.no_score || "one measurement is missing")}.</${tag}>`;
  const rows = scoreRows(score.facts).map(([name, value], i) => `<div class="score-row"><span>${name}</span><svg class="score-bar" viewBox="0 0 100 5" preserveAspectRatio="none" aria-hidden="true"><rect class="${tone(score.shares[i])}" width="${value ? Math.max(2, score.shares[i]) : 0}" height="5"/></svg><span class="score-value">${value || "not measured"}</span></div>`).join("");
  return `${head}<div class="score-rows">${rows}</div>${result.scored && score.suggestion ? `<p class="first-run-warn">${html(score.suggestion)}</p>` : ""}`;
}
