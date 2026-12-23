// One presentation for the local quick test in setup and Settings.
export function scoreMarkup(score) {
  if (score.error) return '<p role="alert">The five measurements were unavailable. Try another model or start chatting.</p>';
  const rows = [["Speed", score.speed, "tok/s", 80], ["First answer", score.first_answer, "s", 60], ["Context", score.context, "tokens", 262144], ["Tool use", score.tools, "/ 10", 10], ["Memory left", score.memory, "GiB", 32]];
  return `<div class="setup-score">${Number(score.value)}</div><strong>${score.value < 40 ? "Slow. Try a smaller model." : score.value < 70 ? "Usable. Long tasks may feel slow." : "Good for local tasks."}</strong>${rows.map(([label,value,unit,max],index) => `<div class="setup-score-row"><span>${label}</span><progress max="${max}" value="${index===1 ? Math.max(0,max-Number(value)) : Number(value)}"></progress><span>${Number(value).toLocaleString(undefined,{maximumFractionDigits:2})} ${unit}</span></div>`).join("")}`;
}
