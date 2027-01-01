import { delimitedRows } from "./tabular-values.js";

function printAnswer(root) {
  if (document.querySelector(".printing-answer")) throw Error("busy");
  root.classList.add("printing-answer");
  const host = window.chrome?.webview;
  const frame = root.querySelector("iframe.visualization-frame");
  if (!host) {
    try { if (frame) window.open(frame.src, "_blank", "noopener,noreferrer"); else window.print(); } finally { root.classList.remove("printing-answer"); }
    return;
  }
  return new Promise((resolve,reject)=>{
    const finish = data => {
      clearTimeout(timer);
      host.removeEventListener("message", receive);
      root.classList.remove("printing-answer");
      if (data?.startsWith("JVBERi0")) resolve(new Blob([Uint8Array.from(atob(data), c=>c.charCodeAt(0))], {type:"application/pdf"}));
      else reject(Error("print"));
    };
    const receive = e => { if (e.data?.data || e.data?.printFailed) finish(e.data.data); };
    const timer = setTimeout(()=>finish(null),30000);
    host.addEventListener("message",receive);
    host.postMessage(frame ? "answer.frame " + frame.src : "answer.print");
  });
}

async function save(root,title,rows) {
  const ext = rows ? "csv" : "pdf", mime = rows ? "text/csv" : "application/pdf";
  const name = (title || "Answer").replace(/[<>:"/\\|?*\x00-\x1f]/g," ").trim().slice(0,90) || "Answer";
  const error = root.querySelector(".export-error");
  error.textContent = "";
  try {
    const picker = window.showSaveFilePicker?.bind(window);
    if (!rows && !window.chrome?.webview) return await printAnswer(root);
    const handle = picker && await picker({startIn:"downloads",suggestedName:name+"."+ext,types:[{description:ext.toUpperCase(),accept:{[mime]:["."+ext]}}]});
    const blob = rows ? new Blob(["\uFEFF",delimitedRows(rows,",")],{type:mime}) : await printAnswer(root);
    if (handle) {
      const stream = await handle.createWritable();
      try {
        await stream.write(blob);
        await stream.close();
      } catch (e) {
        await stream.abort().catch(()=>{});
        throw e;
      }
    } else {
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = name+"."+ext;
      a.click();
      setTimeout(()=>URL.revokeObjectURL(a.href),30000);
    }
  } catch (e) {
    if (e.name !== "AbortError") error.textContent = "Couldn’t save "+ext.toUpperCase()+". Try again.";
  }
}

function button(label) {
  const b = document.createElement("button");
  b.type="button";
  b.setAttribute("aria-label",label);
  b.innerHTML='<svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" aria-hidden="true"><path d="M8 2v8M4.5 6.5 8 10l3.5-3.5M3 13h10"/></svg>';
  b.append(label);
  return b;
}

export function answerDownloads(root,api,source) {
  const bar=document.createElement("div"), error=document.createElement("span");
  bar.className="answer-downloads";
  error.className="export-error";
  error.setAttribute("role","status");
  const pdf=button("PDF"), csv=button("CSV");
  bar.append(error,pdf,csv);
  const frame=root.querySelector("iframe.visualization-frame");
  const title=()=>frame?.dataset.title || root.querySelector("h1,h2,h3,p")?.textContent || "Answer";
  pdf.onclick=()=>save(root,title());
  const refresh=()=>{ csv.hidden=frame ? frame.dataset.csv!=="true" : !root.querySelector("table"); };
  frame?.addEventListener("export-ready",refresh);
  bar.refresh=refresh;
  csv.onclick=async()=>{
    error.textContent="";
    try {
      let tables;
      if (frame) {
        csv.disabled=true;
        const plain=await frameTables(frame);
        const filled=frame.dataset.filled==="true" ? (await api("/api/message/export",{session_id:source.sessionID,entry_key:source.entryKey})).tables : [];
        let index=0;
        tables=plain.map(slot=>{
          if (!slot.filled) return slot;
          const table=filled[index++];
          return {name:table.name||slot.name,rows:table.rows};
        });
        if(index!==filled.length) throw Error("sections");
      } else {
        tables=[];
        let heading="";
        for(const element of root.querySelectorAll("h1,h2,h3,h4,h5,h6,table")){
          if(element.tagName!=="TABLE"){heading=element.textContent;continue;}
          tables.push({name:element.caption?.textContent||heading,rows:Array.from(element.rows,r=>Array.from(r.cells,c=>c.textContent))});
        }
      }
      if (!tables.length) throw Error("rows");
      return save(root,title(),combinedRows(tables));
    } catch { error.textContent="Full rows unavailable. Reopen the answer."; }
    finally {csv.disabled=false;}
  };
  return bar;
}

export function combinedRows(tables) {
  if(tables.length===1) return tables[0].rows;
  const result=[];
  for(const [i,{name,rows}] of tables.entries()){
    result.push([name || "Table "+(i+1)]);
    for(const row of rows) result.push(row);
    result.push([]);
  }
  return result;
}

// A frame may return only strings. Nothing it posts starts a save or supplies a path.
function frameTables(frame) {
  return new Promise((resolve,reject)=>{
    const finish=tables=>{
      clearTimeout(timer);
      window.removeEventListener("message",receive);
      if (!Array.isArray(tables) || tables.length>64) return reject();
      let left=4<<20;
      for(const table of tables){
        if(typeof table?.name!=="string" || table.name.length>128) return reject();
        if(table.filled===true) continue;
        if(table.filled || !Array.isArray(table.rows) || !table.rows.length) return reject();
        for(const row of table.rows){
          if(!Array.isArray(row) || !row.length) return reject();
          for(const c of row) if(typeof c!=="string" || (left-=c.length+8)<0) return reject();
        }
      }
      resolve(tables);
    };
    const receive=e=>{if(e.source===frame.contentWindow && e.data?.abTables===1)finish(e.data.tables);};
    const timer=setTimeout(()=>finish(null),3000);
    window.addEventListener("message",receive);
    frame.contentWindow.postMessage("answer.tables","*");
  });
}
