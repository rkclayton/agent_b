// Items 38e and 35t: a pick stays quiet until the first message. The first run uses the
// selected agent and folder. Agent changes after that run still get a notice.
//   AGENTB_APP=<folder with Agent_b.exe> node --test tests/chat-agent-pick-acceptance.mjs
// AGENTB_PICK_TABLE=<file> writes the W0 table of what each path leaves in the chat and journal.
import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, test } from "node:test";
import { sleep, start } from "./ui-harness.mjs";

const app = resolve(process.env.AGENTB_APP || ".");
const marks = { ui: "prompt marker for the first agent", research: "prompt marker for the second agent", review: "prompt marker for the third agent" };
let harness, temp, folder;
const table = [];

const post = async (path, data) => {
  const response = await harness.context.request.post(`${harness.base}${path}`, { data, headers: { "X-AgentB-Mutation-Token": harness.mutationToken } });
  return { status: response.status(), body: await response.json().catch(() => ({})) };
};
const session = async (id) => { const response = await harness.context.request.get(`${harness.base}/api/state?session=${encodeURIComponent(id)}`); return (await response.json()).sessions[id]; };
const notices = (chat) => (chat || []).filter((entry) => entry.type === "notice" && entry.text).map((entry) => entry.text);
async function idle(id) {
  for (const deadline = Date.now() + 20000; Date.now() < deadline; await sleep(50)) {
    const current = await session(id);
    if (current?.run?.last_run_id && current.run.status === "idle") return current;
  }
  throw new Error("the run did not finish");
}
async function firstRun(id, text, page) {
  const before = harness.modelRequests.length;
  if (page) await page.locator("#chat-send").click();
  else assert.ok((await post("/api/message", { session_id: id, text })).status < 300);
  const current = await idle(id);
  const system = harness.modelRequests.slice(before).find((request) => request.messages?.some((message) => message.role === "user" && String(message.content).includes(text)));
  const prompt = JSON.stringify(system?.messages?.filter((message) => message.role === "system") || []);
  return { current, agent: Object.keys(marks).find((key) => prompt.includes(marks[key])) || "none" };
}

before(async () => {
  temp = await mkdtemp(join(tmpdir(), "agentb-38e-"));
  folder = join(temp, "picked-folder");
  await mkdir(folder, { recursive: true });
  harness = await start({
    exe: join(app, "Agent_b.exe"), appRoot: resolve("."), data: join(temp, "data"), agents: ["Research", "Review"],
    configure: (config) => { for (const agent of config.agents) agent.prompt = marks[agent.name.toLowerCase()]; },
  });
  assert.equal((await post("/api/repositories", { path: folder })).status, 200);
});

after(async () => {
  if (process.env.AGENTB_PICK_TABLE) await writeFile(process.env.AGENTB_PICK_TABLE, table.join("\n") + "\n");
  await harness?.stop();
});

test("a chat with two early agent picks keeps its draft and shows the last pick once 35t", async () => {
  const id = (await post("/api/sessions", { label: "Unstarted", folder })).body.session.id;
  const page = await harness.context.newPage();
  await page.goto(`${harness.base}/chat?setup=skip&session=${encodeURIComponent(id)}`);
  const draft = page.locator("#chat-task");
  const text = "first message after picking";
  await draft.fill(text);
  for (const agent of ["research", "review"]) assert.ok((await post(`/api/sessions/${id}`, { agent_id: agent })).status < 300);
  assert.deepEqual(notices((await session(id)).chat), [], "agent picks are quiet before posting");
  assert.equal(await draft.inputValue(), text, "agent picks preserve the draft");
  const moved = await post(`/api/sessions/${id}/folder`, { path: folder });
  assert.equal(moved.status, 404, "the existing chat folder is immutable");
  assert.equal(moved.body.next_path, undefined);
  const { current, agent } = await firstRun(id, text, page);
  assert.deepEqual(notices(current.chat), ["Chat started with Review."]);
  const userIndex = current.chat.findIndex((entry) => entry.type === "user" && entry.text === text);
  assert.equal(current.chat[userIndex - 1]?.text, "Chat started with Review.");
  const log = page.locator("#chat-log");
  await log.getByText("Chat started with Review.", { exact: true }).waitFor();
  const transcript = await log.innerText();
  assert.ok(transcript.indexOf("Chat started with Review.") < transcript.indexOf(text));
  await page.close();
  assert.equal(agent, "review", "the run used the last agent picked");
  assert.equal(current.workspace_dir.toLowerCase(), folder.toLowerCase(), "the run used the folder picked");
  table.push(`early agent picks | chat: ${JSON.stringify(notices(current.chat))} | runs with: ${agent}, picked folder`);
});

test("a started chat still says the agent changed 38e", async () => {
  const id = (await post("/api/sessions", { label: "Started" })).body.session.id;
  const first = await firstRun(id, "first message before a change");
  assert.deepEqual(notices(first.current.chat), [], "the default agent gets no starting notice");
  assert.ok((await post(`/api/sessions/${id}`, { agent_id: "research" })).status < 300);
  let shown = [];
  for (const deadline = Date.now() + 5000; Date.now() < deadline && !shown.length; await sleep(50)) shown = notices((await session(id)).chat);
  assert.deepEqual(shown, ["Agent changed from UI to Research."]);
  const moved = await post(`/api/sessions/${id}/folder`, { path: folder });
  const { agent } = await firstRun(id, "second message after the change");
  table.push(`(c) started idle chat | journal: session.updated with notice | chat: "${shown[0]}" | folder: ${moved.status}${moved.body.next_path ? " next_path" : ""} | runs with: ${agent}, original folder | error: none`);
});

test("W0 rows (d) and (e) 38e", { skip: !process.env.AGENTB_PICK_TABLE }, async () => {
  const id = (await post("/api/sessions", { label: "Running" })).body.session.id;
  await post("/api/message", { session_id: id, text: "stream fixture answer 4 50" });
  for (const deadline = Date.now() + 5000; Date.now() < deadline && (await session(id)).run.status !== "running"; await sleep(30));
  const agent = await post(`/api/sessions/${id}`, { agent_id: "research" });
  const moved = await post(`/api/sessions/${id}/folder`, { path: folder });
  const done = await idle(id);
  await sleep(300);
  const after = await session(id);
  table.push(`(d) running chat | agent: ${agent.status} ${agent.body.status || agent.body.title || ""} | folder: ${moved.status}${moved.body.next_path ? " next_path" : ""} | chat after the run: ${JSON.stringify(notices(after.chat))} | agent then: ${after.agent_id} | folder then: ${after.workspace_dir.toLowerCase() === folder.toLowerCase() ? "picked" : "own"} | run ended ${done.run.status}`);
  const created = await post("/api/sessions", { agent_id: "research", folder });
  const fresh = created.body.session;
  const { current, agent: ran } = await firstRun(fresh.id, "first message in a folder chat");
  table.push(`(e) new chat from a folder row | create: ${created.status} | chat: ${JSON.stringify(notices(current.chat))} | runs with: ${ran}, ${current.workspace_dir.toLowerCase() === folder.toLowerCase() ? "picked" : "own"} folder | error: none`);
});
