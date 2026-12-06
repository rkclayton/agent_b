// Item 343 checks 2 and 3: under an answer, Copy, Speak/Stop and the time it was
// answered. The row always takes its height and only fades in on hover or focus,
// so pointing at an answer never moves text; touch reaches it by tapping the
// answer (focus-within).
//
// Speech is the browser's speech service, which in the desktop app is Windows'
// own text to speech with the installed voices. One controller serves the page:
// speaking one answer stops any other first; Stop, another Speak, typing, sending,
// switching or closing the chat cancel active and queued audio at once; a callback
// from an utterance that was already cancelled changes nothing.

const icons = {
  copy: '<svg viewBox="0 0 16 16" aria-hidden="true"><rect x="5" y="5" width="8" height="9" rx="1"/><path d="M3 11V3a1 1 0 0 1 1-1h6"/></svg>',
  speak: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3 6h2l3-3v10L5 10H3z"/><path d="M11 5.5a3.5 3.5 0 0 1 0 5M12.5 3.5a6 6 0 0 1 0 9"/></svg>',
  stop: '<svg viewBox="0 0 16 16" aria-hidden="true"><rect x="4" y="4" width="8" height="8" rx="1"/></svg>',
};

export function createSpeech(platform = globalThis) {
  const synth = platform.speechSynthesis;
  const Utterance = platform.SpeechSynthesisUtterance;
  const available = Boolean(synth && typeof Utterance === "function");
  let token = 0;
  let speaking = null;
  const listeners = new Set();
  const notify = () => { for (const listener of listeners) listener(speaking); };
  const stop = () => {
    token++;
    const was = speaking;
    speaking = null;
    if (available) synth.cancel();
    if (was !== null) notify();
  };
  const speak = (id, text) => {
    stop();
    if (!available || !String(text || "").trim()) return false;
    const mine = token;
    const utterance = new Utterance(String(text));
    const voices = typeof synth.getVoices === "function" ? synth.getVoices() : [];
    const local = voices.find((voice) => voice.localService && voice.default) || voices.find((voice) => voice.localService);
    if (local) utterance.voice = local;
    const finished = () => {
      if (mine !== token) return; // a late callback of a cancelled utterance
      speaking = null;
      notify();
    };
    utterance.onend = finished;
    utterance.onerror = finished;
    speaking = id;
    notify();
    synth.speak(utterance);
    return true;
  };
  return { available, speak, stop, speakingID: () => speaking, subscribe: (listener) => { listeners.add(listener); return () => listeners.delete(listener); } };
}

export const speech = createSpeech();

export function respondedAtLabel(value, locale) {
  const at = Date.parse(value || "");
  if (!Number.isFinite(at)) return "";
  return new Date(at).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });
}

// The answer's text as Markdown, as the model wrote it: never the UI's labels.
export function copyText(markdown) {
  return String(markdown || "").trim();
}

export function createResponseActions(document, { id, markdown, spoken, respondedAt, controller = speech, clipboard = globalThis.navigator?.clipboard }) {
  const row = document.createElement("div");
  row.className = "chat-response-actions";
  const button = (kind, label) => {
    const node = document.createElement("button");
    node.type = "button";
    node.className = `chat-response-action ${kind}`;
    node.setAttribute("aria-label", label);
    node.title = label;
    node.innerHTML = icons[kind];
    return node;
  };
  const copy = button("copy", "Copy response");
  copy.onclick = async () => {
    try {
      await clipboard.writeText(copyText(markdown));
      copy.dataset.state = "done";
    } catch {
      copy.dataset.state = "failed";
    }
  };
  const voice = button("speak", controller.available ? "Speak response" : "Speech is not available on this PC");
  voice.disabled = !controller.available;
  const show = (current) => {
    const active = current === id;
    voice.innerHTML = icons[active ? "stop" : "speak"];
    voice.setAttribute("aria-label", active ? "Stop speaking" : (controller.available ? "Speak response" : "Speech is not available on this PC"));
    voice.title = voice.getAttribute("aria-label");
    voice.setAttribute("aria-pressed", String(active));
  };
  voice.onclick = () => {
    if (controller.speakingID() === id) controller.stop();
    else controller.speak(id, typeof spoken === "function" ? spoken() : spoken);
  };
  // a row taken off the page stops listening, so listeners stay bounded.
  let attached = false;
  const unsubscribe = controller.subscribe?.((current) => {
    if (row.isConnected) attached = true;
    else if (attached) { unsubscribe?.(); return; }
    show(current);
  });
  show(controller.speakingID?.() ?? null);
  row.append(copy, voice);
  const label = respondedAtLabel(respondedAt);
  if (label) {
    const time = document.createElement("time");
    time.dateTime = respondedAt;
    time.textContent = label;
    row.append(time);
  }
  return row;
}
