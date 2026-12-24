// split from chat.js (item 3bh): a pure move
import { api, store } from "./bus.js";
import { renderMarkdown } from "./markdown.js";
import { changedFiles, partialComparison, renderFileChanges } from "./file-changes.js";
import { createSourceCards } from "./chat-citations.js";
import { createResponseActions, spokenAnswer } from "./response-actions.js";
import { openFeedback } from "./feedback.js";
import { answerDownloads } from "./answer-downloads.js";
import { createVisualization } from "./visualization.js";
import { formatDuration, formatEndedRunTime } from "./duration.js";
import { filesFromResponse } from "./deliverables.js";
import { agentAuthor, chatName, isRunning } from "./chat-lifecycle.js";
import { activeRunMS, runTimeHover } from "./run-summary.js";
import { toolTooltip } from "./step-tooltip.js";
import { commandRowLabel, commandRowLive, commandRowTime, itemFailed, newestRows, workRows } from "./chat-response-groups.js";
import { classifyResponseBlocks, concreteToolLabel, finishedWorkSentence, lastActivityLabel, responseBlocks, responseStepOutcome, responseSummary, shortToolTarget } from "./chat-response-groups.js";
import { firstResponseElapsed, formatClock, liveActivityLook, liveActivityText, runningHelpers, showsStreamCaret, settledTokens, streamingAnswerText } from "./chat-activity.js";
import { createAgentRobot, syncHelperRobots, updateAgentRobot } from "./agent-robot.js";
import { responseTranscriptRecord, setTranscriptCopyRecord } from "./transcript-copy.js";
import { entryRole, reconcileChildren, viewKeyFor } from "./chat-transcript.js";
import { entryViews, expanded, format, formatArgumentBytes, holdReadingPosition, jumpButton, log, narrowWorkHead, partialNoteFor, render, scrollTranscript } from "./chat.js";
import { createWorkDisclosure, noticeDisclosure, renderFileChip, runningToolTime, setAttribute, setProperty, setText, thinking, toggleClass, toolTick, updateWorkDisclosure } from "./chat-work.js";
import { renderComposer } from "./chat-composer.js";
import { noticeContent } from "./chat-notices.js";
import { chatState } from "./chat-state.js";

