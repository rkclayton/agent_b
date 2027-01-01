import { speechSpeeds } from "./speech-speed.js";
import { speech } from "./response-actions.js";
import { patternGroup } from "./settings-pattern.js";

const SHIPPED_FACES = ["IBM Plex Sans", "Atkinson Hyperlegible", "OpenDyslexic"];
const NAMED_PIXELS = { small: 11, normal: 12, large: 14, larger: 16, largest: 18 };
export const BACKGROUND_COLORS = [["graphite","Graphite","#0D1014"],["black","Black","#060709"],["midnight","Midnight","#0B1020"],["deep-sea","Deep sea","#08161A"],["forest","Forest","#0B1510"],["wine","Wine","#170D12"],["umber","Umber","#17120B"]];
export function applyBackground(value, root=globalThis.document?.documentElement) {
  const colour=(BACKGROUND_COLORS.find(row=>row[0]===value)||BACKGROUND_COLORS[0])[2];
  const rgb=[1,3,5].map(at=>parseInt(colour.slice(at,at+2),16));
  const offset=delta=>"#"+rgb.map((v,i)=>(v+delta[i]).toString(16).padStart(2,"0")).join("");
  const palette={"--bezel":colour,"--bezel-rgb":rgb.join(","),"--well":offset([-5,-6,-7]),"--raised-fill":offset([8,8,8]),"--raised-fill-deep":colour};
  if(root)for(const [key,val]of Object.entries(palette))root.style.setProperty(key,val);
  return palette;
}
export const TEXT_COLORS = [
  ["default", "Default", "#E8EEF4"], ["white", "White", "#FFFFFF"],
  ["red", "Red", "#FF6B6B"], ["orange", "Orange", "#FF9F43"],
  ["yellow", "Yellow", "#FFD166"], ["green", "Green", "#3CF08A"],
  ["cyan", "Cyan", "#4DDFF7"], ["blue", "Blue", "#6CA8FF"],
  ["purple", "Purple", "#C792EA"], ["pink", "Pink", "#FF85C2"],
];

const safeFace = (value) => String(value).replace(/[\x22\x27;]/g, "");

export const kokoroVoices = [["af_heart", "Heart"], ["af_bella", "Bella"], ["am_adam", "Adam"]];

export function voiceSetting(context) {
  const selected = context.store.config.chat?.read_aloud_voice || "";
  const names = new Set(speech.localVoices().map(voice => voice.name).filter(Boolean));
  const options = [{value: "", label: context.store.headless ? "Browser default" : "Windows default"}];
  for (const name of names) options.push({value: name, label: name});
  if (context.kokoro?.supported) {
    if (context.kokoro.size) {
      for (const [id, label] of kokoroVoices) {
        const value = "kokoro:" + id;
        names.add(value);
        options.push({value, label: "Kokoro · " + label});
      }
    } else {
      options.push({value: "kokoro:download", label: "Kokoro (natural, runs on this PC)"});
    }
  }
  if (selected && !names.has(selected)) options.push({value: selected, label: selected, missing: true});
  return context.menuSetting("chat.read_aloud_voice", "Read-aloud voice", options, selected, "voice-menu");
}

export function kokoroControls({ kokoro, kokoroRequested, html, row }) {
  if (!kokoro?.supported || !(kokoroRequested || kokoro.size || kokoro.active)) return "";
  const mib = bytes => Math.ceil(bytes / 1048576) + " MiB";
  const action = kokoro.active ? "cancel" : kokoro.size ? "remove" : "download";
  const label = { cancel: "Cancel", remove: "Remove", download: "Download" }[action];
  const line = kokoro.active ? "Downloading " + mib(kokoro.downloaded) + " / " + mib(kokoro.total)
    : kokoro.failure || mib(kokoro.size || kokoro.total);
  return row("Kokoro", '<span role="status" data-kokoro-line>'
    + html(line) + '</span> <button type="button" class="setting-button" data-action="kokoro-' + action + '">'
    + label + '</button>');
}

export function renderChatsPage(context) {
  const chat = context.store.config.chat || {};
  const size = Number.isInteger(chat.text_size) ? chat.text_size : (NAMED_PIXELS[chat.text_size] || 12);
  const installed = context.fontFamilies();
  const chosen = String(chat.typeface || SHIPPED_FACES[0]);
  const faces = installed.map((family) => ({ value: family, label: family, face: safeFace(family) }));
  if (!installed.includes(chosen)) faces.unshift({ value: chosen, label: chosen, missing: true, face: "IBM Plex Sans" });
  const colors = TEXT_COLORS.map(([value, label, color]) => ({ value, label, color }));
  return patternGroup("Chat text",`
    ${context.field("chat.text_size", "Text size", `<input class="setting-input number" type="number" min="9" max="32" step="1" data-path="chat.text_size" data-kind="number" value="${context.attr(context.currentValue("chat.text_size", size))}">`)}
    ${context.menuSetting("chat.typeface", "Typeface", faces, chosen, "font-menu")}
    ${voiceSetting(context)}
    ${context.menuSetting("chat.read_aloud_speed", "Read-aloud speed", speechSpeeds.map(value => ({ value, label: value === "1" ? "Normal" : value + "×" })), chat.read_aloud_speed || "1", "speech-speed-menu")}
    ${context.store.headless ? "" : kokoroControls(context)}
    ${context.menuSetting("chat.text_color", "Text colour", colors, chat.text_color || "default", "colour-menu")}
    `) + patternGroup("Window", context.menuSetting("background_color", "Background colour", BACKGROUND_COLORS.map(([value,label,color])=>({value,label,color})), context.store.config.background_color || "graphite", "colour-menu"));
}
import { actionTable } from "./settings-action-table.js";

export const chatActions = actionTable([
  "delete-all-chats", "surface-visible", "new-session", "close-session",
  "reset-session",
]);
