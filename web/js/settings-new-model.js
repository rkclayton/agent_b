// split from settings.js (item 3bh): a pure move
import { api, reduce } from "./bus.js";
import { modelChoice } from "./panel-lifetime.js";
import { attr, connectionList, errors, probeMessages, render, sheet } from "./settings.js";
import { current } from "./settings-fields.js";
import { html } from "./settings-save.js";
import { mergeSampling, selectedSampling } from "./settings-change.js";
import { writeSettingsAddress } from "./settings-navigation.js";
import { settingsState } from "./settings-state.js";

// Detection fills the model picker from the address as typed. If the server
// cannot list, the operator can still type a model identifier.
export async function listConnectionModels(id) {
  const prefix = `connections.${id}.`;
  const connection = connectionList().find((item) => item.id === id);
  const base_url = String(current(`${prefix}base_url`, connection?.base_url || "")).trim();
  if (!base_url) return;
  try {
    const listed = await api(`/api/connections/${encodeURIComponent(id)}/models`, { base_url, api_key: current(`${prefix}api_key`, ""), check_window:true });
    probeMessages.set(id, { ...(probeMessages.get(id) || {}), models: listed.models || [], modelDefaults: listed.model_defaults || {}, samplingLookup:listed.sampling_lookup, modelListError: "" });
    if (settingsState.open) render();
  } catch (error) {
	probeMessages.set(id, { ...(probeMessages.get(id) || {}), models: [], modelListError: String(error.message || error) });
	if (settingsState.open) render();
	}
}

export const samplingLimits = {
  temperature:[0,Infinity], top_p:[0,1], top_k:[0,Infinity], min_p:[0,1], presence_penalty:[-2,2], repeat_penalty:[0,Infinity]
};

export function addAgentForm() {
  return `<section class="agent-add-review" data-add-agent><header class="settings-table-title"><h3>Add agent</h3><button type="button" data-action="agent-add-cancel">Cancel</button><button type="button" data-action="agent-add-confirm">Confirm</button></header>
    <label>Name <input name="name" class="setting-input" value="${attr(settingsState.newAgent.name)}"></label>
    <label>Default model <select name="default_model" class="setting-input">${connectionList().map(connection=>`<option value="${attr(connection.id)}" ${settingsState.newAgent.default_model===connection.id?"selected":""}>${html(modelChoice(connection).name || connection.id)}</option>`).join("")}</select></label></section>`;
}
function newModelAddressControl(d) {
  const addresses=new Map();
  for(const connection of connectionList()) {
    if(!connection.base_url) continue;
    if(!addresses.has(connection.base_url)) addresses.set(connection.base_url,[]);
    addresses.get(connection.base_url).push(connection);
  }
  return `<label class="new-model-address-field">Address<span class="new-model-address"><input aria-label="Address" class="setting-input" data-new-field="base_url" value="${attr(d.base_url||"")}">${addresses.size? `<button type="button" aria-label="Existing addresses" aria-expanded="false" data-action="setting-menu-toggle">▾</button><span class="setting-menu" hidden>${[...addresses].map(([address,models])=>`<button type="button" data-action="new-model-address" data-id="${attr(models[0].id)}"><strong>${html(address)}</strong><span>${html(models.map(model=>model.model).filter(Boolean).join(", "))}</span></button>`).join("")}</span>`:""}</span></label>`;
}

function addedModelNames(d) {
  return new Set(connectionList().filter(connection=>connection.base_url===d.base_url).map(connection=>connection.model));
}

export function addModelForm(d) {
  const field=(label,key,defaultValue="",type="text",source="default")=>`<label>${label}<input aria-label="${label}" class="setting-input" data-new-field="${key}" type="${type}" value="${type==="password"?"":attr(d[key] ?? defaultValue)}"><small>${html(d.edits?.has(key)?"set by you":source)}</small></label>`;
  const select=(label,key,value,options,source="default")=>`<label>${label}<select aria-label="${label}" class="setting-input" data-new-field="${key}">${options.map(option=>`<option ${String(d[key]??value)===option?"selected":""}>${attr(option)}</option>`).join("")}</select><small>${html(d.edits?.has(key)?"set by you":source)}</small></label>`;
  const modelDefaults=d.defaults?.[d.model] || {};
  const extra = d.review ? `<label>Model <span data-new-model-choice>${newModelControl(d)}</span><small>detected</small></label>
    ${select("Protocol","protocol","chat-completions",["chat-completions","openai-responses","anthropic-messages"],"detected")}${field("Runs at once","max_concurrent",1,"number")}${field("Timeout (s)","request_timeout_s",900,"number")}
    ${select("Thinking","thinking","true",["true","false"])}${select("Keep thinking","preserve","true",["true","false"])}${field("Thinking budget","max_tokens",0,"number")}${select("Reads images","reads_images",String(modelDefaults.reads_images || false),["true","false"],"detected")}${select("File handling","attachment_handling","auto",["auto","native","extract"])}
    ${field("Usable context","context",modelDefaults.context?.n_ctx || "", "number","server")}${field("Compact at","compact_at_pct",.9,"number")}${field("Compact when done","compact_when_done_pct",.65,"number")}${field("Answer limit","answer_ceiling_seconds",0,"number")}${select("Count tokens","accounting","auto",["auto","exact","estimated"])}
    ${Object.keys(samplingLimits).map(key=>field(key.replaceAll("_"," ")+" · thinking",key,modelDefaults.sampling?.thinking?.[key] ?? "","number","server")+field(key.replaceAll("_"," ")+" · plain","plain_"+key,modelDefaults.sampling?.nonthinking?.[key] ?? "","number","server")).join("")}
    ${field("Model instructions","system_prompt_override")}${field("Document extractor","extract_url")}${field("Start command","start_command")}${field("Stop command","stop_command")}${field("Stop when idle","stop_when_idle_minutes",0,"number")}${select("Check","probe_mode","full",["full","minimal","off"])}` : "";
  return `<section class="agent-add-review add-model-editor"><header class="settings-table-title"><h3>Add model — ${d.review?"review":"address"}</h3><button type="button" data-action="new-model-cancel">Cancel</button><button type="button" data-action="${d.review?"new-model-save":"new-model-detect"}">${d.review?"Confirm":"Detect"}</button></header>
    ${newModelAddressControl(d)}${field("Key","api_key","","password",d.source?"saved sign-in":"default")}${extra}
    <div role="status" class="settings-note" data-new-status>${html(d.status||"")}</div></section>`;
}

