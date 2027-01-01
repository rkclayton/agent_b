import { speechBuffer, speechRate, speechClips } from "./speech-speed.js";

const icons = {
  copy: '<svg viewBox="0 0 16 16" aria-hidden="true"><rect x="5" y="5" width="8" height="9" rx="1"/><path d="M3 11V3a1 1 0 0 1 1-1h6"/></svg>',
  speak: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3 6h2l3-3v10L5 10H3z"/><path d="M11 5.5a3.5 3.5 0 0 1 0 5M12.5 3.5a6 6 0 0 1 0 9"/></svg>',
  stop: '<svg viewBox="0 0 16 16" aria-hidden="true"><rect x="4" y="4" width="8" height="8" rx="1"/></svg>',
  retry: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M2 3v4h4M2 7a6 6 0 1 1 1 5"/></svg>',
  positive: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M5 7l3-4a1 1 0 0 1 2 1v3h3a1 1 0 0 1 1 1.2l-1 4a1 1 0 0 1-1 .8H5M2 7h3v6H2z"/></svg>',
  negative: '<svg viewBox="0 0 16 16" aria-hidden="true"><path transform="rotate(180 8 8)" d="M5 7l3-4a1 1 0 0 1 2 1v3h3a1 1 0 0 1 1 1.2l-1 4a1 1 0 0 1-1 .8H5M2 7h3v6H2z"/></svg>',
};

// item 3c6: what speech says for an address, a path or an identifier; the chat text is unchanged
const linkPattern = /(?<![\w/])(?:https?:\/\/|www\.)[^\s<>"]+/gi;
const pathPattern = /(?:\b[a-z]:\\|~[\\/]|\.{1,2}[\\/]|(?<![\w.])[\\/](?=[\w.@-]+[\\/]))[^\s"'<>]*|\b[\w.@~-]+(?:[\\/][\w.@~-]+){2,}/gi;
const idPattern = /(?<![\w-])(?=[\w-]*\d)(?=[\w-]*[a-z])[\w-]{8,}\b/gi;
const trailing = value => value.match(/[.,;:!?)\]]*$/)[0];
export function spokenSite(address) {
  const bare = address.slice(0, address.length - trailing(address).length);
  try {
    const host = new URL(/^www\./i.test(bare) ? "https://" + bare : bare).hostname.replace(/^www\./i, "");
    return (host ? host.split(".").filter(Boolean).join(" dot ") : "a link") + trailing(address);
  } catch { return "a link" + trailing(address); }
}
export function spokenWords(text) {
  return text.replace(linkPattern, spokenSite)
    .replace(pathPattern, path => {
      const end = trailing(path), name = path.slice(0, path.length - end.length).split(/[\\/]/).filter(Boolean).at(-1);
      return (name || "a folder") + end;
    })
    .replace(idPattern, "code")
    .replace(/(^|\s)[^\p{L}\p{N}\s]{2,}(?=\s|$)/gu, "$1");
}

