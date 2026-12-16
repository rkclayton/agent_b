import assert from "node:assert/strict";
import test from "node:test";

import { copyText, createResponseActions, createSpeech, respondedAtLabel } from "./response-actions.js";

function fakeSpeechPlatform({ voices = [{ name: "Local", localService: true, default: true }] } = {}) {
  const spoken = [];
  let cancels = 0;
  class Utterance { constructor(text) { this.text = text; } }
  const synth = {
    speak: (utterance) => spoken.push(utterance),
    cancel: () => { cancels++; },
    getVoices: () => voices,
  };
  return { platform: { speechSynthesis: synth, SpeechSynthesisUtterance: Utterance }, spoken, cancels: () => cancels };
}

// Item 343 check 3: speech starts only on Speak, uses the local voice, and any
// stop cancels at once; a callback from a cancelled utterance changes nothing.
test("speech speaks one answer at a time and ignores late callbacks", () => {
  const fake = fakeSpeechPlatform();
  const speech = createSpeech(fake.platform);
  assert.equal(speech.available, true);
  assert.equal(fake.spoken.length, 0, "nothing speaks before Speak");
  speech.speak("a", "first answer");
  assert.equal(speech.speakingID(), "a");
  assert.equal(fake.spoken[0].voice.name, "Local");
  const first = fake.spoken[0];
  speech.speak("b", "second answer");
  assert.equal(speech.speakingID(), "b", "starting another answer replaces the first");
  assert.equal(fake.cancels(), 1, "the first answer's audio was cancelled before the second");
  first.onend();
  assert.equal(speech.speakingID(), "b", "a late end of the cancelled utterance did not stop the new one");
  speech.stop();
  assert.equal(speech.speakingID(), null);
  fake.spoken[1].onend();
  assert.equal(speech.speakingID(), null, "a late callback did not restart anything");
  for (let index = 0; index < 20; index++) { speech.speak("c", "rapid"); speech.stop(); }
  assert.equal(speech.speakingID(), null, "rapid start and stop end stopped");
});

test("without speech the control says so and is disabled", () => {
  const speech = createSpeech({});
  assert.equal(speech.available, false);
  assert.equal(speech.speak("a", "text"), false);
  const nodes = [];
  const document = { createElement: (tag) => { const node = { tag, dataset: {}, attributes: {}, children: [], append(...c) { this.children.push(...c); }, setAttribute(name, value) { this.attributes[name] = value; }, getAttribute(name) { return this.attributes[name]; } }; nodes.push(node); return node; } };
  const row = createResponseActions(document, { id: "x", markdown: "**Answer**", spoken: "Answer", respondedAt: "2026-12-06T05:00:00Z", controller: speech });
  const voice = row.children[1];
  assert.equal(voice.disabled, true);
  assert.equal(voice.attributes["aria-label"], "Speech is not available on this PC");
});

test("speech never hands answer text to a remote default voice", () => {
  const fake = fakeSpeechPlatform({ voices: [{ name: "Remote", localService: false, default: true }] });
  const speech = createSpeech(fake.platform);
  const status = [];
  speech.subscribe((...args) => status.push(args));
  assert.equal(speech.speak("answer", "Fixture text"), false);
  assert.deepEqual(fake.spoken, []);
  assert.match(status[0][2], /No local Windows voice/);
});

test("copy keeps the answer's markdown and the time is the recorded one", async () => {
  assert.equal(copyText("  **Bold** and `code`\n\n- item  "), "  **Bold** and `code`\n\n- item  ");
  assert.equal(respondedAtLabel("not a time"), "");
  assert.notEqual(respondedAtLabel("2026-12-06T05:00:00Z", "en-US"), "");
  let written = "";
  const document = { createElement: (tag) => ({ tag, dataset: {}, attributes: {}, children: [], append(...c) { this.children.push(...c); }, setAttribute(name, value) { this.attributes[name] = value; }, getAttribute(name) { return this.attributes[name]; } }) };
  const row = createResponseActions(document, { id: "x", markdown: "# Title\n\nBody", spoken: "Title Body", respondedAt: "2026-12-06T05:00:00Z", controller: createSpeech({}), clipboard: { writeText: async (value) => { written = value; } } });
  await row.children[0].onclick();
  assert.equal(written, "# Title\n\nBody");
  assert.equal(row.children[2].tag, "time");
  assert.equal(row.children[2].dateTime, "2026-12-06T05:00:00Z");
});

test("a denied copy offers retry and writes the complete answer on success", async () => {
  const document = { createElement: () => ({ dataset: {}, children: [], setAttribute() {}, getAttribute() {}, append(...nodes) { this.children.push(...nodes); } }) };
  const markdown = "Café  \n\n```go\nfmt.Println(\"世界\")\n```\n";
  let denied = true;
  let copied;
  const clipboard = { async writeText(value) { if (denied) throw Error("denied"); copied = value; } };
  const row = createResponseActions(document, { id: "answer", markdown, clipboard, controller: createSpeech({}) });
  await row.children[0].onclick();
  assert.match(row.children.at(-1).textContent, /retry/);
  denied = false;
  await row.children[0].onclick();
  assert.equal(copied, markdown);
  assert.equal(row.children.at(-1).textContent, "Copied");
});
test("38q local preview, saved Speak choice and fallback when removed",()=>{
  const voices=[{name:"Remote",default:true},{name:"A",localService:true},{name:"B",default:true,localService:true}];
  const fake=fakeSpeechPlatform({voices}), speech=createSpeech(fake.platform);
  assert.deepEqual(speech.localVoices(),voices.slice(1));
  speech.speak("preview","sample","A");
  speech.speak("first","answer");
  speech.selectVoice("A");
  speech.speak("second","answer");
  voices.splice(1,1);
  speech.speak("third","answer");
  speech.stop();
  assert.deepEqual(fake.spoken.map(u=>u.voice.name),["A","B","A","B"]);
});