export function renderResponse(session, entry) {
  const viewKey = viewKeyFor(entry);
  let view = entryViews.get(viewKey);
  if (!view) {
    const row = document.createElement("section");
    row.className = "chat-entry chat-agent chat-response";
    row.tabIndex = 0;
    const content = document.createElement("div");
    content.className = "chat-content chat-response-content";
    const rows = document.createElement("div");
    rows.className = "chat-response-rows";
    content.append(rows);
		row.append(content);
		view = { row, content, rows, blocks: new Map() };
    entryViews.set(viewKey, view);
  }
  chatState.usedEntryViews.add(viewKey);
	const role = entryRole(entry);
	const author = role === "c" || role === "d" ? `agent_${role}` : agentAuthor(session, role);
	setAttribute(view.row, "data-entry-key", entry.key);
	setAttribute(view.row, "aria-label", author);
	if (author !== "agent_b") {
		if (!view.label) { view.label = document.createElement("span"); view.label.className = "chat-notice-author chat-response-author"; }
		setText(view.label, author); reconcileChildren(view.content, [view.label, view.rows]);
	} else reconcileChildren(view.content, [view.rows]);
  const active = !entry.continued && isRunning(session) && !!entry.run_id && entry.run_id === session.run.run_id;
  const workItems = entry.items.map(item => item?.event?.type === "files.delivered" ? { type: "work-boundary" } : item);
  const blocks = responseBlocks(workItems, { keepWorkBoundaries: true });
  const stream = session?.activity?.stream;
  if (active && !stream?.done && stream?.tool_calls?.length) {
    const turnKey = `turn:${stream.key}`;
    const owner = blocks.find(block => block.prose?.key === turnKey || block.steps.some(item => item.key === turnKey || item.key === `thought:${turnKey}`));
    if (owner) {
      const entered = new Set(entry.items.filter(item => item.type === "tool").map(item => item.callID));
      for (const call of stream.tool_calls) {
        const callID = call.call_id || owner.prose?.toolCallIDs?.[call.index];
        if (callID && entered.has(callID)) continue;
        owner.steps.push({ ...call, type: "streaming-tool", key: `streaming-tool:${stream.key}:${call.index}` });
      }
    }
  }
  const classified = classifyResponseBlocks(blocks);
  const lastWorkIndex = classified.reduce((last, block, index) => block.prose || block.steps.length ? index : last, -1);
  const alarm = classified.some((block, index) => responseStepOutcome(block.steps, { movedPast: index < lastWorkIndex }).alarm);
  toggleClass(view.row, "alarm", alarm);
  const usedBlocks = new Set(classified.map((block) => block.key));
  const nodes = [];
  const changedFiles = new Set(classified.flatMap(block => block.steps.flatMap(changedWorkFiles)).filter(Boolean));
  const last = entry.items.at(-1);
  if (!active && (view.deliveryLast !== last || view.deliveryCount !== entry.items.length || view.deliveryEvent !== entry.run?.delivery)) {
    view.deliveryLast = last;
    view.deliveryCount = entry.items.length;
    view.deliveryEvent = entry.run?.delivery;
    view.delivered = filesFromResponse(entry.items, view.deliveryEvent);
  }
  const orderedDelivery = entry.items.some(item => item?.type === "tool" && item.result?.visualization);
  const remainingFiles = new Set(view.delivered || []);
  view.visualizations ||= new Map();
  const visibleVisuals = new Set();
  let finalBlock;
  for (const block of classified) {
    if (block.prose) {
      if (block.lastTurn && !block.interstitial && !active) finalBlock = block;
      else nodes.push(renderResponseBlock(view, block, false, session.id, entry.sources));
    }
    for (const item of block.steps) {
      if (item?.type !== "tool") continue;
      if (item.name === "agent_skill" && item.result?.ok && item.result.agent_skill_text) {
        view.skillChanges ||= new Map();
        let row = view.skillChanges.get(item.key);
        if (!row) {
          row = document.createElement("div");
          row.className = "chat-plain-notice chat-agent-skill";
          row.textContent = item.result.agent_skill_text;
          const name = item.result.agent_skill_name;
          if (name) {
            const open = document.createElement("button");
            open.type = "button";
            open.textContent = "Open";
            open.onclick = async () => {
              try { await api("/api/open-file", { session_id: session.id, scope: "agent_skill", path: name }); }
              catch (error) { chatState.localNotice = error.message; chatState.localAlarm = true; renderComposer(session); }
            };
            row.append(open);
          }
          view.skillChanges.set(item.key, row);
        }
        nodes.push(row);
      }
      const data = item.result?.visualization;
      if (item.name === "visualization" && data) {
        const key = item.callID || item.key;
        visibleVisuals.add(key);
        let card = view.visualizations.get(key);
        if (card?.data !== data) {
          card = { data, node: createVisualization(document, data, log, () => {
            chatState.readingDetail = true;
            chatState.follow = false;
          }, { sessionID: session.id, entryKey: item.key }) };
          view.visualizations.set(key, card);
        }
        if (!active && !card.downloads) {
          card.downloads = answerDownloads(card.node,api,{ sessionID:session.id,entryKey:item.key });
          card.node.prepend(card.downloads);
          card.downloads.refresh();
        }
        nodes.push(card.node);
      }
      if (orderedDelivery && !active) {
        for (const file of remainingFiles) {
          if (file.callID !== item.callID) continue;
          nodes.push(renderFileChip(session, file, true));
          remainingFiles.delete(file);
        }
      }
    }
  }
  const workSteps = classified.flatMap(block => block.steps).filter(showsWorkStep);
  if (!active && !entry.outcome && workSteps.length === 1 && workSteps[0].type === "agent") {
    nodes.push(...renderFlatWorkRows(session, view, classified));
  } else if (active || entry.outcome || workSteps.length) {
    nodes.push(renderTurnWork(session, view, `${entry.key}:worked`, entry.run_id, classified, active, entry.outcome, changedFiles));
    if (active) chatState.activeWorkRendered = true;
  }
  const media = !active && !finalBlock && entry.items.findLast(item =>
    item.type === "tool" && item.result?.ok === true && (item.name === "image" || item.result.visualization));
  if (finalBlock) {
    const answer = renderResponseBlock(view, finalBlock, true, session.id, entry.sources);
    if (!view.finished) {
      view.finished = document.createElement("div");
      view.finished.className = "chat-finished-answer";
    }
    const cards = responseSourceCards(view, finalBlock, session.id, entry.sources);
    reconcileChildren(view.finished, [answer, cards].filter(Boolean));
    // a class, not :has(): that rule restyled the whole page on every streamed change (item 3ci)
    view.finished.classList.toggle("has-block", !!view.finished.querySelector("table,pre"));
    nodes.push(view.finished);
  }
  const rated = finalBlock?.prose.text ? finalBlock.prose : media;
  if (!rated && view.actions) {
    view.actions.node.dispose();
    view.actions = null;
  }
  if (!active && remainingFiles.size) {
    nodes.push(renderDeliveredFiles(session, view, Array.from(remainingFiles)));
  }
  if (!active && entry.outcome) nodes.push(turnEndLine(view, entry, responseSummary(workSteps).duration, rated && responseActionsRow(session, view, rated, rated === media ? null : finalBlock, entry)));
  reconcileChildren(view.rows, nodes);
  for (const key of view.blocks.keys()) if (!usedBlocks.has(key)) view.blocks.delete(key);
  for (const key of view.visualizations.keys()) if (!visibleVisuals.has(key)) view.visualizations.delete(key);
  setTranscriptCopyRecord(view.row, responseTranscriptRecord(entry, expanded, author, active));
  return view.row;
}