export function spokenAnswer(root, shaped = false) {
  const excluded = "button,[hidden],[aria-hidden='true'],.chat-code-toolbar";
  const inline = node => {
    if (node.matches?.(excluded)) return "";
    if (node.nodeType === 3) return spokenWords(node.textContent);
    if (node.tagName === "IMG") return " Image. ";
    const label = [...node.childNodes].map(child => child.textContent ?? "").join("").trim();
    if (node.tagName === "A" && (!label || /^(?:https?:\/\/|www\.)/i.test(label) || label === node.getAttribute?.("href"))) return spokenSite(node.getAttribute?.("href") || label);
    if (node.tagName === "CODE" && label.split(/\s+/).length > 3) return "code";
    return [...node.childNodes].map(inline).join("");
  };
  const sentence = value => {
    const words = value.replace(/[*\x60#|]/g, "").replace(/\s+/g, " ").trim();
    return words && (/[.!?]$/.test(words) ? words : words + ".");
  };
  function parts(node) {
    if (node.matches?.(excluded)) return [];
    const tag = node.tagName || "";
    if (node.nodeType === 3 || /^(P|H[1-6]|LI|IMG)$/.test(tag)) return [sentence(inline(node))];
    if (tag === "PRE" || node.matches?.(".code-block")) return ["Code block."];
    if (tag === "FIGURE" || node.matches?.(".chat-visualization, [data-visualization]")) return ["Visualization."];
    if (tag === "TABLE") {
      const headings = [...(node.tHead?.rows[0]?.cells || [])].map(inline);
      const rows = [...node.tBodies].flatMap(body => [...body.rows]);
      const selected = rows.slice(0, 8).map(row => {
        const [name, ...values] = [...row.cells].map(inline);
        const details = values.map((value, index) => headings[index + 1] ? headings[index + 1] + " " + value : value);
        return sentence([name, details.join(", ")].filter(Boolean).join(": "));
      });
      if (rows.length > 8) selected.push(sentence(`and ${rows.length - 8} more rows`));
      return shaped ? [selected.join("\v")] : selected;
    }
    const children = [...node.childNodes].flatMap(parts);
    if (shaped && (tag === "UL" || tag === "OL")) return [children.join("\v")];
    return children;
  }
  return parts(root).filter(Boolean).join(shaped ? "\n" : " ");
}

const smallNumbers = "zero one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen".split(" ");
const tens = "zero ten twenty thirty forty fifty sixty seventy eighty ninety".split(" ");
const months = "January February March April May June July August September October November December".split(" ");
const digitWords = digits => [...digits].map(digit => smallNumbers[Number(digit)]).join(" ");

function wholeNumber(n) {
  if (n < 20) return smallNumbers[n];
  if (n < 100) return tens[Math.floor(n / 10)] + (n % 10 ? " " + wholeNumber(n % 10) : "");
  for (const [scale, word] of [[1e12, "trillion"], [1e9, "billion"], [1e6, "million"], [1000, "thousand"], [100, "hundred"]]) {
    if (n >= scale) return wholeNumber(Math.floor(n / scale)) + " " + word + (n % scale ? " " + wholeNumber(n % scale) : "");
  }
}

function numberWords(raw) {
  const [digits, decimals] = raw.replaceAll(",", "").split(".");
  const value = Number(digits);
  const words = Number.isSafeInteger(value) && !/^0\d/.test(digits) ? wholeNumber(value) : digitWords(digits);
  return words + (decimals ? " point " + digitWords(decimals) : "");
}

const ordinals = "first second third fourth fifth sixth seventh eighth ninth tenth eleventh twelfth thirteenth fourteenth fifteenth sixteenth seventeenth eighteenth nineteenth twentieth twenty-first twenty-second twenty-third twenty-fourth twenty-fifth twenty-sixth twenty-seventh twenty-eighth twenty-ninth thirtieth thirty-first".split(" ");

export function kokoroText(text) {
  text = text.replace(/[‘’]/g, "'").replace(/[“”]/g, '"')
    .replace(/×/g, " by ").replace(/\s*(?:→|⇒|->)\s*/g, ", ").replace(/\be\.g\./gi, "for example")
    .replace(/\bv(\d+(?:\.\d+)*)/gi, (_, v) => "version " + v.split(".").map(numberWords).join(" point "))
    .replace(/\b([A-Z])(\d)(\d\d)\b/g, "$1 $2 $3")
    .replace(/(?<!:\d)(\d)\s*([ap])m\b/gi, (_, n, half) => n + " " + half.toUpperCase() + " M")
    .replace(/(?<=[a-z])\.(?=[a-z])/gi, " dot ")
    .replace(/(?<=\d)(?=[a-z])|(?<=[a-z])(?=\d)/gi, " ");
  return text.replace(/(?<![\p{L}\d])(\d{4})-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])(?!\d)|(\d{1,2}):([0-5]\d)(?:[ ]*([ap])\.?m\b\.?)?|([-−])?([$£€])?(\d+(?:,\d{3})*(?:\.\d+)?)(%?)/giu,
    (match, year, month, day, hour, minute, half, minus, currency, number, percent) => {
      if (year) return months[Number(month) - 1] + " " + ordinals[Number(day) - 1].replace("-", " ") + ", " + numberWords(year);
      if (hour) {
        const minutes = minute === "00" ? (half ? "" : " o'clock") : (minute.startsWith("0") ? " oh " : " ") + wholeNumber(Number(minute));
        return wholeNumber(Number(hour)) + minutes + (half ? " " + half.toUpperCase() + " M" + (match.endsWith(".") ? "." : "") : "");
      }
      const negative = minus ? "minus " : "";
      if (currency) {
        const [amount, fraction = ""] = number.split(".");
        const [major, minor] = {"$":["dollar","cent"],"£":["pound","penny"],"€":["euro","cent"]}[currency];
        if (fraction.length > 2) return negative + numberWords(number) + " " + major + "s";
        const cents = Number(fraction.padEnd(2,"0"));
        const tail = cents ? " and " + wholeNumber(cents) + " " + (cents === 1 ? minor : minor === "penny" ? "pence" : minor + "s") : "";
        return negative + numberWords(amount) + " " + major + (Number(amount.replaceAll(",","")) === 1 ? "" : "s") + tail;
      }
      return negative + numberWords(number) + (percent ? " percent" : "");
    });
}

