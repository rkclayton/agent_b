import { api } from "./bus.js";
import { openCard, requestConfirmation } from "./card.js";

const reviewPath = "/api/files/captures/review";
const dayFormat = new Intl.DateTimeFormat(undefined, { month: "long", day: "numeric", year: "numeric" });
const timeFormat = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" });

function element(tag, kind, text = "") {
  const node = document.createElement(tag);
  if (kind) node.className = kind;
  node.textContent = text;
  return node;
}

function action(label, onClick, style = "") {
  const button = element("button", style, label);
  button.type = "button";
  button.onclick = onClick;
  return button;
}

function review(body, options) {
  return api(reviewPath, body, "POST", options);
}

function statusOf(item) {
  switch (item.status) {
    case "inbox":
    case "taken_back": return "Needs you";
    case "waiting": return "Waiting to send";
    case "delivered": return [item.kind, item.destination].filter(Boolean).join(" to ");
    default: return "Reading";
  }
}

function localDay(at) {
  const d = new Date(at);
  const pad = (value) => String(value).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function fieldLabel(name) {
  if (["vin", "sku"].includes(name)) return name.toUpperCase();
  return name.replaceAll("_", " ").replace(/^./, (first) => first.toUpperCase());
}

function historyLabel(entry) {
  switch (entry.step) {
    case "received": return `Received from ${entry.who}`;
    case "kind_chosen": return `${entry.kind} chosen by ${entry.who}`;
    case "moved": return `${entry.who} moved it from ${entry.from} to ${entry.to}`;
    case "corrected": return `${entry.who} changed ${fieldLabel(entry.field || "field")} from ${entry.before || "empty"} to ${entry.after || "empty"}`;
    case "taken_back": return `${entry.who} took it back`;
    case "put_back": return `${entry.who} put it back in ${entry.destination}`;
    case "delivered": return `Sent to ${entry.destination}${entry.api_receipt?.destination_id ? ` · ${entry.api_receipt.destination_id}` : ""}`;
    case "inbox":
    case "waiting":
    case "change_refused": return entry.checks_failed?.[0]?.detail || "Kept for review";
    case "photo_dropped": return "Original expired";
    default: return "";
  }
}

export function createCaptureReview(trigger) {
  const badge = element("span", "capture-review-badge");
  badge.hidden = true;
  trigger.append(badge);
  let card, pane, kinds = [], rows = [], selected = "", detail, cursor = "", previous = false;
  let listAbort, searchTimer, badgeTimer, selectionToken = 0, busy = false, batch = [];
  let edits = new Map();
  const thumbnails = new Map();
  const observer = new window.IntersectionObserver((changes) => {
    for (const entry of changes) {
      if (!entry.isIntersecting) continue;
      observer.unobserve(entry.target);
      void showPhoto(entry.target.querySelector("img"), entry.target.dataset.capture, true);
    }
  });

  function setBadge(count) {
    badge.hidden = count === 0;
    badge.textContent = count ? String(count) : "";
    trigger.setAttribute("aria-label", count ? `Captures, ${count} ${count === 1 ? "needs" : "need"} review` : "Captures");
    if (pane) {
      pane.needs.hidden = count === 0;
      pane.needs.textContent = count === 1 ? "1 needs you" : `${count} need you`;
    }
  }

  async function refreshBadge() {
    try {
      const info = await review({ action: "capabilities" });
      kinds = info.kinds || [];
      trigger.hidden = !info.kinds_on;
      if (typeof info.needs_review === "number") setBadge(info.needs_review);
    } catch (error) {
      if (pane) pane.notice.textContent = error.message;
    }
  }

  async function showPhoto(host, id, small) {
    if (small && thumbnails.has(id)) {
      host.src = thumbnails.get(id);
      host.hidden = false;
      return;
    }
    try {
      const { image } = await review({ action: "photo", id, small });
      if (!host.isConnected || !image?.startsWith("data:image/jpeg;base64,")) return;
      host.src = image;
      host.hidden = false;
      if (small) {
        if (thumbnails.size >= 50) thumbnails.delete(thumbnails.keys().next().value);
        thumbnails.set(id, image);
      }
    } catch {
      if (host.isConnected && !small) host.parentElement.replaceChildren(element("span", "", "Picture unavailable"));
    }
  }

  function open() {
    if (card?.open) { pane.search.focus(); return; }
    const search = element("input", "capture-review-search");
    search.type = "search";
    search.placeholder = "Search";
    search.setAttribute("aria-label", "Search captures");
    const filter = element("select");
    filter.setAttribute("aria-label", "Filter by kind");
    const options = [["", "All"], ["inbox", "Needs you"], ["waiting", "Waiting to send"], ...kinds.map(({ name }) => [name, name])];
    for (const [value, label] of options) {
      const option = element("option", "", label);
      option.value = value;
      filter.append(option);
    }
    const needs = action("", () => { filter.value = "inbox"; void loadPage(); }, "capture-review-needs");
    needs.hidden = true;
    const toolbar = element("header", "capture-review-toolbar");
    toolbar.append(needs, search, filter);
    const list = element("section", "capture-review-list");
    list.setAttribute("aria-label", "Recent captures");
    const body = element("section", "capture-review-detail");
    body.setAttribute("aria-label", "Capture details");
    const columns = element("div", "capture-review-columns");
    columns.append(list, body);
    const notice = element("output", "capture-review-notice");
    notice.setAttribute("role", "status");
    pane = { search, filter, needs, list, body, notice };
    card = openCard(document, { who: "Captures", label: "Captures", className: "capture-review-card", trigger, content: [toolbar, columns, notice], onClose: close });
    search.addEventListener("input", () => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(() => void loadPage(), 180);
    });
    filter.addEventListener("change", () => void loadPage());
    search.focus();
    void loadPage();
  }

  function close() {
    listAbort?.abort();
    clearTimeout(searchTimer);
    observer.disconnect();
    selectionToken++;
    pane = null;
    rows = [];
    selected = "";
    detail = null;
    edits.clear();
  }

  function requestFilter(before) {
    const value = pane.filter.value;
    return { search: pane.search.value, status: ["waiting", "inbox"].includes(value) ? value : "", kind: !["waiting", "inbox"].includes(value) ? value : "", before };
  }

  async function loadPage(before = "", keepSelection = true) {
    if (!pane) return;
    listAbort?.abort();
    const request = new AbortController();
    listAbort = request;
    const { list } = pane;
    list.setAttribute("aria-busy", "true");
    if (!rows.length) list.replaceChildren(element("p", "capture-review-empty", "Reading captures…"));
    try {
      const data = await review({ action: "list", filter: requestFilter(before) }, { signal: request.signal });
      if (!pane || request.signal.aborted) return;
      const present = new Set((data.items || []).map((item) => item.id));
      rows = data.items || [];
      cursor = data.before || "";
      previous = !!before;
      setBadge(data.needs_review || 0);
      renderRows();
      if (!keepSelection || !present.has(selected)) void loadDetail(rows[0]?.id || "");
    } catch (error) {
      if (pane && !request.signal.aborted) pane.notice.textContent = error.message;
    } finally {
      if (listAbort === request) list.removeAttribute("aria-busy");
    }
  }

  function renderRows() {
    if (!pane) return;
    const { list } = pane;
    observer.disconnect();
    const scroll = list.scrollTop;
    const fragment = document.createDocumentFragment();
    if (batch.length) fragment.append(action(`Put back ${batch.length}`, () => void changeBatch("put_back_batch", batch), "capture-review-batch"));
    if (!rows.length) fragment.append(element("p", "capture-review-empty", "Nothing matches."));
    const groups = new Map();
    for (const row of rows) {
      const day = localDay(row.at);
      if (!groups.has(day)) groups.set(day, []);
      groups.get(day).push(row);
    }
    for (const [day, items] of groups) {
      const heading = element("div", "capture-review-day");
      heading.append(element("span", "", dayFormat.format(new Date(items[0].at))));
      const eligible = items.filter((item) => item.can_take_back);
      if (eligible.length) heading.append(action(`Undo ${eligible.length}`, () => void changeBatch("take_back_batch", eligible), "capture-review-undo-day"));
      fragment.append(heading);
      for (const item of items) {
        const row = action("", () => void loadDetail(item.id), "capture-review-row");
        row.dataset.capture = item.id;
        row.setAttribute("aria-pressed", String(item.id === selected));
        row.setAttribute("aria-label", `${item.name}, ${statusOf(item)}`);
        const preview = element("span", "capture-review-thumbnail");
        const image = element("img");
        image.alt = "";
        image.hidden = true;
        preview.append(image);
        const labels = element("span", "capture-review-labels");
        labels.append(element("strong", "", item.name), element("span", `capture-review-state ${item.status === "inbox" ? "needs" : ""}`, statusOf(item)));
        row.append(preview, labels, element("time", "", timeFormat.format(new Date(item.at))));
        fragment.append(row);
        preview.dataset.capture = item.id;
        observer.observe(preview);
      }
    }
    if (previous) fragment.append(action("Newest", () => void loadPage("", false), "capture-review-page"));
    if (cursor) fragment.append(action("Older captures", () => void loadPage(cursor, false), "capture-review-page"));
    const focused = document.activeElement?.dataset.capture;
    list.replaceChildren(fragment);
    list.scrollTop = scroll;
    if (focused) [...list.querySelectorAll("button[data-capture]")].find((node) => node.dataset.capture === focused)?.focus({ preventScroll: true });
  }

  async function loadDetail(id, preserveEdits = false) {
    if (!pane) return;
    const token = ++selectionToken;
    if (!preserveEdits) edits.clear();
    selected = id;
    for (const row of pane.list.querySelectorAll("button[data-capture]")) row.setAttribute("aria-pressed", String(row.dataset.capture === id));
    if (!id) {
      detail = null;
      pane.body.replaceChildren(element("p", "capture-review-empty", "Pick a capture."));
      return;
    }
    pane.body.setAttribute("aria-busy", "true");
    try {
      const data = await review({ action: "get", id });
      if (!pane || token !== selectionToken) return;
      detail = data;
      renderDetail();
    } catch (error) {
      if (pane && token === selectionToken) pane.body.replaceChildren(element("p", "capture-review-empty", error.message));
    } finally {
      if (pane && token === selectionToken) pane.body.removeAttribute("aria-busy");
    }
  }

  function renderDetail() {
    const item = detail.capture;
    const picture = element("figure", "capture-review-picture");
    const image = element("img");
    image.alt = item.name;
    picture.append(image);
    const header = element("header");
    header.append(element("h2", "", item.name));
    const reason = item.why || item.reasons?.[0]?.detail || (item.status === "delivered" ? `Sent to ${item.destination}` : statusOf(item));
    header.append(element("p", `capture-review-reason ${item.status === "inbox" ? "needs" : ""}`, reason));
    const children = [picture, header];
    if (item.can_move && kinds.length) children.push(kindChoices(item));
    const controls = element("div", "capture-review-actions");
    const save = action("Save", () => void saveFields(item), "capture-review-go");
    save.disabled = !edits.size;
    if (detail.schema?.length) children.push(fieldInputs(item, save));
    if (item.can_send) controls.append(action(`Send to ${item.destination}`, () => void change(item, "send"), "capture-review-go"));
    if (item.can_correct) controls.append(save);
    if (item.can_take_back) controls.append(action("Undo", () => void change(item, "take_back")));
    if (item.can_put_back) controls.append(action(`Put back in ${item.destination}`, () => void change(item, "put_back"), "capture-review-go"));
    if (item.status === "inbox") controls.append(action("Delete", async (event) => {
      if (await requestConfirmation("Delete this photo permanently?", { confirmLabel: "Delete", danger: true, anchor: event.currentTarget })) {
        await change(item, "remove");
      }
    }, "capture-review-delete"));
    if (controls.childElementCount) children.push(controls);
    const history = element("ol", "capture-review-history");
    history.setAttribute("aria-label", "History");
    for (const entry of detail.history || []) {
      const label = historyLabel(entry);
      if (!label) continue;
      const row = element("li");
      row.append(element("time", "", timeFormat.format(new Date(entry.at))), element("span", "", label));
      history.append(row);
    }
    if (history.childElementCount) children.push(history);
    pane.body.replaceChildren(...children);
    void showPhoto(image, item.id, false);
  }

  function kindChoices(item) {
    const group = element("div", "capture-review-kinds");
    group.setAttribute("role", "group");
    group.setAttribute("aria-label", "Capture kind");
    if (kinds.length > 6) {
      const select = element("select");
      select.setAttribute("aria-label", "Capture kind");
      const placeholder = element("option", "", "Choose a kind");
      placeholder.value = "";
      select.append(placeholder);
      for (const { name } of kinds) {
        const option = element("option", "", name);
        option.value = name;
        select.append(option);
      }
      select.value = item.kind || "";
      select.onchange = () => { if (select.value) void change(item, "move", { kind: select.value }); };
      group.append(select);
    } else {
      for (const { name } of kinds) {
        const choice = action(name, () => { if (name !== item.kind) void change(item, "move", { kind: name }); });
        choice.setAttribute("aria-pressed", String(name === item.kind));
        group.append(choice);
      }
    }
    return group;
  }

  function fieldInputs(item, save) {
    const grid = element("div", "capture-review-fields");
    for (const field of detail.schema) {
      const id = `capture-field-${field.name}`;
      const label = element("label", "", fieldLabel(field.name));
      label.htmlFor = id;
      if (field.repeated) {
        const values = (detail.fields?.rows?.[field.name] || []).map((row) => Object.values(row).join(" · ")).join("\n");
        const text = element("div", "capture-review-repeated", values);
        text.id = id;
        grid.append(label, text);
        continue;
      }
      const input = element("input");
      input.id = id;
      const initial = detail.fields?.values?.[field.name] ?? "";
      input.value = edits.get(field.name) ?? initial;
      input.readOnly = !item.can_correct;
      if (!initial) input.placeholder = "Not found";
      if (item.reasons?.some((reason) => reason.detail.includes(field.name))) input.setAttribute("aria-invalid", "true");
      input.oninput = () => {
        if (input.value === initial) edits.delete(field.name);
        else edits.set(field.name, input.value);
        save.disabled = !edits.size;
      };
      grid.append(label, input);
    }
    return grid;
  }

  async function run(operation, after) {
    if (!pane || busy) return;
    busy = true;
    pane.notice.textContent = "";
    pane.body.inert = true;
    try {
      const result = await operation();
      if (pane) await after(result);
    } catch (error) {
      if (pane) pane.notice.textContent = error.message;
    } finally {
      busy = false;
      if (pane) {
        pane.body.inert = false;
        if (!card.contains(document.activeElement)) pane.list.querySelector('[aria-pressed="true"]')?.focus({ preventScroll: true });
      }
    }
  }

  async function change(item, actionName, values = {}) {
    await run(() => review({ action: actionName, id: item.id, revision: item.revision, ...values }), async () => {
      edits.clear();
      await loadPage();
      if (actionName !== "remove") await loadDetail(item.id);
    });
  }

  async function saveFields(item) {
    await run(async () => {
      let revision = item.revision;
      try {
        for (const [field, value] of [...edits]) {
          await review({ action: "correct", id: item.id, revision, field, value });
          edits.delete(field);
          revision++;
        }
      } catch (error) {
        if (pane) await loadDetail(item.id, true);
        throw error;
      }
    }, async () => { await loadPage(); await loadDetail(item.id); });
  }

  async function changeBatch(actionName, items) {
    const requested = items.map(({ id, revision }) => ({ id, revision }));
    await run(() => review({ action: actionName, items: requested }), async (result) => {
      const successful = new Set(result.done_ids || []);
      batch = actionName === "take_back_batch" ? requested.filter(({ id }) => successful.has(id)).map(({ id, revision }) => ({ id, revision: revision + 1 })) : batch.filter(({ id }) => !successful.has(id));
      await loadPage();
      if (!pane) return;
      pane.notice.textContent = (result.failures || []).map(({ id, reason }) => `${items.find((item) => item.id === id)?.name || "Capture"} · ${reason}`).join("\n");
      if (selected) await loadDetail(selected);
    });
  }

  async function changed(event) {
    if (!pane || busy) return;
    await loadPage();
    if (selected && selected === event.id) await loadDetail(selected, edits.size !== 0);
  }

  trigger.onclick = open;
  return {
    refreshBadge() { clearTimeout(badgeTimer); badgeTimer = setTimeout(() => void refreshBadge(), 80); },
    changed,
  };
}