// item 38f: while a call waits, the head's hover says what the model server last said; clock
// times, not counts, so it holds still between changes (item 363)
const loadWords = { loading: "loading the model", loaded: "model loaded", unloaded: "model not loaded", failed: "model failed to load", no_answer: "no answer", no_signal: "no loading status" };
function modelWaitHover(session) {
  const busy = session?.model_busy, activity = session?.activity || {};
  if (!busy?.server_kind || activity.stage !== "call_model") return "";
  const clock = (value) => new Date(value).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  return [`Server ${busy.server_kind}`, `${loadWords[busy.state] || busy.state}${busy.signal ? ` (${busy.signal.replace("_", " ")})` : ""}`,
    activity.state_started_at ? `waiting since ${clock(activity.state_started_at)}` : "", busy.heard_at ? `last heard ${clock(busy.heard_at)}` : ""].filter(Boolean).join(" · ");
}

// item 388: under each finished turn, one line: how it ended, the run's time, when, and the answer's controls
const stoppedByYou = new Set(["aborted_mid_run", "aborted_mid_tool", "aborted_mid_model", "user_stop", "cancellation_requested"]);
export const emptyReplyStops = new Set(["reply_empty", "reply_empty_reasoning_shown"]);
const stopWords = { length:"The reply was cut off. It ran out of room.", model_error:"The model returned an error.", model_unreachable:"The model isn't answering.", context_exhausted:"This chat is too long for the model, even after compacting.", tasks_stuck:"agent_b stopped making progress on its tasks.", cycle:"agent_b repeated the same step without getting anywhere.", malformed_turn:"The model's reply couldn't be read.", workspace_not_runnable:"This chat's folder can't be used.", connection_not_runnable:"This chat's model isn't set up yet.", model_stream_exhausted:"The model's reply ended before completion.", reply_empty:"The model sent an empty reply.", reply_empty_reasoning_shown:"The model sent no answer. Its thinking is shown.", wall_clock:"The run reached its time limit.", cron_timeout:"The scheduled job reached its time limit.", cron_shutdown:"The scheduled job was interrupted by closing agent_b.", skills_disabled:"Skills are switched off for this agent.", app_closed:"agent_b was closed.", app_ended:"agent_b ended the run.", done:"agent_b finished." };
export function stopLine(data) {
    const human = data.human?.happened;
    if (human && !/The run stopped because|The run did not start because|The run finished/.test(human)) return data.reason === "model_error" ? human.split("\n")[0] : human;
    const reason = data.reason || "";
    const line = reason.startsWith("aborted_") ? "You stopped it." : stopWords[reason] || "agent_b stopped before finishing.";
    return data.detail && ["model_error","workspace_not_runnable"].includes(reason) ? `${line.replace(/\.$/,"")}: ${data.reason === "model_error" ? data.detail.split("\n")[0] : data.detail}` : line;
}
export function runEndClock(ended) {
  const clock = { hour: "numeric", minute: "2-digit" };
  return ended.toDateString() === new Date().toDateString() ? ended.toLocaleTimeString([], clock) : ended.toLocaleString([], { month: "short", day: "numeric", ...clock });
}
// item 3ca: a token count as the grey line says it: 640, 8.5K, 200K, 1.2M
export function shortTokens(value) {
  const count = Math.max(0, Number(value) || 0);
  const [scaled, unit] = count >= 999_500 ? [count / 1e6, "M"] : count >= 1000 ? [count / 1000, "K"] : [count, ""];
  return (unit && scaled < 100 ? Math.round(scaled * 10) / 10 : Math.round(scaled)) + unit;
}

function turnEndLine(view, entry, stepsMS, actions) {
  const line = view.endLine ||= Object.assign(document.createElement("div"), { className: "chat-turn-end" });
  const parts = view.endParts ||= { state: document.createElement("span"), time: document.createElement("span"), at: document.createElement("time"), tokens: document.createElement("span"), dots: [0, 1, 2].map(() => Object.assign(document.createElement("span"), { className: "chat-turn-end-dot", textContent: "·" })) };
  const outcome = entry.outcome || {}, reason = outcome.reason || "done";
  const state = reason === "done" ? "" : stoppedByYou.has(reason) ? "stopped" : "ended";
  setText(parts.state, !state ? "Done" : state === "stopped" ? "Stopped by you" : stopLine({reason}));
  parts.state.className = `chat-turn-end-state ${emptyReplyStops.has(reason) ? "" : state}`.trim();
  setText(parts.time, formatEndedRunTime(outcome.time ? activeRunMS(outcome.time) : stepsMS));
  const ended = new Date(entry.endedAt || entry.items.findLast((item) => item?.responded_at)?.responded_at || "");
  const known = Number.isFinite(ended.getTime());
  if (known) {
    setText(parts.at, runEndClock(ended));
    setAttribute(parts.at, "datetime", ended.toISOString());
    setAttribute(parts.at, "title", ended.toLocaleString([], { dateStyle: "full", timeStyle: "medium" }));
  }
  // item 3ca: what the turn wrote ends the line; a server that reported no usage shows nothing
  const usage = outcome.usage, written = Number(usage?.written) || 0;
  if (written) {
    setText(parts.tokens, `${shortTokens(written)} tokens`);
    setAttribute(parts.tokens, "title", `wrote ${shortTokens(written)} · read ${shortTokens(usage.sent)}${Number(usage.cached) ? ` (${shortTokens(usage.cached)} from cache)` : ""}`);
  }
  reconcileChildren(line, [parts.state, parts.dots[0], parts.time, known && parts.dots[1], known && parts.at, written && parts.dots[2], written && parts.tokens, actions].filter(Boolean));
  return line;
}

