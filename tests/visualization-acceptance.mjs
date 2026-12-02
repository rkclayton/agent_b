import assert from "node:assert/strict";
import {createServer} from "node:http";
import {once} from "node:events";
import {mkdir, mkdtemp} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join, resolve} from "node:path";
import {start, waitFor} from "./ui-harness.mjs";
import {removeTreeWithinAllowedRoots} from "../tools/removal-guard.mjs";

const exe = resolve(process.argv[2] || "dist/Agent_b.exe");
const evidence = resolve(process.argv[3] || "logs/evidence/visualization");
await mkdir(evidence, {recursive:true});
const root = await mkdtemp(join(tmpdir(), "agentb-visualization-"));
const billing = {
  rows: [
    {date:"2026-04-01", charge:0, quarter:"Q2", vendor:"<img src=x onerror=alert(1)>"},
    {date:"2026-04-03", charge:-7, quarter:"Q2", vendor:"North"},
    {date:"2026-04-19", charge:null, quarter:"Q3", vendor:"South"},
    {date:"2026-05-01", charge:.3, quarter:"Q3", vendor:"South"},
  ],
  periods:[{period:"Q2",total:.1},{period:"Q3",total:.3}],
  unit:"USD", population:"All billed accounts", as_of:"2026-05-02", reported:4, expected:5,
  url:"https://source.example.test/billing",
};
const tracker = {
  tickets:[
    {logged:"2026-04-01", hours:0, state:"Open", team:"One"},
    {logged:"2026-04-03", hours:-2, state:"Open", team:"One"},
    {logged:"2026-04-19", hours:null, state:"Done", team:"Two"},
    {logged:"2026-05-01", hours:11, state:"Done", team:"Two"},
  ],
  totals:[{sprint:"Sprint 4",effort:8},{sprint:"Sprint 5",effort:13}],
  measure_unit:"hours", cohort:"All tickets", updated:"2026-05-03", samples:4, planned:4,
  link:"https://source.example.test/projects",
};
const cases = new Map();
const bodies = [];
const sourceCalls = [];
function fixture(question, service, view, fields = {}, options = {}) {
  const id="result-"+(cases.size+1);
  cases.set(question,{service, id, view, fields, ...options});
  return id;
}
const trend = "Where are the figures headed?";
const prior = "Are we spending more than last quarter?";
const alternate = "How does this period stack up against the previous one?";
const group = "What makes up the result?";
const cover = "How current and complete is the result?";
const plain = "Give me the exact answer in text only.";
fixture(trend,"billing","line",{rows_path:"rows",label:"date",value:"charge",unit:"unit"});
fixture("What changed over time on the project?","tracker","line",{rows_path:"tickets",label:"logged",value:"hours",unit:"measure_unit"});
fixture("Which category is biggest?","billing","bar",{rows_path:"rows",label:"vendor",value:"charge",unit:"unit"});
fixture("What are the exact entries?","tracker","table",{rows_path:"tickets",fields:["logged","hours","team"]});
const compare = {rows_path:"periods",label:"period",value:"total",unit:"unit",population:"population",baseline_row:0,current_row:1,detail_path:"rows",detail_fields:["date","quarter","charge"]};
const compareTracker = {rows_path:"totals",label:"sprint",value:"effort",unit:"measure_unit",population:"cohort",baseline_row:0,current_row:1};
const earlierID=fixture(prior,"billing","comparison",compare);
fixture(alternate,"billing","comparison",compare);
fixture("How much work changed since the prior sprint?","tracker","comparison",compareTracker);
fixture(group,"billing","grouped",{rows_path:"rows",label:"quarter",fields:["vendor","charge"]});
fixture("What makes up the project result?","tracker","grouped",{rows_path:"tickets",label:"state",fields:["team","hours"]});
fixture(cover,"billing","table",{rows_path:"rows",fields:["date","charge"],as_of:"as_of",reported:"reported",expected:"expected",source_link:"url"});
fixture("How complete is the project result?","tracker","table",{rows_path:"tickets",fields:["logged","hours"],as_of:"updated",reported:"samples",expected:"planned",source_link:"link"});
fixture(plain,"billing");
fixture("What was the single figure?","scalar");
fixture("Does this partial page show a trend?","billing","line",{rows_path:"rows",label:"date",value:"charge"},{limit:24,invalid:true});
fixture("What if the baseline is missing?","billing","comparison",{...compare,baseline_row:9},{invalid:true});
fixture("Compare across different units.","mismatch","comparison",compare,{invalid:true});
fixture("How much of this export is loaded?","unsafe","table",{rows_path:"rows",fields:["date","charge"],as_of:"as_of",reported:"reported",expected:"expected",source_link:"url"});
fixture("Recover another chat’s result.",null,"table",{rows_path:"rows",fields:["date","charge"]},{reference:earlierID,invalid:true});
fixture("Recover a malformed reference.",null,"table",{rows_path:"rows",fields:["date","charge"]},{reference:"../../outside",invalid:true});

