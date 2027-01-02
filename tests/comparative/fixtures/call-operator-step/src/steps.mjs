// Counts the steps a command line runs, as the chat lists them.
function tokenize(part) {
  return part.match(/'[^']*'|"[^"]*"|[^\s]+/g) || [];
}

function splitCommands(line) {
  const parts = [];
  let current = "";
  let quote = "";
  for (const ch of line) {
    if (quote) { current += ch; if (ch === quote) quote = ""; continue; }
    if (ch === "'" || ch === '"') { quote = ch; current += ch; continue; }
    if (ch === ";") { parts.push(current); current = ""; continue; }
    current += ch;
  }
  parts.push(current);
  return parts.filter((part) => part.trim());
}

export function countSteps(line) {
  let steps = 0;
  for (const part of splitCommands(line)) {
    const tokens = tokenize(part.trim());
    if (!tokens.length) continue;
    // The call operator leads a command, so it is counted as a step of its own.
    if (tokens[0] === "&") steps += 1;
    steps += 1;
  }
  return steps;
}