export function speechChunks(text) {
  const sentences = new Intl.Segmenter("en", {granularity:"sentence"}).segment(text);
  const chunks = [];
  for (const {segment} of sentences) {
    const words = segment.trim().split(/\s+/).filter(Boolean);
    let phrase = "";
    for (const word of words) {
      const limit = chunks.length ? 115 : 70;
      if (phrase && phrase.length + word.length + 1 > limit) {
        const comma = phrase.lastIndexOf(", ");
        const clause = [...phrase.matchAll(/ (?:and|but|so|while|because|when|where|with|from|to|unless) /gi)].at(-1)?.index ?? -1;
        const boundary = comma >= limit / 2 ? comma + 1 : clause;
        if (boundary >= limit / 2) {
          chunks.push(phrase.slice(0, boundary));
          phrase = phrase.slice(boundary).trim();
        } else {
          chunks.push(phrase);
          phrase = "";
        }
      }
      phrase = phrase ? phrase.trimEnd() + " " + word : word;
    }
    if (phrase) {
      const last = chunks.at(-1);
      if (last && chunks.length > 1 && last.length + phrase.length + 1 <= 115) {
        chunks[chunks.length - 1] += " " + phrase;
      } else chunks.push(phrase);
    }
  }
  return chunks;
}

export function shapedChunks(text) {
  const result = [];
  for (const block of text.split("\n")) {
    const rows = block.split("\v");
    for (const [i, row] of rows.entries()) {
      const chunks = speechChunks(kokoroText(row));
      for (const [j, chunk] of chunks.entries()) {
        const end = j + 1 < chunks.length ? "" : i + 1 < rows.length ? "row" : "paragraph";
        result.push({ text: chunk, end });
      }
    }
  }
  return result;
}

