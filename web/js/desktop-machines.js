import { api, store } from "./bus.js";
import { openCard, requestConfirmation, requestText } from "./card.js";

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

function networkSelect(options, label) {
  const node = document.createElement("select");
  node.setAttribute("aria-label", label);
  for (const name of options) {
    const option = document.createElement("option");
    option.value = name;
    option.textContent = name;
    node.append(option);
  }
  return node;
}

export async function startDesktopList(anchor) {
  const name = await requestText("Name this machine", "Name", "", { anchor });
  if (name !== null) await change("create", { name });
}

export async function startDesktopNewNetwork(anchor) {
  const name = await requestText("Name the new network", "Network name", "", { anchor });
  if (name !== null) await change("new_network", { network: name });
}

export async function moveDesktopMachine(anchor) {
  const others = (view.networks || []).filter(item => item.name !== view.network).map(item => item.name);
  if (!others.length) return;
  const answer = await requestConfirmation("Move this machine to another network?", { detail: "Moving asks for the number again.", anchor, confirmLabel: "Move", select: { label: "Network", node: networkSelect(others, "Network") } });
  if (!answer?.main) return;
  await change("move", { network: answer.choice });
  if (view.joining) await showDesktopJoin(anchor);
}

export async function showDesktopJoin(anchor, request = null) {
  const joining = !request;
  let id;
  let named = "";
  if (joining) {
    let attempt = view.joining;
    if (!attempt && (view.networks || []).length > 1) {
      const answer = await requestConfirmation("Add this machine to a network?", { detail: "Machines in the same network see each other.", anchor, confirmLabel: "Continue", select: { label: "Network", node: networkSelect(view.networks.map(item => item.name), "Network") } });
      if (!answer?.main) return;
      named = answer.choice;
      attempt = (await change("start_join", { network: named })).joining;
    } else {
      attempt = (await change("start_join")).joining;
    }
    id = attempt?.id;
  } else {
    id = request.id;
    if (!request.checking) await change("challenge", { id });
  }
  if (!id) throw new Error("The machine join request is unavailable.");

  const networks = view.networks || [];
  const networkName = named || (request && request.network) || (networks.length === 1 ? networks[0].name : "");
  const say = networkName
    ? (joining ? `Add this machine to ${networkName}?` : `${request.name} wants to join ${networkName}`)
    : "Compare the number on both machines";
  const why = joining ? "Your other machine shows the same number." : `Check that ${request.name} shows the same number. This also approves it on your account.`;

  let timer;
  let accepted = false;
  const card = openCard(document, {
    kind: "confirm",
    who: "Network",
    say,
    why,
    box: { rows: [["Number", "Waiting for the other machine"]] },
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
      { label: "Not now", tone: "no", async run() {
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
    // Only the joiner's own press locks its button; a member still presses to
    // admit even when the joiner has already confirmed.
    confirm.disabled = accepted || (joining && !!active?.confirmed) || !active?.number;
    if (joining && (view.state === "ready" || view.state === "off" || view.state === "pro_required")) {
      card.close();
      return;
    }
    if (view.join_gone && !active) {
      // The check the account lost is said here in one line; a new check is
      // one press from the page. Nothing on this card can still be done.
      number.textContent = "";
      status.textContent = view.join_gone;
      confirm.disabled = true;
      const no = card.querySelector(".command-actions .no");
      if (no) no.disabled = true;
      return;
    }
    number.textContent = active?.number || "Waiting for the other machine";
    if (joining && (accepted || active?.confirmed)) status.textContent = "Waiting for admission";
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