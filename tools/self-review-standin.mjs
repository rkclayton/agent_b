import { createServer } from "node:http";

// Item 369: a stand-in model for the self-review's tests. After the review message it reads each file
// named in it as the scenario says, then answers. Scenarios: "whole" (each file in one read), "cut"
// (the first file in a window too small, never continued), "findings" (whole, then two findings),
// "empty" (no answer), "slow" (answers only after the run is stopped).
export async function startStandIn(scenario = "whole") {
  const state = { reads: [] };
  const server = createServer(async (request, response) => {
    let raw = "";
    for await (const chunk of request) raw += chunk;
    if (request.url.includes("/models")) { response.end(JSON.stringify({ data: [{ id: "stub" }] })); return; }
    const body = raw ? JSON.parse(raw) : {};
    const messages = body.messages || [];
    const text = (value) => Array.isArray(value) ? value.map((part) => part?.text || "").join("") : String(value ?? "");
    const last = messages.at(-1) || {};
    if (!body.stream) {
      const handOff = "DONE:\nRead the files.\nNEXT:\nAnswer.\nFILES CHANGED:\nnone\nOPEN QUESTIONS:\nnone";
      response.end(JSON.stringify({ choices: [{ index: 0, message: { role: "assistant", content: text(last.content).startsWith("Write a compact hand-off") ? handOff : "ok" }, finish_reason: "stop" }], usage: { prompt_tokens: 10, completion_tokens: 10 } }));
      return;
    }
    const review = messages.find((one) => one.role === "user" && text(one.content).startsWith("Review these files"));
    const files = review ? text(review.content).split("\n")[0].replace(/^Review these files from release [^:]+: /, "").replace(/\.$/, "").split(", ") : [];
    const done = messages.filter((one) => one.role === "tool").length;
    response.writeHead(200, { "Content-Type": "text/event-stream" });
    const send = (delta, finish = null) => response.write(`data: ${JSON.stringify({ choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`);
    // usage as the harness estimates it, ten tokens per 36 characters, so the window fills as it would
    const prompt = Math.ceil(messages.reduce((sum, one) => sum + text(one.content).length + JSON.stringify(one.tool_calls || []).length, 0) * 10 / 36);
    const end = () => { response.write(`data: ${JSON.stringify({ choices: [], usage: { prompt_tokens: prompt, completion_tokens: 20 } })}\n\n`); response.end("data: [DONE]\n\n"); };
    if (scenario === "slow") { await new Promise((done) => setTimeout(done, 60_000)); send({ content: "late" }, "stop"); end(); return; }
    const plan = files.map((file, index) => scenario === "cut" && index === 0 ? { path: file, offset: 1, limit: 200 } : { path: file, offset: 1, limit: 262144 });
    if (done < plan.length) {
      const args = plan[done];
      state.reads.push(args);
      send({ tool_calls: [{ index: 0, id: `call-${done + 1}`, type: "function", function: { name: "read_file", arguments: JSON.stringify(args) } }] }, "tool_calls");
      end();
      return;
    }
    if (scenario === "empty") { send({ content: "" }, "stop"); end(); return; }
    const lines = scenario === "findings"
      ? [`FINDING: ${files[0]}:10 | a dropped body is still counted complete | one omitted body reports partial`, `FINDING: ${files[0]}:20 | numbers decode as float64 | id 9007199254740993 stays exact`]
      : files.map((file) => `NONE: ${file}`);
    send({ content: [...lines, "END OF REVIEW"].join("\n") }, "stop");
    end();
  });
  await new Promise((done) => server.listen(0, "127.0.0.1", done));
  return { url: `http://127.0.0.1:${server.address().port}`, state, close: () => new Promise((done) => { server.closeAllConnections?.(); server.close(done); }) };
}