function responseActionsRow(session, view, item, block, turn) {
  const retryable = !store.replay && !session.read_only_history && !isRunning(session) && turn.run_id &&
    turn.run_id === session.run?.last_run_id && turn.outcome?.reason === "done" && !turn.outcome.notification_suppressed;
  const previous = view.actions?.item;
  if (view.actions?.retryable !== retryable || previous?.key !== item.key || previous?.text !== item.text || previous?.responded_at !== item.responded_at) {
    view.actions?.node.dispose();
    const spoken = () => {
      const answer = view.blocks.get(block.key)?.answer;
      if (answer) return spokenAnswer(answer);
      const detached = document.createElement("div");
      renderMarkdown(detached, item.text);
      return spokenAnswer(detached);
    };
    const rate = (value, trigger) => {
      const current = store.sessions[session.id];
      if (!current || store.selection.session_id !== session.id) return;
      const entry = view.actions.item;
      let index = current.chat.indexOf(entry);
      if (index < 0) {
        index = current.chat.findIndex(candidate => candidate.key === entry.key);
        if (index < 0 || current.chat.findLastIndex(candidate => candidate.key === entry.key) !== index) return;
      }
      const target = { session_id: session.id, entry_key: entry.key, index: Number(current.history_start || 0) + index };
      openFeedback({ target, label: chatName(current) }, trigger, value);
    };
    const retry = retryable ? preview=>api("/api/message/retry",{session_id:session.id,run_id:turn.run_id,preview}) : null;
    view.actions = { item, retryable, node: createResponseActions(document, { id: item.key, retry, markdown: block ? item.text : "", spoken, rate }) };
  }
  view.actions.item = item;
  return view.actions.node;
}

function responseSourceCards(view, block, sessionID, sources) {
  const item = block.prose;
  const fingerprint = `${item.key}|${item.text}|${sources?.size || 0}`;
  if (view.sourceCards?.fingerprint !== fingerprint) {
    view.sourceCards = { fingerprint, node: createSourceCards(document, item.text, sources, item.key, sessionID) };
  }
  return view.sourceCards.node;
}

function changedWorkFiles(item) {
  if (item?.type === "tool" && ["write_file", "edit_file"].includes(item.name) && item.result?.ok === true && item.args?.path) return [item.args.path];
  return item?.name === "delegate" ? item.result?.delegate?.applied || [] : [];
}

function renderDeliveredFiles(session, view, files) {
  if (!view.delivery) {
    const root = document.createElement("div"), overflow = document.createElement("details"), summary = document.createElement("summary");
    root.className = "chat-delivered-files";
    overflow.append(summary);
    view.delivery = { root, overflow, summary };
  }
  const { root, overflow, summary } = view.delivery;
  const cards = files.map(file => renderFileChip(session, file, true));
  const visible = cards.slice(0, 3);
  if (cards.length > 3) {
    setText(summary, `and ${cards.length - 3} more files`);
    reconcileChildren(overflow, [summary, ...cards.slice(3)]);
    visible.push(overflow);
  }
  reconcileChildren(root, visible);
  return root;
}

