const icons = {
  copy: '<svg viewBox="0 0 16 16" aria-hidden="true"><rect x="5" y="5" width="8" height="9" rx="1"/><path d="M3 11V3a1 1 0 0 1 1-1h6"/></svg>',
  speak: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3 6h2l3-3v10L5 10H3z"/><path d="M11 5.5a3.5 3.5 0 0 1 0 5M12.5 3.5a6 6 0 0 1 0 9"/></svg>',
  stop: '<svg viewBox="0 0 16 16" aria-hidden="true"><rect x="4" y="4" width="8" height="8" rx="1"/></svg>',
  positive: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M5 7l3-4a1 1 0 0 1 2 1v3h3a1 1 0 0 1 1 1.2l-1 4a1 1 0 0 1-1 .8H5M2 7h3v6H2z"/></svg>',
  negative: '<svg viewBox="0 0 16 16" aria-hidden="true"><path transform="rotate(180 8 8)" d="M5 7l3-4a1 1 0 0 1 2 1v3h3a1 1 0 0 1 1 1.2l-1 4a1 1 0 0 1-1 .8H5M2 7h3v6H2z"/></svg>',
};

export function createSpeech(platform = globalThis) {
  const synth = platform.speechSynthesis;
  const Utterance = platform.SpeechSynthesisUtterance;
  const available = Boolean(synth && typeof Utterance === "function");
  let token = 0;
  let speaking = null;
  let startTimer;
  const listeners = new Set();
  const notify = (failedID, reason) => { for (const listener of listeners) listener(speaking, failedID, reason); };
  const stop = () => {
    token++;
    clearTimeout(startTimer);
    const was = speaking;
    speaking = null;
    if (available && was !== null) synth.cancel();
    if (was !== null) notify();
  };
  let selected = "";
  const selectVoice = name => { selected = name || ""; };
  const localVoices = () => (synth?.getVoices?.() || []).filter(voice => voice.localService);
  const speak = (id, text, name = selected) => {
    stop();
    if (!available || !String(text || "").trim()) return false;
    const voices = localVoices();
    const local = (name && voices.find(voice => voice.name === name)) ||
      voices.find(voice => voice.default) || voices[0];
    if (!local) {
      notify(id, "No local Windows voice. Install a voice in Windows Settings, then retry.");
      return false;
    }
    const mine = token;
    const utterance = new Utterance(String(text));
    utterance.voice = local;
    const finished = (reason) => {
      if (mine !== token) return;
      token++;
      clearTimeout(startTimer);
      speaking = null;
      notify(id, reason);
    };
    const failure = "Speech did not start or stopped early. Select Speak to retry.";
    utterance.onstart = () => { if (mine === token) clearTimeout(startTimer); };
    utterance.onend = () => finished();
    utterance.onerror = () => finished(failure);
    speaking = id;
    notify();
    startTimer = setTimeout(() => {
      if (mine !== token) return;
      finished(failure);
      synth.cancel();
    }, 5000);
    try {
      synth.speak(utterance);
    } catch {
      finished(failure);
      return false;
    }
    return true;
  };
  return { available, selectVoice, localVoices, speak, stop, speakingID: () => speaking, subscribe: (listener) => { listeners.add(listener); return () => listeners.delete(listener); } };
}

export const speech = createSpeech();

export function respondedAtLabel(value, locale) {
  const at = Date.parse(value || "");
  if (!Number.isFinite(at)) return "";
  return new Date(at).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });
}

// The answer's text as Markdown, as the model wrote it: never the UI's labels.
export function copyText(markdown) {
  return String(markdown ?? "");
}

export function createResponseActions(document, { id, markdown, spoken, respondedAt, rate, controller = speech, clipboard = globalThis.navigator?.clipboard }) {
  const row = document.createElement("div");
  row.className = "chat-response-actions";
  row.dispose = () => {};
  const status = document.createElement("span");
  status.className = "chat-response-feedback";
  status.setAttribute("role", "status");
  const button = (kind, label) => {
    const node = document.createElement("button");
    node.type = "button";
    node.className = `chat-response-action ${kind}`;
    node.setAttribute("aria-label", label);
    node.title = label;
    node.innerHTML = icons[kind];
    return node;
  };
  if (String(markdown || "").trim()) {
    const copy = button("copy", "Copy response");
    let copying = false;
    copy.onclick = async () => {
      if (copying) return;
      copying = true;
      status.textContent = "";
      try {
        await clipboard.writeText(copyText(markdown));
        copy.dataset.state = "done";
        status.textContent = "Copied";
      } catch {
        copy.dataset.state = "failed";
        status.textContent = "Could not copy. Select Copy to retry.";
      } finally {
        copying = false;
      }
    };
    const voice = button("speak", controller.available ? "Speak response" : "Speech is not available on this PC");
    voice.disabled = !controller.available;
    const show = (current, failedID, reason) => {
      const active = current === id;
      voice.innerHTML = icons[active ? "stop" : "speak"];
      voice.setAttribute("aria-label", active ? "Stop speaking" : (controller.available ? "Speak response" : "Speech is not available on this PC"));
      voice.title = voice.getAttribute("aria-label");
      voice.setAttribute("aria-pressed", String(active));
      if (failedID === id && reason) status.textContent = reason;
    };
    voice.onclick = () => {
      status.textContent = "";
      if (controller.speakingID() === id) controller.stop();
      else controller.speak(id, typeof spoken === "function" ? spoken() : spoken);
    };
    const unsubscribe = controller.subscribe?.(show);
    row.dispose = () => {
      unsubscribe?.();
      if (controller.speakingID() === id) controller.stop();
    };
    show(controller.speakingID?.() ?? null);
    row.append(copy, voice);
  }
  if (rate) {
    for (const [value, label] of [["positive", "Rate response thumbs up"], ["negative", "Rate response thumbs down"]]) {
      const control = button(value, label);
      control.onclick = () => rate(value, control);
      row.append(control);
    }
  }
  const label = respondedAtLabel(respondedAt);
  if (label) {
    const time = document.createElement("time");
    time.dateTime = respondedAt;
    time.textContent = label;
    time.title = label;
    row.append(time);
  }
  row.append(status);
  return row;
}