function newModelControl(d) {
  const field = 'class="setting-input" aria-label="Model" data-new-field="model"';
  const added=addedModelNames(d);
  if (d.detected?.length) return `<select ${field}>${d.detected.map(name=>`<option value="${attr(name)}" ${d.model===name?"selected":""}>${html(name)}${added.has(name)?" · already added":""}</option>`).join("")}<option value="">Type a model name</option></select>`;
  return `<input ${field} value="${attr(d.model || "")}" list="suggested-models" autocomplete="off"><datalist id="suggested-models">${d.options || ""}</datalist>`;
}

export function updateNewModelControl(d) {
  const node=sheet.querySelector("[data-new-model-choice]");
  if(settingsState.newModel===d && node) node.innerHTML=newModelControl(d);
}

export function newModelStatus(d,text) {
  d.status=text;
  const node=sheet.querySelector("[data-new-status]");
  if (node && settingsState.newModel===d) node.textContent=text;
}

export function updateNewSampling(d) {
  if(settingsState.newModel!==d) return;
  const contextInput=sheet.querySelector('[data-new-field="context"]');
  if(contextInput) contextInput.placeholder=d.defaults?.[d.model]?.context?.n_ctx || "server default";
  const values=d.defaults?.[d.model]?.sampling?.thinking;
  for(const key of Object.keys(samplingLimits)){
    const input=sheet.querySelector(`[data-new-field="${key}"]`);
    if(!input) continue;
    if(!Object.hasOwn(d,key))input.value=values?.[key]??"";
    const origin=input.nextElementSibling || input.parentElement.appendChild(document.createElement("small"));
    origin.textContent=input.value ? Object.hasOwn(d,key) ? "set by you" : "from server" : "";
  }
}

export async function suggestModels(d, detect=false) {
  const revision=++d.revision;
  d.options="";
  d.listError=d.error="";
  const list=sheet.querySelector("#suggested-models");
  if(list) list.replaceChildren();
  if(!d.base_url?.trim()) { if(detect) newModelStatus(d,"Enter an address."); return false; }
  if(detect) newModelStatus(d,"Detecting…");
  try {
    const reply=await api(`/api/connections/${encodeURIComponent(d.source||d.id)}/models`,{base_url:d.base_url,api_key:d.api_key,check_window:true});
    if(revision!==d.revision || settingsState.newModel!==d && !d.saved) return false;
    const names=(reply.models||[]).slice(0,500);
    d.options=names.map(name=>`<option value="${attr(name)}"></option>`).join("");
    const current=sheet.querySelector("#suggested-models");
    if(settingsState.newModel===d && current) current.innerHTML=d.options;
    d.defaults=Object.fromEntries(names.map(name=>[name,reply.model_defaults?.[name]]));
    d.samplingLookup=reply.sampling_lookup;
    if(detect) {
      d.detected=names;
      d.protocol=reply.protocol || d.protocol || "chat-completions";
      const added=addedModelNames(d);
      if(names.length) d.model=names.find(name=>!added.has(name)) || names[0];
      updateNewModelControl(d);
      newModelStatus(d,names.length?"":"No models listed.");
    }
    updateNewSampling(d);
    return true;
  } catch(error) {
    if(revision!==d.revision) return false;
    d.listError=d.error=error.message;
    if(detect) { d.detected=null; updateNewModelControl(d); newModelStatus(d,d.error); }
    if(d.saved && settingsState.open && connectionList().some(c=>c.id===d.id)){errors.set("connections."+d.id,d.error);render()}
    return false;
  }
}

