import test from "node:test";
import assert from "node:assert/strict";
import {readFile,writeFile,mkdtemp,mkdir} from "node:fs/promises";
import {join,resolve} from "node:path";
import {tmpdir} from "node:os";
import {start} from "./ui-harness.mjs";
import {removeTreeWithinAllowedRoots} from "../tools/removal-guard.mjs";
import {auditLayoutSnapshot,collectLayoutSnapshot} from "./layout-gate.mjs";

test("visualizations keep their PDF and CSV exports and plain answers have no download bar",async t=>{
  const temp=await mkdtemp(join(tmpdir(),"export-"));
  const out=process.env.PROOF||temp;
  const app=process.env.AGENTB_APP||process.env.PROOF||".";
  await mkdir(out,{recursive:true});
  const {html,data}=process.env.EXPORT_INPUT ? JSON.parse(await readFile(process.env.EXPORT_INPUT,"utf8")) : {
    html:'<h1>Inventory</h1><ab-chart kind="bar" title="Groups" rows="source0" x="group" y="count"></ab-chart><ab-table title="Sites" rows="source1"></ab-table><ab-chart kind="line" rows="source2" x="group" y="count"></ab-chart><table><caption>Plain</caption><tr><th>count</th><th>group</th></tr>'+Array.from({length:4},(_,i)=>'<tr><td>'+(1200+i)+'</td><td>Group '+i+'</td></tr>').join("")+'</table>',
    data:[2,145,3,4].map(n=>Array.from({length:n},(_,i)=>({group:"Group "+i,count:i+1200})))
  };
  let turn=0;
  const harness=await start({exe:resolve(app,"Agent_b.exe"),appRoot:resolve("."),data:join(temp,"data"),isolatedBrowser:true,
    configure(config){config.agents[0].toolset.push("visualization");},
    modelHandler:async (request,response,payload)=>{
      if(!payload.stream)return false;
      const calls=[data.slice(0,3).map((_,i)=>["read_file","source"+i,{path:"sample"+i+".json",visualization_only:true}]),[["visualization","summary",{html}]]][turn];
      const delta=calls?{tool_calls:calls.map(([name,id,args],index)=>({index,id,type:"function",function:{name,arguments:JSON.stringify(args)}}))}:{content:turn===2?"Complete.":"# Totals\n\n|Group|Count|\n|---|---:|\n|A|1234|\n|B|29|"};
      turn++;
      response.writeHead(200,{"Content-Type":"text/event-stream"});
      response.end("data: "+JSON.stringify({choices:[{delta,finish_reason:calls?"tool_calls":"stop"}]})+"\n\ndata: [DONE]\n\n");
      return true;
    }});
  t.after(async()=>{await harness.stop();removeTreeWithinAllowedRoots(temp,[tmpdir()],"export fixture")});
  const [id]=Object.keys(harness.initial.sessions);
  for(const [i,rows] of data.entries()) await writeFile(join(harness.initial.sessions[id].workspace_dir,"sample"+i+".json"),JSON.stringify(rows));
  const page=await harness.context.newPage();
  page.setDefaultTimeout(10000);
  await page.exposeFunction("printFixture",async()=> (await page.pdf({printBackground:true,preferCSSPageSize:true,path:join(out,"answer.pdf")})).toString("base64"));
  await page.addInitScript(()=>{
    if(window!==top)return;
    localStorage.setItem("agentb.chat-list",'{"hidden":true}');
    window.saved=[];
    window.showSaveFilePicker=async options=>({createWritable:async()=>({async write(blob){saved.push([options.startIn,blob.type==="text/csv"?await blob.text():blob.size]);},async close(){}})});
    const host=new EventTarget();
    host.postMessage=async()=>host.dispatchEvent(new MessageEvent("message",{data:{data:await window.printFixture()}}));
    // The fixture sends the same print request to headless Chromium without opening a dialog.
    window.chrome.webview=host;
  });
  await page.goto(harness.base+"/chat?setup=skip&session="+id);
  const send=async text=>{await page.locator("#chat-task").fill(text);await page.locator("#chat-send").click()};
  await send("Show totals");
  const card=page.locator(".chat-visualization"), bar=card.locator(".answer-downloads");
  await bar.waitFor({timeout:15000});
  const saved=async i=>{await page.waitForFunction(i=>saved.length>i,i);return page.evaluate(i=>saved[i],i)};
  await page.locator("#chat-log").dispatchEvent("wheel",{deltaY:-120});
  for(const [width,height] of [[304,254],[1920,1080],[1280,860]]){
    await page.setViewportSize({width,height});
    await page.waitForTimeout(150);
    await bar.evaluate(el=>el.scrollIntoView({block:"start"}));
    await bar.hover({force:true});
    await page.waitForTimeout(250);
    assert.ok(await bar.evaluate(el=>el.getBoundingClientRect().y>=0 && el.getBoundingClientRect().bottom<innerHeight && el.scrollWidth<=el.clientWidth+1&&getComputedStyle(el).opacity==="1"));
    await page.screenshot({path:join(out,"overlay-"+width+".png")});
  }
  await bar.getByText("PDF").click();
  assert.ok((await saved(0))[1]>1000);
  const csv=bar.getByText("CSV",{exact:true});
  const expected=process.env.EXPORT_INPUT ? data : [data[3],...data.slice(0,3)];
  for(const [i,rows] of expected.entries()){
    await csv.click();
    const choices=bar.locator(".export-menu button");
    await choices.first().waitFor({timeout:3500});
    assert.equal(await choices.count(),data.length);
    if(!i) await page.screenshot({path:join(out,"choices.png")});
    await choices.nth(i).click();
    const [dir,text]=await saved(i+1);
    assert.equal(dir,"downloads");
    const fields=Object.keys(rows[0]).sort();
    const want=[fields,...rows.map(row=>fields.map(key=>row[key]))].map(row=>row.map(x=>'"'+String(x).replaceAll('"','""')+'"').join(",")+"\r\n").join("");
    assert.ok(text===want,"all source fields and rows match");
    console.log("source",i,rows.length,"rows match");
  }
  const plain=page.locator(".chat-finished-answer");
  await plain.getByText("Complete.",{exact:true}).waitFor();
  assert.equal(await plain.locator(".answer-downloads").count(),0);
  await send("Make a table");
  const table=plain.locator(".chat-markdown-table");
  await table.waitFor();
  assert.equal(await plain.locator(".answer-downloads").count(),0);
  for(const [width,height] of [[304,254],[1920,1080],[1280,860]]){
    await page.setViewportSize({width,height});
    await table.scrollIntoViewIfNeeded();
    const snapshot=await page.evaluate(collectLayoutSnapshot,".chat-finished-answer:has(.chat-markdown-table)");
    assert.deepEqual(auditLayoutSnapshot(snapshot),[],`plain answer at ${width} × ${height}`);
    await page.screenshot({path:join(out,"plain-"+width+".png")});
  }
});
