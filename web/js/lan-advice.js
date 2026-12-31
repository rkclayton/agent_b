import { openCard } from "./card.js";
import { remoteWindow } from "./desktop-window.js";

let claiming = false, active = null;
export async function updateLANAdvice(document, api, available, remote = remoteWindow) {
  if (remote) return;
  if (!available) {
    if (!active?.querySelector("button:disabled")) active?.close();
    return;
  }
  if (claiming || active) return;
  claiming = true;
  try {
    const { advice } = await api("/api/broker", { action: "lan-advice" });
    if (advice !== "new" && advice !== "existing") return;
    const card = openCard(document, {
      kind: "advice", who: "agent_b noticed", close: false,
      say: advice === "new" ? "Let your phone connect over your own network?" : "Windows is blocking your phone on this network",
      box: "Faster, and it stays in your home or office. Windows will ask you once.",
      onClose: () => { if (active === card) active = null; },
      actions: [
        { label: "Allow", tone: "go", deliberate: true, run: async () => {
          await api("/api/broker", { action: "lan-allow" });
          card.close();
        } },
        { label: "Not now", tone: "no", run: () => card.close() },
      ],
    });
    active = card;
  } finally {
    claiming = false;
  }
}
