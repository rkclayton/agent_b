export function externalHTTPLink(document, destination, label = "") {
  let url;
  try { url = new URL(destination); }
  catch { return null; }
  if (!["http:", "https:"].includes(url.protocol) || url.username || url.password) return null;
  const link = document.createElement("a");
  link.setAttribute("href", url.href);
  link.setAttribute("target", "_blank");
  link.setAttribute("rel", "noopener noreferrer");
  link.textContent = label;
  return link;
}