const send=(res,obj)=>{res.setHeader("Content-Type","application/json");res.end(JSON.stringify(obj));};
const services={
  "/billing":billing,"/tracker":tracker,"/scalar":{total:1},
  "/mismatch":{...billing,periods:[{period:"Q2",total:.1,unit:"CAD"},{period:"Q3",total:.3,unit:"USD"}]},
  "/unsafe":{...billing,as_of:undefined,url:"javascript:alert(1)"},
};
const model=createServer(async(req,res)=>{
  if(req.url.endsWith("/models"))return send(res,{data:[{id:"ui-harness"}]});
  if(req.url in services){sourceCalls.push(req.url);return send(res,services[req.url]);}
  if(!req.url.endsWith("/chat/completions")){res.writeHead(404).end();return;}
  let raw=""; for await(const part of req)raw+=part;
  const body=JSON.parse(raw);bodies.push(body);
  if(!body.stream)return send(res,{choices:[{message:{content:"Fixture title"},finish_reason:"stop"}]});
  const last=body.messages.findLastIndex(m=>m.role==="user");
  const example=cases.get(body.messages[last]?.content);
  const prior=body.messages.slice(last+1);
  const call=(name,id,args)=>({tool_calls:[{index:0,id,type:"function",function:{name,arguments:JSON.stringify(args)}}]});
  let delta={content:"Fixture answer. "+(body.messages[last]?.content || "")};
  if(example){
    const {service,id,view,fields,limit,reference}=example;
    if(service && !prior.some(m=>m.tool_call_id===id))delta=call("call_service",id,{service,method:"GET",path:service,...(limit?{limit}:{})});
    else if(view && !prior.some(m=>m.tool_call_id==="view-"+id))delta=call("visualization","view-"+id,{result_id:reference||id,view,...fields});
  }
  res.setHeader("Content-Type","text/event-stream");
  res.end("data: "+JSON.stringify({choices:[{delta,finish_reason:delta.tool_calls?"tool_calls":"stop"}]})+"\n\ndata: [DONE]\n\n");
});
model.listen(0,"127.0.0.1"); await once(model,"listening");
const url="http://127.0.0.1:"+model.address().port;
let harness;
try {
  harness=await start({exe,appRoot:resolve("."),data:join(root,"app"),configure:cfg=>{
    cfg.connections[0].base_url=url;
    cfg.agents[0].toolset.push("visualization");
    for(const name of ["billing","tracker","scalar","mismatch","unsafe"])cfg.services[name]={base_url:url,auth:"none",allowed_methods:["GET"],timeout_s:5,max_body_kb:64};
  }});
  const [id]=Object.keys(harness.initial.sessions);
  let page=await harness.context.newPage();
  const go=async(chatID=id)=>page.goto(harness.base+"/chat?setup=skip&session="+chatID);
  const newChat=async(label)=>{
    const created=await page.request.post(harness.base+"/api/sessions",{data:{label},headers:{"X-AgentB-Mutation-Token":harness.mutationToken}});
    assert.equal(created.status(),201);
    return (await created.json()).session.id;
  };
  await go();
  const responseFor=question=>page.getByText("Fixture answer. "+question,{exact:true}).locator("xpath=ancestor::section[contains(@class,'chat-response')][1]");
  const sendQuestion=async(question)=>{
    await page.locator("#chat-task").fill(question);
    await page.locator("#chat-send").click();
    const row=responseFor(question);
    await row.waitFor();
    await page.waitForFunction(()=>document.querySelector("#chat-send")?.dataset.mode==="send");
    const test=cases.get(question);
    if(test?.view && !test.invalid)await row.getByRole("region",{name:"Visualization",exact:true}).waitFor({timeout:12000});
    else assert.equal(await row.locator(".chat-visualization").count(),0,question);
    return row;
  };
  const retained = [trend,prior,group,cover,"How much work changed since the prior sprint?","What makes up the project result?","How complete is the project result?"];
  for(const question of cases.keys()){
    if(question.startsWith("Recover")) continue;
    if(question==="What was the single figure?")await go(await newChat("Exceptional result fixtures"));
    const row=await sendQuestion(question);
    const box=row.locator(".chat-visualization");
    if(question===trend){
      const points=await box.locator("circle").evaluateAll(nodes=>nodes.map(node=>Number(node.getAttribute("cx"))));
      assert.equal(points.length,3);
      assert.ok(points[1]-points[0] < points[2]-points[1]);
      await box.getByRole("button",{name:"Explore breakdown"}).focus();await page.keyboard.press("Enter");
      const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
      await dialog.locator("summary").focus();await page.keyboard.press("Enter");
      assert.deepEqual(await dialog.locator("tbody tr").allTextContents(),["2026-04-010","2026-04-03-7","2026-04-19—","2026-05-010.3"]);
      await page.keyboard.press("Escape");
      await dialog.waitFor({state:"hidden"});
    }
    if(question===prior||question===alternate)assert.match(await box.innerText(),/Q2[\s\S]*Q3[\s\S]*Change \+0.2 USD/);
    if(question==="How much work changed since the prior sprint?")assert.match(await box.innerText(),/Sprint 4[\s\S]*Sprint 5[\s\S]*Change \+5 hours/);
    if(question===group||question==="What makes up the project result?"){
      const detail=box.locator("summary").first();
      await detail.focus();await page.keyboard.press("Enter");
      assert.equal(await detail.locator("..").getAttribute("open"),"");
      assert.equal(await detail.locator("..").locator("tbody tr").count(),2);
    }
    if(question==="Which category is biggest?"){
      assert.equal(await box.locator("img").count(),0);
      assert.match(await box.innerText(),/<img src=x onerror=alert\(1\)>/);
      const axes=await box.locator(".visualization-track i:first-child").evaluateAll(nodes=>nodes.map(node=>parseFloat(node.style.left)));
      assert.ok(axes[0]>0 && axes[0]<100);
    }
    if(question===cover){assert.match(await box.innerText(),/As of 2026-05-02.*4 reported.*5 expected.*4 rows loaded.*Partial/);assert.equal(await box.getByText("Source",{exact:true}).getAttribute("href"),billing.url);}
    if(question==="How complete is the project result?")assert.match(await box.innerText(),/As of 2026-05-03.*4 reported.*4 expected/);
    if(question==="How much of this export is loaded?"){assert.doesNotMatch(await box.innerText(),/As of/);assert.equal(await box.locator("a").count(),0);}
    console.log("Pass",question);
  }
  assert.ok(bodies.some(body=>body.tools?.some(tool=>tool.function?.name==="visualization")));
  assert.ok(bodies.some(body=>body.messages.some(message=>message.tool_call_id===earlierID && String(message.content).includes("result_id"))));
  await harness.stop();
  harness=await start({exe,appRoot:resolve("."),data:join(root,"app"),reuseConfig:true,configure:cfg=>{
    cfg.connections[0].base_url=url;
  }});
  page=await harness.context.newPage();
  await go();
  await responseFor(plain).waitFor();
  await page.evaluate(async id=>{
    const entry=document.querySelector('script[src$="/workspace.js"]');
    const {loadSessionHistory,store}=await import(new URL("bus.js",entry.src).href);
    for(let n=0;n<5 && store.sessions[id]?.history_start>0;n++)await loadSessionHistory(id,true);
  },id);
  for(const question of retained)await responseFor(question).locator(".chat-visualization").waitFor();
  for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
    await page.setViewportSize({width,height});
    assert.equal(await page.locator(".chat-delivered-file").count(),0,"service paths are never file cards");
    if(width===304 && await page.locator("body.chat-list-visible").count()){
      const edge=await page.locator(".chat-list-resize").boundingBox();
      await page.mouse.move(edge.x+edge.width/2,edge.y+20);
      await page.mouse.down();
      await page.mouse.move(0,edge.y+20);
      await page.mouse.up();
    }
    if(width===304 || width===1280){
      const edge=await page.locator("#chat-resize-handle").boundingBox();
      await page.mouse.move(edge.x+edge.width/2,edge.y+edge.height/2);
      await page.mouse.down();
      await page.mouse.move(edge.x+edge.width/2,width===304 ? height-1 : edge.y-110);
      await page.mouse.up();
    }
    const button=responseFor(prior).getByRole("button",{name:"Explore breakdown"});
    await button.evaluate(node=>node.scrollIntoView({block:"center"}));
    await button.focus();
    const visibleInChat=()=>button.evaluate(node=>{
      const button=node.getBoundingClientRect(), chat=document.querySelector("#chat-log").getBoundingClientRect();
      return button.top>=chat.top-1 && button.bottom<=chat.bottom+1;
    });
    assert.equal(await visibleInChat(),true);
    await page.screenshot({path:join(evidence,"inline-"+width+".png")});
    const before=sourceCalls.length;
    const scroll=await page.locator("#chat-log").evaluate(node=>node.scrollTop);
    for(const via of ["button","Escape"]){
      await page.keyboard.press("Enter");
      const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
      await dialog.waitFor();
      const widthCheck=await dialog.evaluate(el=>el.scrollWidth<=el.clientWidth+1);
      assert.equal(widthCheck,true,"dialog horizontal fit "+width);
      await dialog.locator("summary").focus();await page.keyboard.press("Enter");
      assert.equal(await dialog.locator("tbody tr").count(),4);
      await page.screenshot({path:join(evidence,"breakdown-"+width+".png")});
      if(via==="button")await dialog.getByRole("button",{name:"Back to chat"}).click();
      else await page.keyboard.press("Escape");
      await page.locator(".chat-visualization-dialog").waitFor({state:"detached"});
      await waitFor(()=>button.evaluate(el=>document.activeElement===el),"focus restoration");
      assert.equal(await visibleInChat(),true);
      if(width!==304)assert.equal(await page.locator("#chat-log").evaluate(node=>node.scrollTop),scroll);
    }
    assert.equal(sourceCalls.length,before);
    await page.screenshot({path:join(evidence,"returned-"+width+".png")});
  }
  await page.setViewportSize({width:1280,height:860});
  await go(await newChat("Isolation fixture"));
  await sendQuestion("Recover another chat’s result.");
  await sendQuestion("Recover a malformed reference.");
  console.log("Reopen, focus restoration, no refetch, narrow and wide layout, and chat isolation passed.");
} finally {
  await harness?.stop();
  model.closeAllConnections(); model.close();
  try { removeTreeWithinAllowedRoots(root,[tmpdir()],"visualization fixture"); } catch {}
}