export async function chooseNewServer(d,source,detect=false) {
  d.test++;
  const saved=connectionList().find(c=>c.id===source);
  Object.assign(d,{source,credential:saved?.credential||"",base_url:saved?.base_url||"",api_key:"",model:"",review:false,defaults:null,status:"",options:"",detected:null});
  render();
  d.pending=suggestModels(d,detect);
  if(detect && await d.pending && settingsState.newModel===d && d.detected?.length) {d.review=true;render();}
}

export async function submitNewModel(d,test) {
  if(d.saving) return;
  if(!d.base_url?.trim()) return newModelStatus(d,"Enter an address.");
  if(test && !d.model?.trim() && !await suggestModels(d,true)) return;
  const model=(d.model||"").trim(), base_url=(d.base_url||"").trim(), context=Number(d.context||0);
  if(!model) return newModelStatus(d,"Enter a model.");
  if(d.context && (!Number.isSafeInteger(context)||context<1)) return newModelStatus(d,"Enter a positive whole context size.");
  const values={};
  for(const [key,[min,max]] of Object.entries(samplingLimits)){
    if(!d[key]) {if(Object.hasOwn(d,key))values[key]=null; continue;}
    const value=Number(d[key]);
    if(!Number.isFinite(value)||value<min||value>max||(key==="top_p"&&value===0)||(key==="top_k"&&!Number.isInteger(value))) return newModelStatus(d,"Check "+key.replaceAll("_"," ")+".");
    values[key]=value;
  }
  const version=++d.test;
  if(!test) d.saving=true;
  try {
    if(d.pending) await Promise.race([d.pending,new Promise(resolve=>setTimeout(resolve,1200))]);
    if(version!==d.test || settingsState.newModel!==d) return;
    const defaults=Object.hasOwn(d.defaults||{},model)?d.defaults[model]:null;
    let published=defaults?.sampling;
    if(d.samplingLookup && defaults) published=await selectedSampling(d.source||d.id,base_url,d.api_key,model);
    if(version!==d.test || settingsState.newModel!==d) return;
    const sampling=mergeSampling(published,values);
    for (const [key,[min,max]] of Object.entries(samplingLimits)) {
      const plainKey="plain_"+key;
      if (!Object.hasOwn(d,plainKey)) continue;
      const value=d[plainKey]===""?null:Number(d[plainKey]);
      if (value!==null && (!Number.isFinite(value)||value<min||value>max||key==="top_p"&&value===0||key==="top_k"&&!Number.isInteger(value))) return newModelStatus(d,"Check plain "+key.replaceAll("_"," ")+".");
      sampling.nonthinking ||= {};
      sampling.nonthinking[key]=value;
      if(sampling.nonthinking.from) delete sampling.nonthinking.from[key];
    }
    const id=d.id, label=d.label?.trim()||model;
    const data={base_url,model,api_key:d.api_key||undefined,sampling,
      protocol:d.protocol || "chat-completions",max_concurrent:Number(d.max_concurrent||0),request_timeout_s:Number(d.request_timeout_s||900),
      reasoning:{enabled:d.thinking!=="false",preserve:d.preserve!=="false",max_tokens:Number(d.max_tokens||0)},
      reads_images:d.reads_images===undefined ? !!defaults?.reads_images : d.reads_images==="true",
      attachment_handling:d.attachment_handling || "auto",system_prompt_override:d.system_prompt_override||"",
      extract_url:d.extract_url||"",start_command:d.start_command||"",stop_command:d.stop_command||"",
      stop_when_idle_minutes:Number(d.stop_when_idle_minutes||0),probe_mode:d.probe_mode||"full"};
    const path="/api/connections/"+encodeURIComponent(d.source||id);
    if(test) {
      newModelStatus(d,"Testing…");
      const result=await api(path+"/probe",{...data,setup:true});
      if(version===d.test){d.error=result.status==="passed"?"":result.message;newModelStatus(d,result.message)}
      return;
    }
    const size=context||defaults?.context?.n_ctx||0;
    const config=await api("/api/config",{connections:[{id,label,...data,credential:d.credential||undefined,context:{n_ctx:size,compact_at_pct:Number(d.compact_at_pct||0),compact_when_done_pct:d.compact_when_done_pct==null?undefined:Number(d.compact_when_done_pct),answer_ceiling_seconds:Number(d.answer_ceiling_seconds||0),accounting:d.accounting||"auto"}}]});
    d.saved=true;
    reduce({type:"config.changed",data:{config}});
    if(settingsState.newModel===d){
      settingsState.newModel=null;
      if(d.error) errors.set("connections."+id,d.error);
      writeSettingsAddress();
      render();
    }
    if(d.agent) await api("/api/agents/"+encodeURIComponent(d.agent)+"/connection",{action:"set",role:"b",connection_id:id});
  } catch(error){
    if(d.saved){errors.set("connections."+id,error.message);render()}
    else if(!test || version===d.test) newModelStatus(d,error.message);
  } finally {if(!test) d.saving=false}
}
