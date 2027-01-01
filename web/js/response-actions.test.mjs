import assert from "node:assert/strict";
import test from "node:test";

import { copyText, createResponseActions, createSpeech, kokoroText, respondedAtLabel, speechChunks, shapedChunks, spokenAnswer } from "./response-actions.js";

test("read aloud preserves rows, pauses and numbers while skipping executable text", () => {
  const node = (tagName, ...childNodes) => ({tagName, childNodes});
  const text = textContent => ({nodeType:3, textContent});
  const row = (...cells) => ({cells:cells.map(value => node("TD", text(value)))});
  const table = {...node("TABLE"), tHead:{rows:[row("Item","Amount","Month")]},
    tBodies:[{rows:[row("Books","$42","May"), ...Array.from({length:8}, (_,i)=>row("Paper " + i,"$7.50","June"))]}]};
  const spoken = spokenAnswer(node("DIV",node("H2",text("Sample answer")),
    node("P",text("It costs $1,299.50, up 12% since 2024, at 3:45 pm.")),
    table,node("PRE",text("do not read")),node("IMG"),node("A",text("See report"))));
  assert.match(spoken, /^Sample answer\. It costs \$1,299.50/);
  assert.match(spoken, /Books: Amount \$42, Month May\./);
  assert.match(spoken, /and 1 more rows\. Code block\. Image\. See report\./);
  assert.doesNotMatch(spoken, /do not read|Paper 7/);
  const words = kokoroText(spoken);
  assert.match(words, /one thousand two hundred ninety nine dollars and fifty cents, up twelve percent since two thousand twenty four, at three forty five P M\./);
  assert.equal(kokoroText("2026-12-17 at 08:05."), "December seventeenth, two thousand twenty six at eight oh five.");
  assert.deepEqual(speechChunks(words).join(" "), words);
  assert.equal(speechChunks(words)[0], "Sample answer.");
});

test("Kokoro separates names, dates, versions, units and structural pauses", () => {
  assert.equal(kokoroText("3:00 pm"), "three P M");
  assert.equal(kokoroText("v0.25 O216 2am 64 2026-12-30"),
    "version zero point twenty five O two sixteen two A M sixty four December thirtieth, two thousand twenty six");
  assert.equal(kokoroText("“isn’t” 3×4 → e.g. localStorage.json"),
    '"isn\'t" three by four, for example localStorage dot json');
  const node = (tagName, ...childNodes) => ({tagName, childNodes});
  const text = textContent => ({nodeType:3, textContent});
  const block = node("DIV", node("H2", text("Check")), node("P",text("One sentence. More.")),
    node("UL",node("LI",text("First")),node("LI",text("Next"))));
  assert.equal(spokenAnswer(block), "Check. One sentence. More. First. Next.");
  assert.deepEqual(shapedChunks(spokenAnswer(block,true)).map(x=>x.end),
    ["paragraph", "", "paragraph", "row", "paragraph"]);
});

test("read aloud names a site, a file or code instead of spelling them out 3c6", () => {
  const text = textContent => ({nodeType:3, textContent});
  const node = (tagName, attributes, ...childNodes) => ({tagName, childNodes, getAttribute: name => attributes[name]});
  const reply = node("DIV", {},
    node("P", {}, text("Open https://github.com/example/acme/pull/42?tab=files#diff-0123456789abcdef and see "), node("A", {href:"https://example.org/docs"}, text("the guide")), text(".")),
    node("P", {}, text("Edit C:\\work\\acme\\INBOX.md and ~/src/acme-app/Foo.swift, then check commit 79c65381e2f4.")),
    node("P", {}, text("Run "), node("CODE", {}, text("git log -1")), text(" or "), node("CODE", {}, text("git log --oneline -5 main")), text(" ==> done.")),
    node("P", {}, node("A", {href:"https://www.example.org/a/b"}, text("https://www.example.org/a/b")), text(" and www.example.org lead there.")),
    node("P", {}, text("The weather is fine today, and 12 items cost $5.")));
  const spoken = spokenAnswer(reply);
  assert.equal(spoken, "Open github dot com and see the guide. Edit INBOX.md and Foo.swift, then check commit code. Run git log -1 or code done. example dot org and example dot org lead there. The weather is fine today, and 12 items cost $5.");
  assert.equal(kokoroText(spoken).split(". ").at(-1), "The weather is fine today, and twelve items cost five dollars.");
});

test("Kokoro prepares one piece ahead and stops playback with the request", async () => {
  const playback = [];
  const requests = [];
  class AudioContext {
    currentTime = 0;
    resume() { return Promise.resolve(); }
    close() { return Promise.resolve(); }
    decodeAudioData(data) { return Promise.resolve({ duration: 1, text: data }); }
    createBufferSource() {
      return { connect() {}, start(at) { playback.push(at); }, stop() { this.onended(); } };
    }
  }
  const voice = createSpeech({...fakeSpeechPlatform().platform, AudioContext});
  voice.configureKokoro((body, signal) => {
    requests.push({ ...body, signal });
    return Promise.resolve(body.text);
  });
  voice.speak("one", "Start here. Now a second sentence. This is a third clause.", "kokoro:af_heart");
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(playback, [.015, 1.015]);
  assert.deepEqual(requests.map(request => request.text), ["Start here.", "Now a second sentence. This is a third clause."]);
  voice.stop();
  assert.ok(requests.every(request => request.signal.aborted));
  assert.equal(voice.speakingID(), null);
});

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
