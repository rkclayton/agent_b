// Item 36g (34b check 3): the sayings an empty new chat shows above the composer. Bundled,
// drawn without a model call.
export const WELCOME_LINES = [
  "Hold my beer, I got this.",
  "What do you need today, technoboss?",
  "we all test in prod",
  "It was DNS.",
  "Works on my machine. Which is this one.",
  "That warning has seniority.",
  "Who named this folder final_final?",
  "The fix was one line. Finding it was Tuesday.",
  "I brought receipts. They're in the logs.",
  "There's no place like 127.0.0.1.",
  "Temporary fix, installed permanently.",
  "How emotionally attached are we to this printer?",
  "Have you tried turning it off and on again?",
  "The cloud is someone else's computer.",
  "Did you check the cable?",
  "It's not a bug, it's undocumented.",
  "The backups are fine. Probably.",
  "Somewhere a semicolon is missing.",
  "Ticket closed: could not reproduce.",
  "Who touched the firewall?",
  "Ship it Friday? Bold.",
  "Caching: the easy part was naming it.",
  "That log line is lying to you.",
  "Restarting fixes everything once.",
  "Is the database up, or just pretending?",
  "Rollback plan: hope.",
  "The intern has root again.",
  "Nobody reads the README. I do.",
  "Latency is a feeling.",
  "Merge conflicts build character.",
  "Your password expired while you read this.",
  "Did we try the other port?",
  "Every server is a pet eventually.",
  "Off by one, again.",
  "The test passed. The test was wrong.",
  "What does this cron job even do?",
  "Legacy code: still paying rent.",
  "Has anyone seen the admin password?",
  "Spreadsheets are databases in denial.",
  "I'll just read the stack trace.",
  "That's a feature flag, not a plan.",
  "The VPN is up. The VPN is down.",
  "Disk full. Again.",
  "Who needs sleep when there's a pager?",
  "The printer knows what you did.",
  "Comment says one thing, code says another.",
  "Is it plugged in? Humor me.",
  "Change freeze, melted.",
  "One more config file, said everyone.",
  "Kernel panic is a mood.",
  "I'll grep for it.",
  "Ten tabs open. Let's add one.",
  "The SSL cert expires at midnight. Of course.",
  "Did you clear the cache?",
  "Wi-Fi strength: hopeful.",
  "Help desk, how can I reboot you?",
  "Error 418: still a teapot.",
  "The wiki is from 2014.",
  "Let me check the event viewer.",
  "Who scheduled the update for 9 a.m.?",
  "Root cause: optimism.",
  "This query needs an index. And a hug.",
  "Hardware: the part you can kick.",
  "Packets lost, never found.",
  "The fan is louder than the meeting.",
  "TODO: remove this TODO.",
  "We have monitoring. Nobody watches it.",
  "Let's not touch the mainframe.",
  "The fix is in staging. Staging is down.",
  "What's the subnet mask again?",
  "A null walks into a bar.",
  "Ping says yes. App says no.",
  "That dependency has a dependency.",
  "Upgrade now, regret later?",
  "Logs rotate. Problems don't.",
  "Blame says it was you.",
  "Rebooting the router builds trust.",
  "Who left debug on?",
  "The deadline moved. Toward us.",
  "Let's read the error message first.",
  "Is this tab or spaces territory?",
  "Uptime is a lifestyle.",
  "RAID is not a backup.",
  "The script works if you don't look at it.",
  "Another day, another driver update.",
  "Did someone say race condition?",
  "That's a lot of yellow in the dashboard.",
  "Ask me about the escalation path.",
  "Turned off auto-save? Brave.",
  "Patch Tuesday, Wednesday cleanup.",
  "This regex is now load-bearing.",
  "Coffee first, then the outage.",
  "The UPS beeped. Everyone panicked.",
  "Did it ever work, or did we assume?",
  "Unplug it, count to ten, believe.",
  "The vendor says it's our network.",
  "The network says it's the vendor.",
  "Let me SSH into my feelings.",
  "Every quick question takes an hour.",
  "Who's on call? Not me, I hope.",
  "This could have been a shell script.",
  "Timeouts: the polite failure.",
  "Let's write it down this time.",
  "What's in /tmp stays in /tmp.",
  "Today's forecast: scattered exceptions.",
  "The bug brought a friend.",
  "My backup plan has a backup.",
  "The printer has declined the meeting.",
  "One more log line should do it.",
  "That was the staging coffee.",
  "One tab is playing music. Good luck.",
  "I found the missing semicolon in the comments.",
  "The status page is down for maintenance.",
  "That cable was load-bearing.",
  "The build passed while you were looking away.",
  "The USB plug took three tries again.",
  "I named the branch before I knew the problem.",
  "That fan just joined the meeting.",
  "The printer has requested a paper trail.",
  "A clean desk is a suspiciously large drawer.",
];

