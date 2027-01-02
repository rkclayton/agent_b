// Draws an offline picture for an answer.
export function drawOffline(spec, pages) {
  const page = pages.browser || pages.own;
  page.open("about:blank");
  page.draw(spec);
  return { picture: page.picture(page.pages - 1), opened: pages.browser ? "browser" : "own" };
}
