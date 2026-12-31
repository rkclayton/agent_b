import { api, store } from "./bus.js";
import { openCard, requestText } from "./card.js";

const endpoint = "/api/broker/desktop";
let view = {};
let inFlight;

export const desktopMachineView = () => view;
export const desktopEnabled = () => !!store.config.agent_network?.desktop_enabled && !store.replay;
export const canEnrollDesktop = account => !store.replay && !!account.device_state &&
  (desktopEnabled() || account.device_state === "pending" || !!view.joining);

export function refreshDesktopMachines() {
  if (store.replay) {
    view = {};
    return Promise.resolve(view);
  }
  if (!inFlight) {
    inFlight = api(endpoint, undefined, "GET")
      .then(answer => view = answer)
      .finally(() => { inFlight = null; });
  }
  return inFlight;
}

async function change(action, extra) {
  if (inFlight) await inFlight;
  view = await api(endpoint, { action, ...extra });
  return view;
}

export async function startDesktopList(anchor) {
  const name = await requestText("Name this machine", "Name", "", { anchor });
  if (name !== null) await change("create", { name });
}

export async function showDesktopJoin(anchor, request = null) {
  const joining = !request;
  const id = joining
    ? (view.joining || (await change("start_join")).joining)?.id
    : request.id;
  if (!id) throw new Error("The machine join request is unavailable.");
  if (!joining && !request.checking) await change("challenge", { id });

  let timer;
  let accepted = false;
  const card = openCard(document, {
    kind: "confirm",
    who: "Machine list",
    say: "Compare the number on both machines",
    box: { rows: [["Check number", "Waiting for the other machine"]] },
    trigger: anchor,
    onClose: () => clearTimeout(timer),
    actions: [
      { label: "Numbers match", tone: "go", deliberate: true, async run() {
        if (accepted || joining && view.joining?.confirmed) return;
        await change(joining ? "confirm_join" : "admit", { id });
        accepted = true;
        if (!joining || view.state === "ready") card.close();
        else render();
      } },
      { label: "Cancel", tone: "no", async run() {
        await change("cancel_join", { id });
        card.close();
      } },
    ],
  });
  const number = card.querySelector(".card-rows dd");
  const confirm = card.querySelector(".command-actions .go");
  const status = card.querySelector(".card-status");
  function render() {
    if (!card.open) return;
    const active = joining ? view.joining : view.joins?.find(join => join.id === id);
    confirm.disabled = accepted || !!active?.confirmed || !active?.number;
    if (joining && (view.state === "ready" || view.state === "off" || view.state === "pro_required")) {
      card.close();
      return;
    }
    number.textContent = active?.number || "Waiting for the other machine";
    if (accepted || active?.confirmed) status.textContent = "Waiting for admission";
  }
  async function poll() {
    try {
      await refreshDesktopMachines();
      render();
    } catch (error) {
      if (card.open) status.textContent = error.message;
    }
    if (card.open) timer = setTimeout(poll, 2500);
  }
  render();
  timer = setTimeout(poll, 2500);
}
