import assert from "node:assert/strict";
import {createServer} from "node:http";
import {once} from "node:events";
import {mkdir, mkdtemp, readFile, writeFile} from "node:fs/promises";
import {tmpdir} from "node:os";
import {join, resolve} from "node:path";
import {start, waitFor} from "./ui-harness.mjs";
import {removeTreeWithinAllowedRoots} from "../tools/removal-guard.mjs";

// Wheel the visible transcript, including when the composer overlaps its edge.
async function wheelTranscript(page, delta) {
  const point = await page.locator("#chat-log").evaluate(log => {
    const box = log.getBoundingClientRect();
    for (const y of [.5, .25, .75]) for (const x of [.5, .75, .25]) {
      const left = box.left + box.width*x, top = box.top + box.height*y;
      if (log.contains(document.elementFromPoint(left, top))) return {left, top};
    }
    throw new Error("Transcript has no visible wheel target");
  });
  await page.mouse.move(point.left, point.top);
  await page.mouse.wheel(0, delta);
}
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
const departments=Array.from({length:19},(_,i)=>({department:"Department "+i,actual:[12,0,-4,null][i]??(i===3?null:i),budget:i===0?8:i}));
const localInput=(path)=>({tool:"read_file",args:{path,visualization_only:true}});
const inputs=[localInput("january.json"),localInput("february.json"),localInput("broken.json")];
const parts=Array.from({length:80},(_,i)=>({period:i<40?"January":"February",amount:i===64?1000:1}));
const total="What was the covered total?";
const history="How did the monthly totals change?";
const localBars="Where did spending differ from budget?";
const serviceBars="How many devices are monitored by type?";
const webView="What happened to the devices?";
const generated="make up some data and use visualization to show me";
const upgradeQuestion="Can you visualize the billing result in this chat?";
const equipment="Show the devices and their properties.";
const shipments="Show the shipment records.";
const deployment="Which deployment events occurred?";
const cpuHistory="What happened to CPU use?";
const localChanges="Which catalogue settings need my attention?";
const webChanges="Why does this roster look different today?";
const simpleChange="What happened to the first catalogue threshold?";
const textChanges="Explain the roster changes in text only.";
const csvExport="Which records have the largest projection gap?";
const catalogueBefore={rows:[
  {device:{id:"001"},limits:{threshold:12},state:"Ready",note:"Needs review"},
  {device:{id:"002"},state:"Steady"},
  {device:{id:"003"},state:"Held"},
]};
const catalogueAfter={rows:[
  {device:{id:"002"},state:"Steady"},
  {device:{id:"004"},state:"Active"},
  {device:{id:"001"},limits:{threshold:null},state:"Ready"},
]};
const rosterBefore={people:[
  {reference:"person-a",role:"Editor",starts:"2026-05-01T04:00:00.123456789-04:00"},
  {reference:"person-b",role:"Reader"},
]};
const rosterAfter={people:[
  {reference:"person-c",role:"Reviewer",starts:null},
  {reference:"person-a",role:"Editor",starts:"2026-05-02T04:00:00.987654321-04:00"},
]};
const csvRows=Array.from({length:21},(_,i)=>({
  identifier:["0007","Café, North","Both \"quoted\" lines\ncontinued","2026-05-01T04:00:00.123456789-04:00"][i] ?? `Record ${i}`,
  projected:i===0 ? "9007199254740993" : String(i),
  actual:i===3 ? null : String(i-2),
}));
const csvFixture=JSON.stringify({rows:csvRows.map(row=>({
  identifier:row.identifier,projected:JSON.rawJSON(row.projected),actual:row.actual===null?null:JSON.rawJSON(row.actual),
})),reported:21,expected:25});
const devices=Array.from({length:7},(_,i)=>({
 displayName:`Assembly floor device ${i} with a long descriptive name`,category:"AccessPoint",
 address:`192.0.2.${10+i}`,monitored:i%2===0,updatedAt:"2026-05-01T08:00:00.123456789Z",
}));
const inputIDs = (id, count) => Array.from({length:count},(_,i)=>id+"-"+i);
fixture(total,null,"summary",{value:"amount",aggregate:"sum",rows_path:"rows"},{inputs,noView:true});
fixture(history,null,"bar",{label:"period",value:"amount",aggregate:"sum",rows_path:"rows"},{inputs});
fixture(localBars,null,"bar",{label:"department",value:"actual",value2:"budget",unit:"unit",rows_path:"rows"},{inputs:[localInput("departments.json")]});
fixture(serviceBars,"devices","bar",{rows_path:"rows",label:"device_type",value:"monitored",value2:"total"});
fixture(webView,null,"timeline",{rows_path:"rows",label:"when",event:"event",fields:["note"]},{inputs:[{tool:"fetch_url",args:{path:"/incidents"}}]});
fixture(generated,null,"table",{title:"Example estimates",fields:["planet","estimate","confirmed"],sample_rows:[{planet:"Alpha",estimate:7,confirmed:true},{planet:"Beta",estimate:12,confirmed:false}]});
fixture(equipment,"inventory","table",{title:"Devices",rows_path:"rows",fields:["displayName","address","monitored","category","updatedAt"]});
fixture(shipments,null,"table",{rows_path:"rows",fields:["shipmentId","address","received","status","scannedAt"]},{inputs:[localInput("shipments.json")]});
fixture(deployment,null,"timeline",{rows_path:"rows",label:"recorded",event:"activity",fields:["version"]},{inputs:[localInput("deployments.json")]});
fixture(cpuHistory,"cpu","line",{rows_path:"rows",label:"stamp",value:"percent",unit:"unit"});
fixture(upgradeQuestion,"billing","table",{rows_path:"rows",fields:["date","charge"]},{upgrade:true});
const catalogue=[localInput("catalogue-before.json"),localInput("catalogue-after.json")];
const roster=["/roster-before","/roster-after"].map(path=>({tool:"fetch_url",args:{path}}));
fixture(localChanges,null,"before_after",{rows_path:"rows",key:"device.id",fields:["limits.threshold","state","note"],before_label:"Previous catalogue",after_label:"Current catalogue"},{inputs:catalogue,snapshots:true});
fixture(webChanges,null,"before_after",{rows_path:"people",key:"reference",fields:["role","starts"],before_label:"Yesterday",after_label:"Today"},{inputs:roster,snapshots:true});
fixture(simpleChange,null,null,{},{inputs:catalogue,answer:"The threshold of 12 was cleared."});
fixture(textChanges,null,null,{},{inputs:roster,answer:"Person B left, person C joined, and person A’s start time changed."});
fixture(csvExport,null,"bar",{rows_path:"rows",label:"identifier",value:"projected",value2:"actual",reported:"reported",expected:"expected"},{inputs:[localInput("breakdown.json")]});

