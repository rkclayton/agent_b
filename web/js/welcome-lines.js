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
  "The certificate is self-signed and proud.",
  "What's in /tmp stays in /tmp.",
  "Today's forecast: scattered exceptions.",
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

// welcomeMark is the angular B with its signal underscore.
export function welcomeMark(doc) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = doc.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "0 0 64 60"); svg.setAttribute("aria-hidden", "true"); svg.setAttribute("class", "chat-welcome-mark");
  const letter = doc.createElementNS(ns, "path");
  letter.setAttribute("d", "M21 9h25l12 10v8l-5 4 7 5v9l-9 7H21V9zm8 8v11h15l6-4v-3l-6-4H29zm0 18v9h19l4-3v-2l-7-4H29z");
  letter.setAttribute("fill-rule", "evenodd"); letter.setAttribute("class", "chat-welcome-letter");
  const signal = doc.createElementNS(ns, "path");
  signal.setAttribute("d", "M12 48h18v4H12z"); signal.setAttribute("class", "chat-welcome-signal");
  svg.append(letter, signal);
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
