const marks = {
  permission: {
    label: "Waiting for your permission",
    svg: '<rect x="2.2" y="4.6" width="5.6" height="4" rx=".8"/><path d="M3.4 4.6V3.3a1.6 1.6 0 0 1 3.2 0v1.3"/>',
  },
  question: {
    label: "Asked you a question",
    svg: '<path d="M3.2 3.6a1.9 1.9 0 1 1 2.6 1.8c-.6.3-.8.6-.8 1.2"/><path d="M5 8.6v.1"/>',
  },
};

export function attentionKind(counts) {
  return counts.permission ? "permission" : counts.question ? "question" : "";
}

export function addAttentionBadge(host, heading) {
  const badge = host.ownerDocument.createElement("span");
  badge.className = "chat-attention-badge";
  badge.hidden = true;
  badge.setAttribute("aria-hidden", "true");
  host.append(badge);
  const idleTitle = heading?.title;
  let shown = "";
  return (kind) => {
    const mark = marks[kind];
    const label = mark?.label || "";
    if (shown === kind) return label;
    shown = kind;
    badge.hidden = !mark;
    badge.title = label;
    badge.dataset.waitKind = kind;
    badge.innerHTML = mark ? `<svg viewBox="0 0 10 10">${mark.svg}</svg>` : "";
    if (heading) {
      const title = [idleTitle, label].filter(Boolean).join(" · ");
      if (title) heading.title = title;
      else heading.removeAttribute("title");
      if (label) heading.setAttribute("aria-description", label);
      else heading.removeAttribute("aria-description");
    }
    return label;
  };
}