function renderTurnWork(session, view, key, runID, blocks, active, outcome, files) {
  let work = view.work;
  if (!work) {
    const root = document.createElement("div");
    root.className = "chat-work-fold";
    const head = document.createElement("div");
    head.className = "chat-work-summary";
    const summaryToggle = document.createElement("button"); summaryToggle.type = "button"; summaryToggle.className = "chat-work-summary-toggle";
    const summaryText = document.createElement("span");
    summaryText.className = "chat-work-status";
    const liveTotals = document.createElement("span");
    liveTotals.className = "chat-work-live-totals";
    summaryToggle.append(summaryText, liveTotals);
    const caret = document.createElement("span");
    caret.className = "disclosure-caret";
    caret.setAttribute("aria-hidden", "true");
    const fileLabel = document.createElement("span");
    fileLabel.className = "chat-work-file-count";
    head.append(summaryToggle, fileLabel);
    const rows = document.createElement("div");
    rows.className = "chat-work-rows";
    const controls = document.createElement("div"); controls.className = "chat-work-controls"; controls.append(head);
    root.append(controls, rows);
    summaryToggle.onclick = () => {
      const opening = !expanded.delete(key);
      if (opening) expanded.add(key);
      const followingWork = work.active && chatState.follow;
      if (!followingWork) holdReadingPosition(summaryToggle);
      render();
      const viewport = log.getBoundingClientRect();
      if (opening && root.getBoundingClientRect().height > log.clientHeight * (viewport.height / log.offsetHeight)) {
        holdReadingPosition(summaryToggle);
        scrollTranscript(root.getBoundingClientRect().top - viewport.top);
      } else if (opening && !followingWork) {
        const first = rows.firstElementChild?.getBoundingClientRect();
        if (first && first.bottom > viewport.bottom) {
          scrollTranscript(Math.min(first.bottom - viewport.bottom, Math.max(0, root.getBoundingClientRect().top - viewport.top)));
        }
      }
      setProperty(jumpButton, "hidden", chatState.follow);
    };
    const robot = createAgentRobot(document, { place: "chat" });
    const helpers = document.createElement("span"); helpers.className = "chat-helper-heads";
    summaryToggle.prepend(caret, robot, helpers);
    work = view.work = { root, head, summaryToggle, summaryText, liveTotals, robot, helpers, fileLabel, rows, controls, changes: new Map() };
  }
  work.runID = runID || "";
  toggleClass(work.root, "finished", !active);
  work.active = active;
  const open = expanded.has(key);
  const items = blocks.flatMap((block) => block.steps).filter(showsWorkStep);
  const summary = responseSummary(items);
  setAttribute(work.summaryToggle, "aria-expanded", String(open));
  const changed = files?.size || 0;
  const now = Date.now(), activity = session.activity || {};
  const stageElapsed = session.run?.status === "running" ? firstResponseElapsed(activity, now) : null;
  const elapsed = session.run?.status === "paused" ? activity.worked_ms :
    stageElapsed ?? (now - (activity.started_at || now) - (activity.waited_ms || 0));
  const blocker = store.sessions[session.run?.waiting_behind_session_id];
  const command = items.findLast(item => item.type === "tool" && (item.name === "shell" || item.name === "run_script" || (item.name === "process" && item.args?.action === "start")));
  const commandTarget = command ? shortToolTarget(command.name, command.args, session.workspace_dir) : "";
  const activeCommand = commandTarget && !command.result && session.run?.status === "running" && !session.pending_approval && activity.active_tool === command.name;
  const actions = summary.tools === 1 && commandTarget ? `Ran ${commandTarget}` :
    finishedWorkSentence(summary, { narrow: narrowWorkHead.matches, includeFileActions: !changed });
  const usage = outcome?.usage;
  const tokens = settledTokens(usage);
  const liveTotals = active ? ` · ${items.length} ${items.length === 1 ? "step" : "steps"} · ${formatClock(elapsed)}` : "";
  const lastAction = active && !session.pending_approval && liveActivityLook(session) === "thinking" ? lastActivityLabel(items.filter(item => item.name !== "delegate"), session.workspace_dir) : "";
  const prefix = active
    ? [activeCommand ? `Running ${commandTarget}` : liveActivityText(session, now, blocker?.role === "b" ? chatName(blocker) : "", false), lastAction].filter(Boolean).join(" · ")
    : actions ? actions[0].toUpperCase() + actions.slice(1) : "Worked";
  const tokenDetail = usage ? `${usage.sent.toLocaleString()} sent · ${usage.cached.toLocaleString()} cached · ${usage.written.toLocaleString()} written${usage.cache_unknown ? ` · cache not reported for ${usage.cache_unknown} ${usage.cache_unknown === 1 ? "call" : "calls"}` : ""}` : "";
  // item 363: while working, the head's tooltip is one line that holds still; it repeated the live
  // words and changed with every tick, so it flashed in and out under a resting pointer
  const title = active ? [activity.started_at ? `Started ${new Date(activity.started_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}` : "", modelWaitHover(session)].filter(Boolean).join("\n") : [tokenDetail, runTimeHover(outcome), finishedWorkSentence(summary)].filter(Boolean).join("\n");
  if (active) updateAgentRobot(work.robot, { state: session.run.status === "paused" ? "waiting" : "running", doing: liveActivityLook(session),skip:session.permissions==="skip",contained:session.permissions==="contained" });
  setProperty(work.robot, "hidden", !active);
  setText(work.summaryText, prefix);
  syncHelperRobots(work.helpers, active ? runningHelpers(activity) : []);
  setAttribute(work.summaryText, "title", active ? prefix : "");
  setText(work.liveTotals, active ? liveTotals : tokens);
  setAttribute(work.summaryToggle, "title", title);
  setText(work.fileLabel, changed ? ` · ${changed} file${changed === 1 ? "" : "s"} changed` : "");
  setProperty(work.fileLabel, "hidden", !changed);
  // item 36k: a change is drawn under its own step, inside the caret (renderFlatWorkRows);
  // here each turn, in order, only decides where item 36c's comparison line goes
  const visibleChanges = new Set();
  work.partialLines ||= new Map();
  for (const item of items) {
    const changes = item.result?.file_changes;
    // item 36c: a command that changed no file shows nothing under it
    if (changedFiles(changes).length === 0) continue;
    visibleChanges.add(item.key);
    if (!work.partialLines.has(item.key)) {
      const partial = partialComparison(changes);
      // a call id can repeat from turn to turn; the run tells them apart
      work.partialLines.set(item.key, partialNoteFor(session.id)(`${work.runID || ""}\u0000${item.key}`, partial) ? partial.line : "");
    }
  }
  for (const key of work.changes.keys()) if (!visibleChanges.has(key)) work.changes.delete(key);
  for (const key of work.partialLines.keys()) if (!visibleChanges.has(key)) work.partialLines.delete(key);
  reconcileChildren(work.rows, open ? renderFlatWorkRows(session, view, blocks, active) : []);
  return work.root;
}