export function createSpeech(platform = globalThis) {
  const synth = platform.speechSynthesis;
  const Utterance = platform.SpeechSynthesisUtterance;
  const available = Boolean(synth && typeof Utterance === "function");
  let token = 0;
  let speaking = null;
  let startTimer;
  let localRun;
  let synthesize, warm, streaming;
  const listeners = new Set();
  const notify = (failedID, reason) => { for (const listener of listeners) listener(speaking, failedID, reason); };
  const stop = () => {
    token++;
    clearTimeout(startTimer);
    const was = speaking;
    speaking = null;
    if (localRun) localRun.abort();
    else if (available && was !== null) synth.cancel();
    localRun = null;
    if (was !== null) notify();
  };
  let selected = "", speed = 1;
  const selectVoice = (name, rate) => {
    speed = speechRate(rate);
    const next = name || "";
    if (next === selected) return;
    selected = next;
    if (selected.startsWith("kokoro:")) warm?.();
  };
  const localVoices = () => (synth?.getVoices?.() || []).filter(voice => voice.localService);
  const speakKokoro = (id, text, voice, playbackSpeed) => {
    if (!synthesize || !platform.AudioContext) return false;
    const controller = new AbortController();
    const { signal } = controller;
    const audio = new platform.AudioContext();
    localRun = controller;
    speaking = id;
    notify();
    async function playKokoro() {
      try {
        await audio.resume();
        const chunks = shapedChunks(text);
        const clips = speechClips(chunks, voice, synthesize, signal, streaming);
        const queue = [];
        let index = 0;
        const started = performance.now();
        const enqueue = () => {
          if (index >= chunks.length) return;
          index++;
          queue.push(Promise.resolve(queue.at(-1)).then(async previous => {
            if (signal.aborted || previous?.error) return previous || {};
            const {wav, streamed} = (await clips.next()).value;
            const decoded = await audio.decodeAudioData(wav);
            if (signal.aborted) return {};
            return {buffer: speechBuffer(audio, decoded, playbackSpeed), streamed};
          }).catch(error => ({error})));
        };
        enqueue();
        if (!queue.length) return;
        const first = await queue[0];
        if (signal.aborted) return;
        if (first.error) throw first.error;
        // Estimate how much more sound the host can make while this
        // reserve plays. Duration already reflects the chosen speed.
        // The first piece alone is enough on a fast host.
        let seconds = first.buffer.duration;
        let streamReserve;
        let bytes = (first.buffer.length || 0) * Float32Array.BYTES_PER_ELEMENT;
        while (index < chunks.length && index < 32 && bytes < 24 * 1024 * 1024) {
          const made = Math.max(.001, (performance.now() - started) / 1000);
          const throughput = seconds / made;
          const remaining = chunks.length - index;
          if (throughput >= 1.25) break;
          if (first.streamed) {
            // Several clips arrive together. Estimate from a full opening
            // group, leaving room for another group to finish out of order.
            if (index >= 7) {
              streamReserve ??= Math.ceil(chunks.length * (1 - .9 * throughput)) + 1;
              if (index >= streamReserve) break;
            }
          } else if (index >= 3 && seconds >= (remaining + 1) * made / index * 1.2) break;
          enqueue();
          const item = await queue.at(-1);
          if (signal.aborted) return;
          if (item.error) throw item.error;
          seconds += item.buffer.duration;
          bytes += (item.buffer.length || 0) * Float32Array.BYTES_PER_ELEMENT;
        }
        let previous, playAt = 0;
        while (queue.length) {
          const item = await queue.shift();
          if (signal.aborted) return;
          if (item.error) throw item.error;
          const buffer = item.buffer;
          enqueue();
          const source = audio.createBufferSource();
          source.buffer = buffer;
          source.connect(audio.destination);
          const startAt = Math.max(playAt, audio.currentTime + .015);
          playAt = startAt + buffer.duration;
          const played = new Promise(resolve => {
            const onAbort = () => { source.stop(); resolve(); };
            source.onended = () => { signal.removeEventListener("abort", onAbort); resolve(); };
            signal.addEventListener("abort", onAbort, { once: true });
            source.start(startAt);
          });
          // Schedule the next piece before waiting for the preceding one.
          // The audio clock keeps the seam even when the page's callback is late.
          if (previous) await previous;
          previous = played;
        }
        if (previous) await previous;
      } catch (error) {
        if (!signal.aborted && error.status === 410) {
          speak(id, text, "");
        } else if (!signal.aborted) {
          speaking = null;
          notify(id, error.message || "Kokoro playback failed.");
        }
      } finally {
        controller.abort();
        void audio.close();
        if (localRun === controller) {
          localRun = null;
          if (speaking !== null) { speaking = null; notify(); }
        }
      }
    }
    void playKokoro();
    return true;
  };
  const speak = (id, text, name = selected) => {
    stop();
    if (!String(text || "").trim()) return false;
    if (name?.startsWith("kokoro:")) return speakKokoro(id, String(text), name.slice(7), speed);
    if (!available) return false;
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
    utterance.rate = speed;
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
  return { available, usesKokoro: () => selected.startsWith("kokoro:"), configureKokoro: (fn, prewarm, stream = false) => { synthesize = fn; warm = prewarm; streaming = stream; }, selectVoice, localVoices, speak, stop, speakingID: () => speaking, subscribe: (listener) => { listeners.add(listener); return () => listeners.delete(listener); } };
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

export function createResponseActions(document, { id, markdown, spoken, respondedAt, rate, retry, controller = speech, clipboard = globalThis.navigator?.clipboard }) {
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
      else controller.speak(id, typeof spoken === "function" ? spoken(controller.usesKokoro?.()) : spoken);
    };
    const unsubscribe = controller.subscribe?.(show);
    row.dispose = () => {
      unsubscribe?.();
      if (controller.speakingID() === id) controller.stop();
    };
    show(controller.speakingID?.() ?? null);
    row.append(copy, voice);
  }
  if (retry) {
    const control = button("retry", "Retry"), tip = document.createElement("span");
    control.removeAttribute("title");
    tip.className = "retry-tip";
    tip.setAttribute("role","tooltip");
    tip.hidden = true;
    const show = async () => {
      if (!tip.hidden) return;
      tip.hidden = false;
      tip.textContent = "Retry";
      try {
        const info = await retry(true);
        tip.textContent = "Retry · " + info.heading;
        if (info.warning) {
          const warning = document.createElement("span");
          warning.textContent = info.warning;
          tip.append(warning);
        }
      } catch (error) { tip.textContent = error.message; }
      const box = control.getBoundingClientRect();
      tip.style.left = Math.max(4, Math.min(box.left, innerWidth - tip.offsetWidth - 4)) + "px";
      const above = box.top - tip.offsetHeight - 4;
      tip.style.top = Math.max(4, above >= 4 ? above : Math.min(box.bottom + 4, innerHeight - tip.offsetHeight - 4)) + "px";
    };
    control.onmouseenter = control.onfocus = show;
    control.onmouseleave = control.onblur = () => { tip.hidden = true; };
    control.onclick = async () => {
      tip.hidden = true;
      control.disabled = true;
      status.textContent = "";
      try { await retry(false); }
      catch(error) { status.textContent = error.message; status.classList.add("alarm"); control.disabled = false; }
    };
    row.append(control,tip);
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