const send=(res,obj)=>{res.setHeader("Content-Type","application/json");res.end(JSON.stringify(obj));};
const services={
  "/billing":billing,"/tracker":tracker,"/scalar":{total:1},
  "/mismatch":{...billing,periods:[{period:"Q2",total:.1,unit:"CAD"},{period:"Q3",total:.3,unit:"USD"}]},
  "/unsafe":{...billing,as_of:undefined,url:"javascript:alert(1)"},
  "/devices":{rows:departments.slice(0,9).map(({department,actual,budget})=>({device_type:department.replace("Department","Type"),monitored:actual,total:budget}))},
  "/inventory":{rows:devices},
  "/roster-before":rosterBefore,
  "/roster-after":rosterAfter,
  "/cpu":{unit:"%",rows:[
    {stamp:"2026-05-01T08:00:00Z",percent:0},{stamp:"2026-05-01T08:01:00Z",percent:8},
    {stamp:"2026-05-01T08:05:00Z",percent:null},{stamp:"2026-05-01T08:30:00Z",percent:22},
  ]},
  "/incidents":{rows:[
    {when:"2026-05-01T04:01:00.987654321-04:00",event:"Recovered",note:"Health check green"},
    {when:"2026-05-01T04:00:00.123456789-04:00",event:"Restarted",note:"Warm restart"},
    {when:"2026-05-01T08:00:00.123456789Z",event:"Reconnect requested",note:"Same instant"},
  ]},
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
    const {service,id,view,fields,limit,reference,inputs}=example;
    if(service && !prior.some(m=>m.tool_call_id===id))delta=call("call_service",id,{service,method:"GET",path:service,...(limit?{limit}:{})});
    else {
      const ids=inputIDs(id,inputs?.length||0);
      const i=ids.findIndex(key=>!prior.some(m=>m.tool_call_id===key));
      if(i>=0) {
        const {tool,args}=inputs[i];
        delta=call(tool,ids[i],tool==="fetch_url"?{url:"http://127.0.0.1:"+model.address().port+args.path,visualization_only:true}:args);
      } else if(view && !prior.some(m=>m.tool_call_id==="view-"+id)) {
        const source=example.snapshots?{baseline_result_id:ids[0],result_id:ids[1]}:
          fields.sample_rows?{}:ids.length===1?{result_id:ids[0]}:ids.length?{result_ids:ids}:{result_id:reference||id};
        delta=call("visualization","view-"+id,{...source,view,...fields});
      } else if(example.answer) {
        delta.content += "\n\n"+example.answer;
      }
    }
  }
  res.setHeader("Content-Type","text/event-stream");
  res.end("data: "+JSON.stringify({choices:[{delta,finish_reason:delta.tool_calls?"tool_calls":"stop"}]})+"\n\ndata: [DONE]\n\n");
});
model.listen(0,"127.0.0.1"); await once(model,"listening");
const url="http://127.0.0.1:"+model.address().port;
const startFixture=options=>start({...options,isolatedBrowser:true,reachable:false});
let harness;
try {
  harness=await startFixture({exe,appRoot:resolve("."),data:join(root,"app"),configure:cfg=>{
    cfg.connections[0].base_url=url;
    cfg.agents[0].toolset.push("visualization");
    for(const name of ["billing","tracker","scalar","mismatch","unsafe","devices","inventory","cpu"])cfg.services[name]={base_url:url,auth:"none",allowed_methods:["GET"],timeout_s:5,max_body_kb:64};
  }});
  const [id]=Object.keys(harness.initial.sessions);
  const openPage=async()=>{
    const tab=await harness.context.newPage();
    tab.setDefaultTimeout(15000);
    return tab;
  };
  let page=await openPage();
  const writeInputs=async(chatID)=>{
    const state=await harness.getState();
    const folder=state.sessions[chatID].workspace_dir;
    await Promise.all([
      writeFile(join(folder,"january.json"),JSON.stringify({rows:parts.slice(0,40)})),
      writeFile(join(folder,"february.json"),JSON.stringify({rows:parts.slice(40)})),
      writeFile(join(folder,"broken.json"),"{broken"),
      writeFile(join(folder,"departments.json"),JSON.stringify({rows:departments,unit:"USD"})),
      writeFile(join(folder,"catalogue-before.json"),JSON.stringify(catalogueBefore)),
      writeFile(join(folder,"catalogue-after.json"),JSON.stringify(catalogueAfter)),
      writeFile(join(folder,"breakdown.json"),csvFixture),
      writeFile(join(folder,"shipments.json"),JSON.stringify({rows:devices.map((row,i)=>({
        shipmentId:`PC-${i}-EXPRESS`,address:`1230 Example Avenue, Unit ${i}`,received:!row.monitored,status:"In transit",scannedAt:row.updatedAt,
      }))})),
      writeFile(join(folder,"deployments.json"),JSON.stringify({rows:[
        {recorded:"2026-05-01T09:05:00Z",activity:"Published",version:"2.0.1"},
        {recorded:"2026-05-01T09:01:00Z",activity:"Built",version:"2.0.1"},
        {recorded:"2026-05-01T09:01:00Z",activity:"Checked",version:"2.0.1"},
      ]})),
    ]);
  };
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
    await row.waitFor().catch(async error=>{
      console.error("Fixture request",question,"selected",await page.evaluate(()=>JSON.parse(sessionStorage.getItem("agentb.selection")||"null")));
      console.error("Visible transcript",await page.locator("#chat-log").innerText());
      console.error("Last requests",bodies.slice(-4).map(body=>body.messages.findLast(message=>message.role==="user")?.content));
      throw error;
    });
    await page.waitForFunction(()=>document.querySelector("#chat-send")?.dataset.mode==="send");
    const test=cases.get(question);
    if(test?.view && !test.invalid && !test.noView)await row.getByRole("region",{name:"Visualization",exact:true}).waitFor({timeout:12000});
    else assert.equal(await row.locator(".chat-visualization").count(),0,question);
    return row;
  };
  const checkChanges=async(question, box)=>{
    assert.equal(await box.locator(".visualization-changes li").count(),3);
    assert.match(await box.innerText(),/3 shown.*4 changes loaded/);
    const button=box.getByRole("button",{name:"Show all data"});
    await button.click();
    const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
    const actual=await dialog.locator("tbody tr").evaluateAll(rows=>rows.map(row=>[...row.cells].map(cell=>cell.textContent)));
    assert.deepEqual(actual,question===localChanges?[
      ["001","Limits threshold","Changed","12","null"],
      ["001","Note","Removed","Needs review","Absent"],
      ["003","State","Removed","Held","Absent"],
      ["004","State","Added","Absent","Active"],
    ]:[
      ["person-a","Starts","Changed","2026-05-01T04:00:00.123456789-04:00","2026-05-02T04:00:00.987654321-04:00"],
      ["person-b","Role","Removed","Reader","Absent"],
      ["person-c","Role","Added","Absent","Reviewer"],
      ["person-c","Starts","Added","Absent","null"],
    ]);
    await dialog.getByRole("button",{name:"Back to chat"}).click();
    await waitFor(()=>button.evaluate(el=>document.activeElement===el),"comparison focus restoration");
  };
  const checkExport=async box=>{
    assert.match(await box.innerText(),/7 shown.*21 rows loaded.*Partial/);
    await box.getByRole("button",{name:"Show all data"}).click();
    const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
    assert.match(await dialog.innerText(),/21 rows loaded.*Partial/);
    await dialog.getByRole("button",{name:"Next",exact:true}).click();
    assert.equal(await dialog.locator("tbody tr").count(),5);
    const sourceCount=sourceCalls.length;
    const download=page.waitForEvent("download");
    await dialog.getByRole("button",{name:"Download",exact:true}).press("Enter");
    await dialog.getByRole("link",{name:"Download CSV"}).press("Enter");
    const file=await download;
    assert.match(file.suggestedFilename(),/^[a-z0-9-]+\.csv$/);
    const exported=join(root,"breakdown.csv");
    await file.saveAs(exported);
    const contents=await readFile(exported,"utf8");
    const records=[];
    let row=[], offset=0;
    for(const match of contents.matchAll(/"((?:[^"]|"")*)"([,]|\r\n)/g)){
      assert.equal(match.index,offset);
      offset+=match[0].length;
      row.push(match[1].replaceAll('""','"'));
      if(match[2]==="\r\n"){records.push(row);row=[];}
    }
    assert.equal(offset,contents.length);
    assert.deepEqual(records,[["Identifier","Projected","Actual"],...csvRows.map(row=>[row.identifier,row.projected,row.actual??""])]);
    assert.equal(await dialog.locator("tbody tr").count(),5);
    assert.equal(sourceCalls.length,sourceCount);
    await dialog.getByRole("button",{name:"Back to chat"}).click();
  };
  const retained = [trend,prior,group,cover,"How much work changed since the prior sprint?","What makes up the project result?","How complete is the project result?"];
  let extendedID;
  for(const question of cases.keys()){
    if(question.startsWith("Recover")||cases.get(question).upgrade) continue;
    if(question==="What was the single figure?")await go(await newChat("Exceptional result fixtures"));
    if(question===total){extendedID=await newChat("Authorized visualization sources");await writeInputs(extendedID);await go(extendedID);}
    const row=await sendQuestion(question);
    const box=row.locator(".chat-visualization");
    if(question===trend){
      const points=await box.locator("circle").evaluateAll(nodes=>nodes.map(node=>Number(node.getAttribute("cx"))));
      assert.equal(points.length,3);
      assert.ok(points[1]-points[0] < points[2]-points[1]);
      await box.getByRole("button",{name:"Show all data"}).focus();await page.keyboard.press("Enter");
      const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
      assert.deepEqual(await dialog.locator("tbody tr").allTextContents(),["2026-04-010","2026-04-03-7","2026-04-19—","2026-05-010.3"]);
      await page.keyboard.press("Escape");
      await dialog.waitFor({state:"hidden"});
    }
    if(question===prior||question===alternate)assert.match(await box.innerText(),/Q2[\s\S]*Q3[\s\S]*Change \+0.2 USD/);
    if(question==="How much work changed since the prior sprint?")assert.match(await box.innerText(),/Sprint 4[\s\S]*Sprint 5[\s\S]*Change \+5 hours/);
    if(question===group||question==="What makes up the project result?"){
      await box.getByRole("button",{name:"Show all data"}).click();
      const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
      const detail=dialog.locator("summary").first();
      await detail.focus();await page.keyboard.press("Enter");
      assert.equal(await detail.locator("..").getAttribute("open"),"");
      assert.equal(await detail.locator("..").locator("li").count(),2);
      await dialog.getByRole("button",{name:"Back to chat"}).click();
    }
    if(question==="Which category is biggest?"){
      assert.equal(await box.locator("img").count(),0);
      assert.match(await box.innerText(),/<img src=x onerror=alert\(1\)>/);
      const axes=await box.locator(".visualization-track i:first-child").evaluateAll(nodes=>nodes.map(node=>parseFloat(node.style.left)));
      assert.ok(axes[0]>0 && axes[0]<100);
    }
    if(question===cover){assert.match(await box.innerText(),/As of 2026-05-02.*4 reported.*5 expected.*4 rows loaded.*Partial/);assert.equal(await box.getByText("Source",{exact:true}).getAttribute("href"),billing.url);}
    if(question==="How complete is the project result?")assert.match(await box.innerText(),/As of 2026-05-03.*4 reported.*4 expected/);
    if(question==="How much of this export is loaded?"){assert.doesNotMatch(await box.innerText(),/As of/);assert.equal(await box.locator("a:not([download])").count(),0);}
    if(question===total)assert.ok(bodies.some(body=>body.messages.some(msg=>msg.role==="tool"&&/Total 1079 across 80 covered records from 2 inputs; 1 inputs skipped/.test(msg.content))));
    if(question===history)assert.match(await box.innerText(),/January[\s\S]*40[\s\S]*February[\s\S]*1039[\s\S]*80 covered[\s\S]*1 skipped/);
    if(question===localBars||question===serviceBars){
      assert.match(await box.innerText(),question===localBars?/7 shown.*19 rows loaded/:/7 shown.*9 rows loaded/);
      const actual=question===localBars?"Department":"Type";
      assert.equal(await box.locator('.visualization-bar[data-series="1"]').count(),7);
      await box.getByRole("button",{name:"Show all data"}).click();
      const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
      assert.deepEqual((await dialog.locator("tbody tr").allTextContents()).slice(0,4),[actual+" 0128",actual+" 101",actual+" 2-42",actual+" 3—3"]);
      assert.equal(await dialog.locator("tbody tr").count(),question===localBars?16:9);
      if(question===localBars){
        await dialog.getByRole("button",{name:"Next",exact:true}).click();
        assert.equal(await dialog.locator("tbody tr").count(),3);
        assert.match(await dialog.locator("tbody tr").last().textContent(),/Department 18/);
      }
      await dialog.getByRole("button",{name:"Back to chat"}).click();
    }
    if(question===webView){
      const timeLabels=await box.locator("svg text").allTextContents();
      assert.deepEqual(timeLabels.filter((_, index)=>index%2===0),["Restarted","Reconnect requested","Recovered"]);
      assert.match(timeLabels[1],/\d{2}:\d{2}/);
    }
    if(question===generated){
      assert.match(await box.innerText(),/Example estimates[\s\S]*Alpha[\s\S]*Yes/s);
      assert.doesNotMatch(await box.innerText(),/Sample data/);
    }
    if(question===deployment)assert.deepEqual((await box.locator("svg text").allTextContents()).filter((_, index)=>index%2===0),["Built","Checked","Published"]);
    if(question===cpuHistory){
      const points=await box.locator("circle").evaluateAll(nodes=>nodes.map(node=>Number(node.getAttribute("cx"))));
      assert.ok(points[1]-points[0]<points[2]-points[1]);
      assert.equal(await box.locator('svg line[stroke-width="2"]').count(),1);
      assert.match(await box.innerText(),/percent.*%/i);
    }
    if(question===localChanges || question===webChanges)await checkChanges(question,box);
    if(question===csvExport)await checkExport(box);
    if(question===simpleChange || question===textChanges)assert.ok((await row.innerText()).includes(cases.get(question).answer));
    console.log("Pass",question);
  }
  assert.ok(bodies.some(body=>body.tools?.some(tool=>tool.function?.name==="visualization")));
  assert.ok(bodies.some(body=>body.messages.some(message=>message.tool_call_id===earlierID && String(message.content).includes("result_id"))));
  console.log("Restarting the desktop fixture.");
  await harness.stop();
  harness=await startFixture({exe,appRoot:resolve("."),data:join(root,"app"),reuseConfig:true,configure:cfg=>{
    cfg.connections[0].base_url=url;
  }});
  page=await openPage();
  const fullHistory=async chatID=>page.evaluate(async id=>{
    const entry=document.querySelector('script[src$="/workspace.js"]');
    const {loadSessionHistory,store}=await import(new URL("bus.js",entry.src).href);
    for(let n=0;n<5 && store.sessions[id]?.history_start>0;n++)await loadSessionHistory(id,true);
  },chatID);
  await go();
  await responseFor(plain).waitFor();
  console.log("Checking the reopened conversation.");
  await fullHistory(id);
  for(const question of retained)await responseFor(question).locator(".chat-visualization").waitFor();
  for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
    await page.setViewportSize({width,height});
    assert.equal(await page.locator(".chat-delivered-file").count(),0,"service paths are never file cards");
    if(width===304 && await page.locator("body.chat-list-visible").count()){
      await page.getByRole("separator",{name:"Collapse chats"}).press("Enter");
    }
    if(width===304 || width===1280){
      const edge=await page.locator("#chat-resize-handle").boundingBox();
      await page.mouse.move(edge.x+edge.width/2,edge.y+edge.height/2);
      await page.mouse.down();
      await page.mouse.move(edge.x+edge.width/2,width===304 ? height-1 : edge.y-110);
      await page.mouse.up();
    }
    const button=responseFor(prior).getByRole("button",{name:"Show all data"});
    await wheelTranscript(page, -180);
    await page.locator("#chat-jump").waitFor();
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
      const contributing=dialog.locator("section").filter({hasText:"Contributing rows"});
      assert.equal(await contributing.locator("tbody tr").count(),4);
      assert.equal(await dialog.locator("tbody tr").count(),6);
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
  await go(extendedID);
  await responseFor(csvExport).waitFor();
  await fullHistory(extendedID);
  for(const question of [history,localBars,serviceBars,webView,generated,deployment,cpuHistory,localChanges,webChanges,csvExport])await responseFor(question).locator(".chat-visualization").waitFor();
  await checkChanges(localChanges,responseFor(localChanges).locator(".chat-visualization"));
  await checkChanges(webChanges,responseFor(webChanges).locator(".chat-visualization"));
  await checkExport(responseFor(csvExport).locator(".chat-visualization"));
  for(const [width,height] of [[304,254],[1280,860],[1920,1080]]){
    await page.setViewportSize({width,height});
    if(width===304){
      const handle=await page.locator("#chat-resize-handle").boundingBox();
      await page.mouse.move(handle.x+handle.width/2,handle.y+handle.height/2);
      await page.mouse.down();
      await page.mouse.move(handle.x+handle.width/2,height-1);
      await page.mouse.up();
    }
    const comparison=responseFor(localChanges).locator(".chat-visualization");
    const log=page.locator("#chat-log");
    const viewport=await log.boundingBox();
    await page.mouse.move(viewport.x+12,viewport.y+8);
    await page.mouse.wheel(0,-200);
    const scrollToPreview=()=>comparison.evaluate(node=>{
      const log=node.closest("#chat-log");
      log.scrollTop+=node.getBoundingClientRect().top-log.getBoundingClientRect().top;
    });
    await scrollToPreview();
    assert.ok(await comparison.evaluate(node=>node.scrollWidth<=node.clientWidth+1));
    await page.screenshot({path:join(evidence,`before-after-inline-${width}.png`)});
    if(width===304){
      assert.ok(await comparison.locator("dl").first().evaluate(node=>getComputedStyle(node).gridTemplateColumns.split(" ").length===1));
      await page.setViewportSize({width,height:560});
      await scrollToPreview();
      await page.screenshot({path:join(evidence,"before-after-inline-304-tall.png")});
      await page.setViewportSize({width,height});
    }
    await comparison.getByRole("button",{name:"Show all data"}).click();
    const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
    assert.ok(await dialog.evaluate(node=>node.scrollWidth<=node.clientWidth+1));
    await dialog.screenshot({path:join(evidence,`before-after-explore-${width}.png`)});
    await dialog.getByRole("button",{name:"Back to chat"}).click();
    if(width===304){
      const handle=await page.locator("#chat-resize-handle").boundingBox();
      await page.mouse.move(handle.x+handle.width/2,handle.y+handle.height/2);
      await page.mouse.down();
      await page.mouse.move(handle.x+handle.width/2,handle.y-70);
      await page.mouse.up();
    }
  }
  for(const width of [304,612,1280]){
    await page.setViewportSize({width,height:720});
    for(const [question,address,field] of [[equipment,"192.0.2.10","updated At"],[shipments,"1230 Example Avenue, Unit 0","scanned At"]]){
      const box=responseFor(question).locator(".chat-visualization");
      await wheelTranscript(page, -240);
      await page.locator("#chat-jump").waitFor();
      await box.evaluate(node=>node.scrollIntoView({block:"center"}));
      assert.match(await box.innerText(),new RegExp(address.replaceAll(".","\\.")));
      assert.match(await box.innerText(),/4 shown.*7 rows loaded/);
      assert.equal(await box.locator("thead th").count(),3);
      assert.ok(await box.evaluate(el=>el.scrollWidth<=el.clientWidth+1));
      await box.screenshot({path:join(evidence,`table-${width}-${question===equipment?"devices":"shipments"}.png`)});
      await box.getByRole("button",{name:"Show all data"}).click();
      const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
      assert.match(await dialog.locator("thead").textContent(),new RegExp(field,"i"));
      assert.ok(await dialog.locator('tbody td[title="2026-05-01T08:00:00.123456789Z"]').count()>0);
      assert.ok(await dialog.evaluate(el=>el.scrollWidth<=el.clientWidth+1));
      await dialog.getByRole("button",{name:"Back to chat"}).click();
    }
    if(width!==612) {
      const box=responseFor(localBars).locator(".chat-visualization");
      await box.getByRole("button",{name:"Show all data"}).click();
      const dialog=page.getByRole("dialog",{name:"Visualization breakdown"});
      assert.ok(await dialog.evaluate(node=>node.scrollWidth<=node.clientWidth+1));
      await dialog.getByRole("button",{name:"Next",exact:true}).click();
      assert.match(await dialog.locator("tbody tr").last().textContent(),/Department 18/);
      await dialog.screenshot({path:join(evidence,`paired-values-${width}.png`)});
      await dialog.getByRole("button",{name:"Back to chat"}).click();
    }
  }
  await page.setViewportSize({width:1280,height:860});
  await go(await newChat("Isolation fixture"));
  await sendQuestion("Recover another chat’s result.");
  await sendQuestion("Recover a malformed reference.");
  if(process.argv[4]){
    console.log("Checking an in-place upgrade from the previous toolset.");
    await harness.stop();
    const profileDir=join(root,"previous");
    const fullBefore="read_file,list_dir,write_file,edit_file,search,shell,remember,recall,fetch_url,web_search,run_script,call_service,delegate,cronjob,image,todo,ask,process,code".split(",");
    const connect=cfg=>{cfg.connections[0].base_url=url;};
    harness=await startFixture({exe:resolve(process.argv[4]),appRoot:resolve("."),data:profileDir,configure:cfg=>{
      connect(cfg);
      cfg.connections[0].agent_profile="ui";
      cfg.agents[0].b="";
      cfg.agents[0].toolset=fullBefore;
      cfg.services.billing={base_url:url,auth:"none",allowed_methods:["GET"],timeout_s:5,max_body_kb:64};
    }});
    const [oldID]=Object.keys(harness.initial.sessions);
    page=await openPage();
    await go(oldID);
    const before=bodies.length;
    await sendQuestion("Answer before the upgrade.");
    assert.ok(bodies.slice(before).some(body=>body.stream&&body.tools?.length));
    assert.ok(!bodies.slice(before).some(body=>body.tools?.some(tool=>tool.function?.name==="visualization")));
    await harness.stop();
    harness=await startFixture({exe,appRoot:resolve("."),data:profileDir,reuseConfig:true,configure:connect});
    page=await openPage();
    await go(oldID);
    await responseFor("Answer before the upgrade.").waitFor();
    const checkpoint=bodies.length;
    try {
      await sendQuestion(upgradeQuestion);
    } catch (error) {
      const state=await harness.getState();
      const session=state.sessions[oldID];
      console.log("Upgrade request evidence",JSON.stringify({
        offered:bodies.slice(checkpoint).map(body=>({tools:body.tools?.map(tool=>tool.function?.name),toolResults:body.messages.filter(msg=>msg.role==="tool").map(msg=>msg.name)})),
        session:{tools:session?.tools,run:session?.run,reason:session?.not_runnable_reason},
        log:await page.locator("#chat-log").innerText(),
      }));
      throw error;
    }
    const after=bodies.slice(checkpoint);
    assert.ok(after.some(body=>body.stream&&body.tools?.some(tool=>tool.function?.name==="visualization")));
    assert.ok(after.some(body=>body.messages.some(m=>m.tool_call_id===cases.get(upgradeQuestion).id&&String(m.content).includes("result_id"))));
    const assigned=(await harness.getState()).sessions[oldID].connection_id;
    const setTool=async enabled=>{
      const reply=await page.request.post(harness.base+"/api/tools/visualization",{
        data:{session_id:oldID,enabled},headers:{"X-AgentB-Mutation-Token":harness.mutationToken},
      });
      assert.equal(reply.status(),200);
      return reply.json();
    };
    const disabled=await setTool(false);
    assert.equal(disabled.deferred,true);
    assert.equal(disabled.effective_enabled,true);
    await setTool(true);
    const fresh=await newChat("Tool profile after upgrade");
    await go(fresh);
    const freshAt=bodies.length;
    await sendQuestion("Answer in a fresh chat.");
    assert.equal((await harness.getState()).sessions[fresh].connection_id,assigned);
    assert.ok(bodies.slice(freshAt).some(body=>body.stream&&body.tools?.some(tool=>tool.function?.name==="visualization")));
    console.log("Previous full toolset upgraded in an existing chat with model turns.");
  }
  console.log("Reopen, focus restoration, no refetch, narrow and wide layout, and chat isolation passed.");
} catch(error) {
  console.error(error);
  throw error;
} finally {
  await harness?.stop();
  model.closeAllConnections(); model.close();
  try { removeTreeWithinAllowedRoots(root,[tmpdir()],"visualization fixture"); } catch {}
}