function showsWorkStep(item) {
  return item?.type !== "work-boundary" && (item?.type !== "agent" || item.reasoning || item.reasoningTokens);
}

// item 36k: a step's file changes, drawn once and kept, directly under the step's row
function stepFileChanges(work, item) {
  const changes = item?.result?.file_changes;
  if (!work || changedFiles(changes).length === 0) return null;
  let node = work.changes.get(item.key);
  if (!node) {
    const command = item.name === "shell" || item.name === "run_script";
    node = renderFileChanges(document, changes, command, anchor => {
      holdReadingPosition(anchor);
      requestAnimationFrame(() => render());
    }, work.partialLines?.get(item.key) || "");
    work.changes.set(item.key, node);
  }
  return node;
}

// Item 36q: the rows of an opened step list. A thought rides on the call after it, one background
// command is one row, repeats merge, and a long list shows its newest rows with the rest one click
// up. Every thought, call and time is reachable by opening its row.
function renderFlatWorkRows(session, view, blocks, active = false) {
  const contexts = [], entries = [];
  for (const block of blocks) {
    const context = { blockView: ensureResponseBlockView(view, block.key), work: view.work, usedItems: new Set(), usedGroups: new Set() };
    contexts.push(context);
    for (const row of workRows(block.steps)) {
      if (row.kind === "step" && !showsWorkStep(row.item)) continue;
      entries.push({ context, row });
    }
  }
  let { earlier, rows } = newestRows(entries, !!view.earlierOpen);
  let newer = 0;
  // Keep both edges of the visible range in place while someone reads a row.
  if (view.firstShown && (!chatState.follow || chatState.readingDetail)) {
    const first = view.earlierOpen ? 0 : entries.findIndex(({ row }) => row.key === view.firstShown);
    const last = view.showNewer ? entries.length - 1 : entries.findIndex(({ row }) => row.key === view.lastShown);
    if (first >= 0 && last >= first) {
      earlier = first;
      rows = entries.slice(first, last + 1);
      newer = entries.length - last - 1;
    }
  }
  view.showNewer = false;
  view.firstShown = rows[0]?.row.key || "";
  view.lastShown = rows.at(-1)?.row.key || "";
  const nodes = earlier ? [earlierStepsRow(view, earlier)] : [];
  for (const { context, row } of rows) nodes.push(...renderWorkRow(session, context, row, active));
  if (newer) {
    if (!view.newerRow) {
      const row = view.newerRow = document.createElement("button");
      row.type = "button";
      row.className = "chat-work-row chat-work-earlier";
      row.onclick = () => { view.showNewer = true; if (row.previousElementSibling) holdReadingPosition(row.previousElementSibling); render(); };
    }
    view.newerRow.textContent = `${newer.toLocaleString()} newer step${newer === 1 ? "" : "s"}`;
    nodes.push(view.newerRow);
  }
  for (const { blockView, usedItems, usedGroups } of contexts) {
    for (const itemKey of blockView.items.keys()) if (!usedItems.has(itemKey)) blockView.items.delete(itemKey);
    for (const groupKey of blockView.repeats.keys()) if (!usedGroups.has(groupKey)) blockView.repeats.delete(groupKey);
  }
  return nodes;
}

// (d) "N earlier steps": opens the rest in place and holds his place while it does
function earlierStepsRow(view, count) {
  if (!view.earlierRow) {
    const row = view.earlierRow = document.createElement("button");
    row.type = "button";
    row.className = "chat-work-row chat-work-earlier";
    row.innerHTML = '<span class="disclosure-caret" aria-hidden="true">▸</span><span class="chat-work-phrase"></span>';
    row.onclick = () => {
      view.earlierOpen = true;
      const anchor = row.nextElementSibling;
      if (anchor) holdReadingPosition(anchor);
      render();
    };
  }
  setText(view.earlierRow.children[1], `${count.toLocaleString()} earlier step${count === 1 ? "" : "s"}`);
  return view.earlierRow;
}

