const aliases = {
  powershell: "ps", pwsh: "ps", ps1: "ps",
  python: "py", py: "py",
  javascript: "js", js: "js", jsx: "js", typescript: "js", ts: "js", tsx: "js",
  go: "go", golang: "go", json: "json",
};

const words = {
  ps: "begin break catch class continue data do dynamicparam else elseif end enum exit filter finally for foreach from function if in param process return switch throw trap try until using while workflow",
  py: "and as assert async await break case class continue def del elif else except False finally for from global if import in is lambda match None nonlocal not or pass raise return True try while with yield",
  js: "abstract as async await break case catch class const continue default delete do else enum export extends false finally for from function get if implements import in instanceof interface let new null of private protected public readonly return satisfies set static super switch this throw true try type typeof undefined var void while yield",
  go: "break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var nil true false iota",
  json: "true false null",
};

const rules = {
  ps: new RegExp(String.raw`(?<comment><#[\s\S]*?(?:#>|$)|#[^\n]*)|(?<string>"(?:\x60[\s\S]|[^"\x60])*"?|'(?:''|[^'])*'?)|(?<variable>\$[\w:]+)|(?<number>\b(?:0x[\da-f]+|\d+(?:\.\d+)?)(?:e[+-]?\d+)?\b)|(?<word>\b[A-Za-z_]\w*\b)`, "gi"),
  py: new RegExp(String.raw`(?<comment>#[^\n]*)|(?<string>"""[\s\S]*?(?:"""|$)|'''[\s\S]*?(?:'''|$)|"(?:\\[\s\S]|[^"\\\n])*"?|'(?:\\[\s\S]|[^'\\\n])*'?)|(?<number>\b(?:0[xob][\da-f_]+|\d(?:[\d_]*\d)?(?:\.\d+)?)(?:e[+-]?\d+)?\b)|(?<word>\b[A-Za-z_]\w*\b)`, "gi"),
  js: new RegExp(String.raw`(?<comment>\/\/[^\n]*|\/\*[\s\S]*?(?:\*\/|$))|(?<string>"(?:\\[\s\S]|[^"\\\n])*"?|'(?:\\[\s\S]|[^'\\\n])*'?|\x60(?:\\[\s\S]|[^\x60\\])*\x60?)|(?<number>\b(?:0[xob][\da-f_]+|\d+(?:\.\d+)?)(?:e[+-]?\d+)?n?\b)|(?<word>\b[A-Za-z_$][\w$]*\b)`, "gi"),
  go: new RegExp(String.raw`(?<comment>\/\/[^\n]*|\/\*[\s\S]*?(?:\*\/|$))|(?<string>"(?:\\[\s\S]|[^"\\\n])*"?|'(?:\\[\s\S]|[^'\\\n])*'?|\x60[^\x60]*\x60?)|(?<number>\b(?:0[xob][\da-f_]+|\d+(?:\.\d+)?)(?:e[+-]?\d+)?\b)|(?<word>\b[A-Za-z_]\w*\b)`, "gi"),
  json: new RegExp(String.raw`(?<string>"(?:\\[\s\S]|[^"\\\n])*"?)|(?<number>-?\b\d+(?:\.\d+)?(?:e[+-]?\d+)?\b)|(?<word>\b[a-z]+\b)`, "g"),
};

const keywords = Object.fromEntries(Object.entries(words).map(([language, list]) => [language, new Set(list.split(" "))]));

export function renderCode(document, pre, value, language) {
  const key = Object.hasOwn(aliases, language.toLowerCase()) ? aliases[language.toLowerCase()] : "";
  if (!key || value.length > 24 * 1024) {
    pre.textContent = value;
    return;
  }
  let at = 0;
  let tokens = 0;
  for (const match of value.matchAll(rules[key])) {
    const literal = match[0], group = match.groups;
    const word = key === "ps" ? literal.toLowerCase() : literal;
    const style = group.comment ? "comment" : group.string ? "string" : group.number ? "number"
      : group.variable ? "variable" : keywords[key].has(word) ? "keyword" : "";
    if (!style) continue;
    if (++tokens > 1500) break;
    if (match.index > at) pre.append(document.createTextNode(value.slice(at, match.index)));
    const span = document.createElement("span");
    span.className = "code-token-" + style;
    span.textContent = literal;
    pre.append(span);
    at = match.index + literal.length;
  }
  if (at < value.length) pre.append(document.createTextNode(value.slice(at)));
}
