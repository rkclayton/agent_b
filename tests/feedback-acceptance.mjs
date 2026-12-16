// Item 38d: feedback is one small panel with one Send. The real app with the stand-in model and a
// stand-in feedback receiver on loopback; each test drives the panel from a thumb on an answer.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/feedback-acceptance.mjs
// AGENTB_FEEDBACK_OUT=<folder> writes the panel's capture there.
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { sleep, start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const out = process.env.AGENTB_FEEDBACK_OUT ? resolve(process.env.AGENTB_FEEDBACK_OUT) : "";
const deliveries = [];
let harness, page, receiver, serviceHits=0;

const panel = () => page.locator(".feedback-dialog");
const lastThumb = (value) => page.locator(`.chat-response-actions .chat-response-action.${value}`).last();

async function answer(text) {
  const before = await page.locator(".chat-response-actions").count();
  await page.locator("#chat-composer textarea").fill(text);
  await page.keyboard.press("Enter");
  await page.waitForFunction((count) => document.querySelectorAll(".chat-response-actions").length > count, before, { timeout: 30000 });
}

before(async () => {
  receiver = createServer(async (request, response) => {
    if(request.url==="/items"){serviceHits++;response.writeHead(200,{"Content-Type":"application/json"});response.end("{}");return;}
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const bytes=Buffer.concat(chunks),type=request.headers["content-type"];
    if(type.startsWith("multipart/")){
      const form=await new Response(bytes,{headers:{"content-type":type}}).formData();
      assert.deepEqual([...form.keys()],["feedback","diagnostics"]);
      assert.equal(form.get("diagnostics").type,"application/zip");
      const zip=Buffer.from(await form.get("diagnostics").arrayBuffer());
      deliveries.push({path:request.url,body:JSON.parse(form.get("feedback")),zip});
    } else deliveries.push({ path: request.url, body: JSON.parse(bytes.toString()) });
    response.writeHead(201, { "Content-Type": "application/json" });
    response.end(JSON.stringify({ accepted: true, ...(request.url.endsWith("/content") && { receipt: "fixture_receipt_0123456789abcdefghij", expires_at: "2030-01-01T00:00:00Z" }) }));
  });
  await new Promise((done) => receiver.listen(0, "127.0.0.1", done));
  process.env.AGENTB_FEEDBACK_FIXTURE_URL = `http://127.0.0.1:${receiver.address().port}`;
  const temp = await mkdtemp(join(tmpdir(), "agentb-38d-"));
  harness = await start({ exe: join(app, "Agent_b.exe"), appRoot: resolve("."), configure(config){
    config.services={notes:{kind:"http",base_url:process.env.AGENTB_FEEDBACK_FIXTURE_URL,auth:"none",allowed_methods:["GET"],timeout_s:5,max_body_kb:64}};
  }, data: join(temp, "data"), viewport: { width: 1280, height: 860 } });
  page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" });
  await page.locator("#chat-composer").waitFor({ state: "attached" });
});

after(async () => {
  await harness?.stop();
  receiver?.close();
});

async function capture(thumb,question){
  assert.equal(await panel().locator(".feedback-thumb."+thumb).count(),1);
  assert.equal(await panel().locator("textarea").count(),1);
  assert.equal(await panel().locator("button").count(),2);
  assert.equal(await panel().locator(".feedback-include em").innerText(),"(may contain chat data)");
  assert.ok(await panel().getByLabel(question).isVisible());
  for(const [width,height] of [[304,254],[1920,1080],[1280,860]]){
    await page.setViewportSize({width,height});
    const box=await panel().boundingBox();
    assert.ok(box.x>=0 && box.y>=0 && box.x+box.width<=width && box.y+box.height<=height);
    assert.ok(await panel().evaluate(el=>el.scrollWidth<=el.clientWidth+1));
    if(out)await page.screenshot({path:join(out,thumb+"-"+width+".png")});
  }
}

test("a thumb alone and Send delivers the rating, and the thumb stays lit 38d", async () => {
  await answer("first answer to rate");
  await lastThumb("positive").click();
  await panel().waitFor();
  await capture("positive","What would you like to tell us?");
  assert.equal(await panel().locator("input[type=checkbox]").isChecked(), false, "the answer is not included unless ticked");
  if (out) {
    await mkdir(out, { recursive: true });
    await page.screenshot({ path: join(out, "38d-panel-1280x860.png") });
  }
  const sent = deliveries.length;
  await panel().getByRole("button", { name: "Send" }).click();
  await panel().waitFor({ state: "detached" });
  const fresh = deliveries.slice(sent);
  assert.deepEqual(fresh.map((delivery) => delivery.path), ["/v1/feedback/rating"]);
  assert.equal(fresh[0].body.rating, "positive");
  assert.equal(await lastThumb("positive").getAttribute("aria-pressed"), "true", "the thumb on the end line stays lit");
});

test("one thumb, optional text and diagnostics in one Send 38v", async () => {
  await answer("second answer to rate");
  await lastThumb("negative").click();
  await panel().waitFor();
  await capture("negative","What can we improve?");
  await panel().getByLabel("What can we improve?").fill("it took too long");
  await panel().getByLabel(/Send additional diagnostics/).check();
  const sent = deliveries.length;
  await panel().getByRole("button", { name: "Send" }).click();
  await panel().waitFor({ state: "detached" });
  const fresh = deliveries.slice(sent);
  assert.deepEqual(fresh.map(d=>d.path),["/v1/feedback/content"]);
  const {body,zip}=fresh[0];
  assert.equal(body.rating,"negative");
  assert.equal(body.comment,"it took too long");
  assert.equal(body.diagnostics_opt_in,true);
  assert.equal(body.client,"windows");
  assert.equal(zip.subarray(0,2).toString(),"PK");
  for(const name of ["answer.txt","run.jsonl","chat.jsonl","errors.jsonl","app.json"]) assert.ok(zip.includes(name));
  console.log("diagnostic bytes",zip.length);
});

test("text holding a key is refused on one line, kept, and nothing is sent until it is fixed 38d", async () => {
  await answer("third answer to rate");
  await lastThumb("negative").click();
  await panel().waitFor();
  const key = "sk-" + "standin".repeat(4);
  const box = panel().getByLabel("What can we improve?");
  await box.fill(`it pasted my key ${key}`);
  const sent = deliveries.length;
  await panel().getByRole("button", { name: "Send" }).click();
  const line = panel().locator(".feedback-status");
  await line.waitFor({ state: "visible" });
  assert.match(await line.textContent(), /passwords or keys/);
  assert.ok(await line.evaluate((node) => { const probe = document.createElement("span"); probe.style.color = "var(--alarm)"; node.append(probe); const red = getComputedStyle(probe).color === getComputedStyle(node).color; probe.remove(); return red; }), "the line is in the alarm colour");
  assert.equal(await box.inputValue(), `it pasted my key ${key}`, "his text is kept");
  assert.equal(deliveries.length, sent, "nothing was sent");
  await box.fill("it pasted my key, now taken out");
  await panel().getByRole("button", { name: "Send" }).click();
  await panel().waitFor({ state: "detached" });
  assert.deepEqual(deliveries.slice(sent).map((delivery) => delivery.path), ["/v1/feedback/rating", "/v1/feedback/content"]);
});

test("closing the panel or leaving the chat sends nothing 38d", async () => {
  await answer("fourth answer to rate");
  const sent = deliveries.length;
  await lastThumb("positive").click();
  await panel().waitFor();
  await panel().getByLabel("What would you like to tell us?").fill("written, then closed");
  await panel().getByRole("button", { name: "Close" }).click();
  await panel().waitFor({ state: "detached" });
  await lastThumb("positive").click();
  await panel().waitFor();
  await panel().getByLabel("What would you like to tell us?").fill("written, then the chat was left");
  await page.goto(`${harness.base}/chat`, { waitUntil: "domcontentloaded" }); // he leaves the chat
  await page.locator("#chat-composer").waitFor({ state: "attached" });
  assert.equal(await panel().count(), 0);
  await sleep(500);
  assert.equal(deliveries.length, sent, "nothing was sent");
});

// Item 388: one end line under each finished turn: how it ended, the run's time, when, and the
// answer's controls; hidden until the pointer or focus is in the turn, taking its space throughout.
const lastTurn = () => page.locator(".chat-response").last();
const endLine = () => lastTurn().locator(".chat-turn-end");
async function sendAndEnd(text, { stop = false } = {}) {
  const before = await page.locator(".chat-turn-end").count();
  await page.locator("#chat-composer textarea").fill(text);
  await page.keyboard.press("Enter");
  if (stop) {
    await page.locator('#chat-send[data-mode="stop"]').waitFor({ timeout: 15000 });
    await sleep(1500);
    assert.equal(await page.locator(".chat-turn-end").count(), before, "no end line while the run works");
    await page.locator("#chat-send").click();
  }
  await page.waitForFunction((count) => document.querySelectorAll(".chat-turn-end").length > count, before, { timeout: 60000 });
  await page.mouse.move(2, 2);
  await sleep(300);
}
const ending = () => endLine().evaluate((line) => ({
  text: [...line.children].filter((node) => !node.matches(".chat-response-actions")).map((node) => node.textContent).join(" "),
  title: line.querySelector("time")?.title || "", opacity: getComputedStyle(line).opacity,
  buttons: [...line.querySelectorAll(".chat-response-action")].map((button) => button.getAttribute("aria-label")),
  height: line.closest(".chat-response").getBoundingClientRect().height,
}));

test("a finished turn ends with one line, shown on hover and focus, moving nothing (388 checks 1-3)", async () => {
  await sendAndEnd("hello again");
  const hidden = await ending();
  assert.equal(hidden.opacity, "0", "hidden while the pointer is elsewhere");
  assert.match(hidden.text, /^Done · \d+s · \d{1,2}:\d{2}( [AP]M)?$/, hidden.text);
  assert.ok(hidden.title.length > hidden.text.split(" · ").at(-1).length, "the full date and time on hover");
  assert.equal(hidden.buttons.length, 5, "copy, read aloud, Retry and both ratings");
  assert.deepEqual([hidden.buttons[0], ...hidden.buttons.slice(2)], ["Copy response", "Retry", "Rate response thumbs up", "Rate response thumbs down"]);
  assert.equal(await lastTurn().locator(".chat-finished-answer .chat-response-actions").count(), 0, "nothing to the right of the answer");
  assert.doesNotMatch(await lastTurn().innerText(), /Worked \d/, "no Worked <n> s");
  await lastTurn().hover();
  const shown = await ending();
  assert.equal(shown.opacity, "1", "shown with the pointer over the turn");
  assert.equal(shown.height, hidden.height, "showing it moves nothing");
  await page.mouse.move(2, 2);
  await endLine().locator(".chat-response-action").first().focus();
  assert.equal((await ending()).opacity, "1", "shown while keyboard focus is in it");
});

test("stopped by him and ended by the server each say so; reopened, every line is the same (388 checks 1 and 3)", async () => {
  await sendAndEnd("load fixture 30 0", { stop: true });
  const stopped = await ending();
  assert.match(stopped.text, /^Stopped by you · \d+s · /, stopped.text);
  assert.ok(!stopped.buttons.includes("Copy response") && !stopped.buttons.includes("Speak response"), "no copy or read aloud without answer text");
  await sendAndEnd("server error fixture");
  const failed = await ending();
  assert.match(failed.text, /^Ended: the model server returned an error · \d+s · /, failed.text);
  const before = await page.locator(".chat-turn-end").evaluateAll((lines) => lines.map((line) => line.textContent));
  await page.reload({ waitUntil: "domcontentloaded" });
  await page.waitForFunction((count) => document.querySelectorAll(".chat-turn-end").length === count, before.length, { timeout: 15000 });
  assert.deepEqual(await page.locator(".chat-turn-end").evaluateAll((lines) => lines.map((line) => line.textContent)), before, "the same lines after reopening");
  if (out) {
    try {
      for (const [name, width] of [["1280", 1280], ["narrow", 304]]) {
        await page.setViewportSize({ width, height: 860 });
        if (width < 400) {
          await page.evaluate(() => localStorage.setItem("agentb.chat-list", JSON.stringify({ width: 240, hidden: true })));
          await page.reload({ waitUntil: "domcontentloaded" });
          await page.locator(".chat-turn-end").nth(before.length - 1).waitFor({ state: "attached" });
        }
        await sleep(400);
        for (const [kind, turn] of [["done", page.locator(".chat-response").filter({ hasText: "ui harness reply" }).last()], ["stopped", page.locator(".chat-response").nth(before.length - 2)], ["ended", lastTurn()]]) {
          await turn.scrollIntoViewIfNeeded();
          await turn.hover();
          await turn.screenshot({ path: join(out, `388-end-line-${kind}-${name}.png`) });
        }
      }
    } finally {
      await page.setViewportSize({ width: 1280, height: 860 });
      await page.evaluate(() => localStorage.removeItem("agentb.chat-list"));
    }
  }
});

test("38x changed files open both diffs without undo controls", async () => {
  for (const suffix of ["one","two"]) await writeFile(undoPath("alpha-"+suffix),"before\n");
  await page.evaluate(() => {
    window.undoSeen = false;
    window.undoWatch = new MutationObserver(records => {
      for (const record of records) for (const node of record.addedNodes)
        if (node.matches?.(".chat-file-undo,.chat-file-undo-all") || node.querySelector?.(".chat-file-undo,.chat-file-undo-all")) window.undoSeen = true;
    });
    window.undoWatch.observe(document.querySelector("#chat-log"),{subtree:true,childList:true});
  });
  await sendAndEnd("acceptance: undo-files alpha");
  const turn = lastTurn();
  await turn.getByRole("button",{name:"2 files changed"}).click();
  await turn.locator(".chat-file-open").nth(1).waitFor();
  for (const file of await turn.locator(".chat-file-open").all()) await file.click();
  await turn.locator(".chat-file-diff").nth(1).waitFor();
  assert.deepEqual(await turn.locator(".chat-file-diff-line.added").allTextContents().then(lines=>lines.map(line=>line.match(/alpha-\w+-changed/)?.[0])),["alpha-one-changed","alpha-two-changed"]);
  assert.equal(await turn.locator(".chat-file-list > *").count(),2);
  assert.equal(await page.getByRole("button",{name:/^Undo/}).count(),0);
  assert.equal(await page.evaluate(()=>{window.undoWatch.disconnect();return window.undoSeen}),false);
  await retryCapture("diff",turn.locator(".chat-file-open").last());
});

const retryButton = () => page.getByRole("button",{name:"Retry",exact:true});
const undoPath = name=>join(harness.initial.sessions[new URL(page.url()).searchParams.get("session")].workspace_dir,"undo-"+name+".txt");
async function retryCapture(label, locator) {
 if(!out) return locator.hover();
 for(const [width,height] of [[304,254],[1920,1080],[1280,860]]){
   await page.setViewportSize({width,height});
   await page.mouse.move(width-1,1);
   await page.evaluate(width=>{
     document.body.classList.toggle("chat-list-visible",width>304);
     document.body.classList.toggle("chat-list-hidden",width===304);
     document.querySelector(".chat-list-panel").hidden=width===304;
   },width);
   if(label==="diff"){
     await locator.evaluate(el=>el.closest(".chat-file-item").scrollIntoView({block:"center"}));
     assert.ok(await page.locator(".chat-file-row").evaluateAll(rows=>rows.every(row=>row.scrollWidth<=row.clientWidth+1 && row.lastElementChild.scrollWidth<=row.lastElementChild.clientWidth+1)));
   } else await locator.hover({timeout:3000});
   if(label!=="fold" && label!=="diff")await page.locator(".retry-tip").filter({hasText:/Retry ·/}).waitFor({timeout:3000});
   await sleep(160);
   if(label!=="fold" && label!=="diff"){
     const tip=await page.locator(".retry-tip").boundingBox(), button=await locator.boundingBox();
     assert.ok(tip.y>=0 && tip.y+tip.height<=height && (tip.y>=button.y+button.height || tip.y+tip.height<=button.y));
   }
   await page.screenshot({path:join(out,label+"-"+width+".png")});
   assert.ok(await page.locator("#chat-log").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
 }
}
test("38w Retry checks every file before undo",async()=>{
 await sendAndEnd("acceptance: undo-files conflict");
 await writeFile(undoPath("conflict-two"),"outside change");
 const n=harness.modelRequests.length;
 await retryButton().click({timeout:5000});
 await page.locator(".chat-response-feedback.alarm").waitFor({timeout:4000});
 assert.match(await lastTurn().innerText(),/undo-conflict-two.txt/);
 assert.equal(await readFile(undoPath("conflict-one"),"utf8"),"conflict-one-changed\n");
 assert.equal(harness.modelRequests.length,n);
});
test("38w Retry restores bytes, preserves prefix, hides while working and folds attempts",async()=>{
 const original="original\r\n";
 await writeFile(undoPath("retry-one"),original);
 const prompt="acceptance: undo-files retry";
 await sendAndEnd(prompt);
 assert.equal(await retryButton().count(),1);
 await retryButton().hover();
 await page.locator(".retry-tip").filter({hasText:/2 file changes/}).waitFor({timeout:4000});
 await retryCapture("retry",retryButton());
 const requests=()=>harness.modelRequests.filter(r=>r.stream&&r.messages.at(-1)?.content===prompt);
 const first=JSON.stringify(requests()[0].messages);
 for(let count=1;count<=2;count++){
   await retryButton().click();
   await page.locator(".earlier-attempt").nth(count-1).waitFor({timeout:5000});
   assert.equal(await retryButton().count(),0);
   await retryButton().waitFor({timeout:8000});
   assert.equal(await page.locator(".earlier-attempt").count(),count);
   assert.equal(JSON.stringify(requests()[count].messages),first);
 }
 const fold=page.locator(".earlier-attempt").first();
 assert.equal(await readFile(undoPath("retry-one"),"utf8"),original);
 await assert.rejects(readFile(undoPath("retry-two")),{code:"ENOENT"});
 await retryCapture("fold",fold);
 assert.match(await fold.innerText(),/2 file changes undone/);
 await fold.locator("summary").click();
 assert.match(await fold.innerText(),/UNDO FILES retry DONE/);
 assert.equal(await fold.locator("button").count(),0);
 await page.reload();
 await page.locator(".earlier-attempt").nth(1).waitFor({timeout:5000});
});
test("38w command and service warning reflects both repeated calls", async()=>{
 await sendAndEnd("retry effects fixture");
 assert.equal(serviceHits,1);
 await retryCapture("warning",retryButton());
 assert.match(await page.locator(".retry-tip span").innerText({timeout:3000}),/1 service call and 1 command/);
 const before=await page.locator(".earlier-attempt").count();
 await retryButton().click();
 await page.waitForFunction(n=>document.querySelectorAll(".earlier-attempt").length>n,before,{timeout:6000});
 await page.waitForFunction(()=>document.querySelector(".chat-response:last-of-type .retry"),null,{timeout:12000});
 assert.equal(serviceHits,2);
 const results=harness.modelRequests.filter(r=>r.stream&&r.messages.some(m=>m.content==="retry effects fixture")&&r.messages.at(-1)?.role==="tool");
 assert.equal(results.length,2);
 for(const r of results) assert.ok(r.messages.some(m=>m.role==="tool"&&m.content.includes("fixture")));
});