function renderWorkRow(session, context, row, active) {
  const { blockView, work, usedItems, usedGroups } = context;
  const renderUnit = (unit, index) => {
    const item = unit.item, itemKey = item?.key || `invalid:${index}`;
    usedItems.add(itemKey);
    let node;
    try {
      node = renderResponseItem(session, blockView, item, itemKey, unit.thought, stepFileChanges(work, item));
    } catch (error) {
      node = renderFailure(item, error, index, true);
    }
    return [node];
  };
  if (row.kind === "step") return renderUnit(row, 0);
  usedGroups.add(row.key);
  return [renderGroupedWork(blockView, row, renderUnit, active, session)];
}

// (b) one command, one row · (c) repeats merged: the row's whole time and its thoughts' time;
// opened, each call with its own time and its own thought
function renderGroupedWork(blockView, row, renderUnit, active, session) {
  const units = row.units, first = units[0].item;
  let group = blockView.repeats.get(row.key);
  if (!group) {
    group = createWorkDisclosure();
    group.root.classList.add("chat-work-repeat");
    if (row.kind === "command") group.root.classList.add("chat-work-command");
    // A completed single step can become a group while its details are open.
    group.root.open = units.some(unit => expanded.has(unit.item.key));
    // its summary is a .chat-work-row: the transcript's click handler holds or resumes for it
    group.root.ontoggle = () => render();
    blockView.repeats.set(row.key, group);
  }
  const thoughtMS = row.kind === "command" ? Number(units[0].thought?.thinkingMS || 0) : units.reduce((total, unit) => total + Number(unit.thought?.thinkingMS || 0), 0);
  const elapsed = row.kind === "command" ? commandRowTime(units) : units.reduce((total, unit) => total + Number(unit.item.result?.ms || 0) + Number(unit.item.argumentMS || 0), 0);
  const live = row.kind === "command" && active && commandRowLive(units);
  const label = row.kind === "command" ? commandRowLabel(units, session.workspace_dir, live) : `${concreteToolLabel(first, session.workspace_dir)} ${units.length} times`;
  const thought = row.kind === "command" ? !!units[0].thought : units.some(unit => unit.thought);
  const liveTime = active ? runningToolTime(session, units.at(-1).item) : null;
  updateWorkDisclosure(group, label, formatDuration(elapsed + (liveTime || 0)) + (thought ? ` · thought ${thoughtMS ? formatDuration(thoughtMS) : "a moment"}` : ""), itemFailed(units.at(-1).item), toolTooltip(first));
  reconcileChildren(group.detail, group.root.open ? units.flatMap(renderUnit) : []);
  return group.root;
}

function renderResponseBlock(view, block, final, sessionID, sources) {
  const blockView = ensureResponseBlockView(view, block.key);
  setAttribute(blockView.root, "class", `chat-response-block${final ? " chat-response-final" : ""}`);
  const prose = block.prose ? renderResponseProse(blockView, block.prose, sessionID, sources) : null;
  reconcileChildren(blockView.root, prose ? [prose] : []);
  return blockView.root;
}

function ensureResponseBlockView(view, key) {
  let blockView = view.blocks.get(key);
  if (blockView) return blockView;
  const root = document.createElement("div");
  root.className = "chat-response-block";
  blockView = { root, items: new Map(), repeats: new Map(), prose: null, proseText: "", proseCaret: null, fold: null, head: null, rows: null, narration: null };
  root.addEventListener("pointerdown", () => { if (blockView.head?.getAttribute("aria-expanded") === "true") expanded.add(key); }, true);
  view.blocks.set(key, blockView);
  return blockView;
}

function renderResponseProse(view, item, sessionID, sources) {
  if (!view.prose) {
    view.prose = document.createElement("div");
    view.prose.className = "chat-response-prose";
    view.answer = document.createElement("div");
    view.answer.className = "chat-response-answer";
  }
  setAttribute(view.prose, "data-entry-key", item.key);
  const oldSources = view.sources;
  const sourcesChanged = sources?.size !== oldSources?.size || sources?.size > 0 && [...sources].some(([key, value]) => {
    const previous = oldSources?.get(key);
    return !previous || previous.url !== value.url || previous.path !== value.path;
  });
  const proseText = streamingAnswerText(item);
  if (view.proseText !== proseText || sourcesChanged) {
    renderMarkdown(view.answer, proseText, { sessionID, sources, sourceKey: item.key });
  }
  view.proseText = proseText;
  view.sources = sources;
  const nodes = [view.answer];
  if (showsStreamCaret(item)) {
    if (!view.proseCaret) {
      view.proseCaret = document.createElement("span");
      view.proseCaret.className = "stream-caret";
    }
    nodes.push(view.proseCaret);
  }
  reconcileChildren(view.prose, nodes);
  return view.prose;
}