const KEY = "agentb.welcome";
const KEPT = 64;

// drawLine returns the chat's saying: the one it already has, or the next from a shuffled
// pool kept in storage, exhausted before it repeats, never the same twice in a row across
// a reshuffle. The record of chats is bounded to the newest KEPT.
export function drawLine(chatID, storage = globalThis.localStorage, random = Math.random, lines = WELCOME_LINES) {
  let state = {};
  try { state = JSON.parse(storage?.getItem(KEY) || "{}") || {}; } catch {}
  const chats = Array.isArray(state.chats) ? state.chats.filter((entry) => Array.isArray(entry) && entry.length === 2) : [];
  const kept = chats.find(([id]) => id === chatID);
  if (kept && lines[kept[1]] !== undefined) return lines[kept[1]];
  let pool = Array.isArray(state.pool) ? state.pool.filter((index) => Number.isInteger(index) && index >= 0 && index < lines.length) : [];
  if (!pool.length) {
    pool = lines.map((_, index) => index);
    for (let index = pool.length - 1; index > 0; index--) { const swap = Math.floor(random() * (index + 1)); [pool[index], pool[swap]] = [pool[swap], pool[index]]; }
    if (pool.length > 1 && pool[0] === state.last) pool.push(pool.shift());
  }
  const chosen = pool.shift();
  const next = { pool, last: chosen, chats: [...chats.filter(([id]) => id !== chatID), [chatID, chosen]].slice(-KEPT) };
  try { storage?.setItem(KEY, JSON.stringify(next)); } catch {}
  return lines[chosen];
}

// welcomeMark uses the angular lowercase lettering and its signal underscore.
const word = [
  ["0", "M2 22h19l9 8v22h-8v-2l-3 2H8l-8-7v-6l8-7h14v-2l-2-2H2zM8 39v4l2 2h12v-8H10z"],
  ["35", "M8 22h22v34l-6 6H4v-8h18v-2H8l-8-7V30zM8 31v10l3 3h11V30H9z"],
  ["70", "M8 22h14l8 8v11H8v3l2 2h20v6H8l-8-8V30zM8 30v4h14v-2l-2-2z"],
  ["105", "M0 52V22h22l8 8v22h-8V30H8v22z"],
  ["140", "M8 12h8v10h10v8H16v14h10v8H14l-6-6V30H2v-8h6z"],
];
export function welcomeMark(doc) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = doc.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "-6 0 231 70"); svg.setAttribute("aria-hidden", "true"); svg.setAttribute("class", "chat-welcome-mark");
  for (const [x, d] of word) {
    const letter = doc.createElementNS(ns, "path");
    letter.setAttribute("d", d); letter.setAttribute("transform", `translate(${x})`);
    letter.setAttribute("fill-rule", "evenodd"); letter.setAttribute("class", "chat-welcome-letter");
    svg.append(letter);
  }
  // The logo's paths span y=4..17. Align them with the t (y=12..52).
  for (const [id, className] of [["capital-b", "chat-welcome-letter"], ["underscore", "chat-welcome-signal"]]) {
    const part = doc.createElementNS(ns, "use");
    part.setAttribute("href", "/static/assets/mark.svg#" + id);
    part.setAttribute("transform", "translate(190 12) scale(" + 40 / 13 + ") translate(-6 -4)");
    part.setAttribute("class", className);
    svg.append(part);
  }
  return svg;
}

const shown = new Map();
// welcomeFor keeps one element per chat, so a redraw reuses it and the underscore fades in once.
export function welcomeFor(doc, chatID) {
  const existing = shown.get(chatID);
  if (existing) return existing;
  const box = doc.createElement("div");
  box.className = "chat-welcome";
  box.dataset.layoutItem = "";
  const saying = doc.createElement("p");
  saying.className = "chat-welcome-line";
  saying.textContent = drawLine(chatID);
  box.append(welcomeMark(doc), saying);
  box.addEventListener("animationend", () => box.classList.add("settled"), { once: true });
  shown.set(chatID, box);
  if (shown.size > KEPT) shown.delete(shown.keys().next().value);
  return box;
}