function renderResponseItem(session, view, item, key, thought = null, change = null) {
  if (!item || typeof item !== "object") throw new Error("entry is missing or is not an object");
  if (!item.key) throw new Error("entry key is missing");
	if (item.type === "tool" && item.name === "todo" && item.result?.ok === true &&
		item.args?.action !== "read" && Array.isArray(item.args?.items)) {
		let todo = view.items.get(key);
		if (!todo) { todo = createWorkDisclosure(); todo.root.classList.add("chat-todo"); view.items.set(key, todo); }
		const tasks = item.args?.items || [];
		const taskLines = tasks.map((task) => `${task.status || "pending"} · ${task.text || ""}`).join("\n");
		updateWorkDisclosure(todo, `Listed ${tasks.length} ${tasks.length === 1 ? "task" : "tasks"}`, formatDuration(item.result?.ms), false, taskLines);
		setText(todo.detail, taskLines);
		return todo.root;
	}
  let itemView = view.items.get(key);
  if (item.type === "notice") {
    const fingerprint = JSON.stringify(item);
    if (!itemView || itemView.fingerprint !== fingerprint) {
      const notice = noticeContent(session, item, false);
      const step = noticeDisclosure(notice, item);
      if (step.tagName === "DETAILS" && itemView?.step.open) step.open = true;
      step.classList.add("chat-response-notice");
      step.dataset.entryKey = item.key;
      itemView = { step, fingerprint };
      view.items.set(key, itemView);
    }
    return itemView.step;
  }
    if (!itemView) {
      const step = document.createElement("div");
      step.className = `chat-response-step ${item.type === "tool" || item.type === "streaming-tool" ? "chat-response-tool" : ""}`;
      itemView = { step, answer: null, caret: null, answerText: "" };
      view.items.set(key, itemView);
    }
    setAttribute(itemView.step, "data-entry-key", item.key);
    const stepNodes = [];
    if (item.type === "agent") {
      const tokens = item.reasoningTokens || Math.ceil(Array.from(item.reasoning || "").length / 3.6);
      if (tokens > 0 || !item.done) stepNodes.push(thinking(item, tokens));
      const answerText = streamingAnswerText(item);
      if (answerText) {
        if (!itemView.answer) {
          itemView.answer = document.createElement("div");
          itemView.answer.className = "chat-response-answer";
        }
        if (itemView.answerText !== answerText) renderMarkdown(itemView.answer, answerText);
        itemView.answerText = answerText;
        stepNodes.push(itemView.answer);
      }
      if (showsStreamCaret(item)) {
        if (!itemView.caret) {
          itemView.caret = document.createElement("span");
          itemView.caret.className = "stream-caret";
        }
        stepNodes.push(itemView.caret);
      }
    } else if (item.type === "streaming-tool") {
      if (!itemView.tick) {
        itemView.tick = createWorkDisclosure();
        itemView.tick.root.classList.add("chat-streaming-tool");
      }
      const elapsed = Math.max(0, Number(item.last_chunk_at || 0) - Number(item.started_at || 0));
      updateWorkDisclosure(itemView.tick, `Writing ${item.name || "tool"} call · ${formatArgumentBytes(item.argument_bytes)}`, formatDuration(elapsed), false);
      setText(itemView.tick.detail, `~${format(item.argument_tokens)} tokens`);
      stepNodes.push(itemView.tick.root);
    } else if (item.type === "tool") {
      stepNodes.push(toolTick(session.id, item, thought, change));
    } else {
      throw new Error(`unsupported entry type ${String(item.type || "(missing)")}`);
    }
    reconcileChildren(itemView.step, stepNodes);
    return itemView.step;
}

export function renderFailure(entry, error, index, nested) {
  const row = document.createElement(nested ? "div" : "section");
  row.className = nested ? "chat-response-step chat-response-notice chat-render-failure" : "chat-entry chat-notice-row chat-render-failure";
	if (!nested) row.setAttribute("aria-label", agentAuthor(null, entryRole(entry)));
  const key = safeEntryValue(entry, "key");
  if (key) row.dataset.entryKey = key;
  const content = document.createElement("div");
  content.className = "chat-content";
  const label = entryLabel(entry, index);
  const reason = errorReason(error);
  content.textContent = `${label} could not render · ${reason}`;
  row.append(content);
  console.error("chat render failure", label, reason);
  return row;
}

export function renderHistoryFailure(error) {
  const row = document.createElement("div");
  row.className = "chat-empty chat-render-failure";
  const reason = errorReason(error);
  row.textContent = `Chat history could not render · ${reason}`;
  console.error("chat render failure", "history", reason);
  return row;
}

function entryLabel(entry, index) {
  if (!entry || typeof entry !== "object") return `entry ${index + 1}`;
  const type = safeEntryValue(entry, "type");
  const key = safeEntryValue(entry, "key");
  if (type === "tool") return `tool ${safeEntryValue(entry, "name") || safeEntryValue(entry, "callID") || key || index + 1}`;
  if (type === "notice") return `notice ${safeEntryValue(safeEntryValue(entry, "event"), "type") || key || index + 1}`;
  return `${type || "entry"} ${key || index + 1}`;
}

function errorReason(error) {
  let value = error;
  try { value = error?.message || error; } catch {}
  try { return String(value || "unknown render failure").replace(/\s+/g, " ").slice(0, 240); }
  catch { return "unknown render failure"; }
}

function safeEntryValue(entry, key) {
  try { return entry && typeof entry === "object" ? entry[key] : undefined; }
  catch { return undefined; }
}
