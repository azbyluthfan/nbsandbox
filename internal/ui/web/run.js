// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0
//
// The run view: status, cancel, the live log through the SSE
// stream, and the result when the run ends.

import { el, clear, toast, badge, timeAgo, formatBytes, icon } from "./dom.js";
import { encodePath } from "./api.js";
import { codeBlock, isScript, kindOf, decode, renderNotebook, renderTable, renderText, MAX_PREVIEW_BYTES } from "./viewers.js";
import { renderPreview, MAX_BINARY_PREVIEW_BYTES } from "./previews.js";
import { renderedKind, renderRendered } from "./rendered.js";
import { renderUsage } from "./charts.js";

const ACTIVE = new Set(["queued", "running"]);

/**
 * Shows one run in `main` and keeps it live until it ends. Returns a
 * function that stops everything (called when the user navigates away).
 */
export function showRun(main, api, space, runId, onChange) {
  let stopped = false;
  let source = null;
  let poll = 0;
  let usagePoll = 0;
  let shown = null; // the artifact preview on screen: {node, dispose()}

  const header = el("div", { class: "run-head" });
  const meta = el("div", { class: "run-meta" });
  const message = el("div", { class: "message" });
  const follow = el("input", { type: "checkbox", checked: true, id: "follow-log" });
  const lineCount = el("span", {}, "0 lines");
  const log = el("pre", { class: "log", "aria-live": "off", "aria-label": "Run log" });
  const result = el("div", { class: "result" });
  const usage = el("div", { class: "usage" });
  clear(main).append(
    header,
    meta,
    message,
    usage,
    el("div", { class: "log-tools" }, el("label", {}, follow, " Follow the end"), lineCount, el("span", { id: "stream-state" }, "")),
    log,
    result,
  );

  // Batch incoming lines and draw them once per frame: a notebook can print
  // thousands of lines a second.
  let pending = [];
  let lines = 0;
  let frame = 0;
  const flush = () => {
    frame = 0;
    if (pending.length === 0) return;
    log.append(document.createTextNode(pending.join("\n") + "\n"));
    pending = [];
    lineCount.textContent = `${lines} lines`;
    if (follow.checked) log.scrollTop = log.scrollHeight;
  };
  // Scrolling up pauses following; scrolling to the end resumes it.
  log.addEventListener("scroll", () => {
    follow.checked = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
  });
  const streamState = () => main.querySelector("#stream-state");

  let lastHeader = "";
  function renderHeader(run) {
    // Redraw only when something shown changes: replacing the Cancel button
    // every poll could swallow a click that lands mid-redraw.
    const key = [run.status, run.queue_position, run.waiting_for, run.message, run.started_at].join("|");
    if (key === lastHeader) return;
    lastHeader = key;
    // Native append() would print null as text: only pass real nodes.
    const title = run.function ? `${run.function} v${run.version}` : run.notebook;
    const parts = [el("h1", {}, title), badge(run.status)];
    if (run.status === "queued" && run.waiting_for === "packages") {
      parts.push(el("span", { class: "muted" }, "waiting for the space's packages to be built"));
    } else if (run.status === "queued" && run.queue_position) {
      parts.push(el("span", { class: "muted" }, `position ${run.queue_position} in the queue`));
    }
    if (ACTIVE.has(run.status)) {
      parts.push(el("button", { type: "button", class: "danger", onclick: () => cancel() }, "Cancel"));
    }
    clear(header).append(...parts);
    const params = run.parameters && Object.keys(run.parameters).length ? ` · parameters ${JSON.stringify(run.parameters)}` : "";
    const where = [run.schedule ? `schedule ${run.schedule.name || "(deleted)"}, fire of ${new Date(run.fire_time).toLocaleString()}` : "",
      run.environment ? `environment ${run.environment}` : "", run.worker ? `on ${run.worker}` : ""].filter(Boolean).map((x) => ` · ${x}`).join("");
    meta.textContent = `run ${run.id} · started ${timeAgo(run.started_at || run.created_at)}${where}${params}`;
    message.textContent = run.message || "";
    message.className = "message" + (run.fault && run.fault !== "caller" ? " bad" : "");
    if (run.dependency_warnings && run.dependency_warnings.length && !run.message) {
      message.textContent = "Not in the runner image: " + run.dependency_warnings.map((w) => w.module).join(", ");
    }
  }

  async function cancel() {
    try {
      await api.cancelRun(space, runId);
      toast("Cancelling…", "info");
      refresh();
    } catch (e) {
      toast(e.message);
    }
  }

  async function renderResult(run) {
    clear(result);
    const r = run.result;
    if (!r) return;
    if (r.error) {
      const cell = r.error.cell_index != null ? `cell ${r.error.cell_index}` : !run.function && isScript(run.notebook || "") ? run.notebook : "a cell";
      result.append(el("p", { class: "message bad" }, `${r.error.exception_type} in ${cell}: ${r.error.exception_message}`));
    }
    // What a caller gets: the returned value, or the error object.
    try {
      const cr = await api.result(space, runId);
      if (cr.output !== undefined || cr.error) {
        const body = cr.output !== undefined ? cr.output : cr.error;
        result.append(
          el("h2", {}, cr.output !== undefined ? "Returned value" : "Result for the caller"),
          codeBlock(JSON.stringify(body, null, 2), "json"),
        );
      }
    } catch {
      /* no result (yet) */
    }
    const usage = r.usage || {};
    const parts = [`${(usage.duration_seconds || 0).toFixed(1)} s`];
    if (usage.peak_memory_bytes) parts.push(`peak memory ${formatBytes(usage.peak_memory_bytes)}`);
    if (usage.cpu_seconds) parts.push(`${usage.cpu_seconds.toFixed(1)} s CPU`);
    if (r.log_truncated) parts.push("log truncated");
    result.append(el("p", { class: "muted" }, parts.join(" · ")));

    const links = el("div", { class: "links" });
    if (r.rendered) {
      // Opens in its own tab; the response's sandbox CSP blocks the
      // notebook's scripts and gives it a unique origin.
      links.append(el("a", { href: api.runUrl(space, runId, "/output.html"), target: "_blank", rel: "noopener noreferrer" }, "View rendered notebook ↗"));
    } else {
      // Runs stopped early never reach the rendering step.
      const why = run.status === "succeeded" || run.status === "failed" ? " (HTML rendering failed)" : "";
      links.append(el("span", { class: "muted" }, "No rendered view" + why));
    }
    const nbUrl = api.runUrl(space, runId, "/output.ipynb");
    links.append(el("a", { href: nbUrl, download: "output.ipynb" }, r.partial ? "Partial notebook (.ipynb)" : "Executed notebook (.ipynb)"));
    links.append(el("a", { href: api.runUrl(space, runId, "/log"), download: "log.txt" }, "Log (.txt)"));
    result.append(links);

    try {
      const arts = await api.artifacts(space, runId);
      if (arts.length) {
        const panel = el("div", { class: "artifact-preview", hidden: true });
        result.append(
          el("h2", {}, "Artifacts"),
          el(
            "ul",
            { class: "artifacts" },
            arts.map((a) => {
              const cap = previewCap(a.path);
              return el(
                "li",
                {},
                el("a", { href: api.runUrl(space, runId, "/artifacts/" + encodePath(a.path)), download: a.path.split("/").pop() }, a.path),
                ` (${formatBytes(a.size)})`,
                cap && a.size <= cap ? el("button", { type: "button", class: "secondary small", onclick: () => previewArtifact(panel, a) }, "Preview") : null,
              );
            }),
          ),
          panel,
        );
      }
    } catch {
      /* no artifacts */
    }

  }

  // Artifacts the UI previews, and the largest size it fetches for each.
  function previewCap(path) {
    const kind = kindOf(path);
    if (kind === "unknown") return 0;
    return kind === "notebook" || kind === "table" || kind === "text" ? MAX_PREVIEW_BYTES : MAX_BINARY_PREVIEW_BYTES;
  }

  async function previewArtifact(panel, a) {
    if (shown) shown.dispose();
    shown = null;
    const url = api.runUrl(space, runId, "/artifacts/" + encodePath(a.path));
    const close = el("button", { type: "button", class: "icon-button", title: "Close the preview", "aria-label": "Close the preview", onclick: () => {
      if (shown) shown.dispose();
      shown = null;
      panel.hidden = true;
      clear(panel);
    } }, icon("x"));
    const body = el("div", {}, el("p", { class: "muted" }, "Loading…"));
    clear(panel).append(
      el("div", { class: "preview-head" }, el("strong", {}, a.path), el("span", { class: "spacer" }),
        el("a", { href: url, download: a.path.split("/").pop(), class: "button-link" }, icon("download"), "Download"), close),
      body,
    );
    panel.hidden = false;
    let p;
    try {
      const bytes = await api.artifactBytes(space, runId, a.path);
      const kind = kindOf(a.path);
      const none = () => {};
      if (kind === "notebook") p = { node: renderNotebook(decode(bytes)), dispose: none };
      else if (kind === "table") p = { node: renderTable(decode(bytes), a.path), dispose: none };
      else if (renderedKind(a.path)) p = renderRendered(decode(bytes), renderedKind(a.path));
      else if (kind === "text") p = { node: renderText(decode(bytes), a.path), dispose: none };
      else p = await renderPreview(bytes, a.path);
    } catch (e) {
      p = { node: el("p", { class: "message bad" }, e.message), dispose: () => {} };
    }
    if (stopped || !panel.contains(body)) return p.dispose(); // closed, or another preview opened meanwhile
    shown = p;
    clear(body).append(p.node);
  }

  async function refresh() {
    if (stopped) return null;
    try {
      const run = await api.run(space, runId);
      if (stopped) return null;
      renderHeader(run);
      if (!ACTIVE.has(run.status)) {
        clearInterval(poll);
        clearInterval(usagePoll);
        loadUsage(false);
        await renderResult(run);
        onChange && onChange();
      }
      return run;
    } catch (e) {
      toast(e.message);
      return null;
    }
  }

  // The live log. EventSource reconnects by itself and sends Last-Event-ID,
  // so a dropped connection resumes without gaps. It must be closed on
  // "done", or it would reconnect and replay the finished log.
  function connect() {
    source = new EventSource(api.runUrl(space, runId, "/log/stream"));
    const state = (t) => {
      const s = streamState();
      if (s) s.textContent = t;
    };
    source.addEventListener("open", () => state("● live"));
    source.addEventListener("line", (ev) => {
      lines++;
      pending.push(ev.data);
      if (!frame) frame = requestAnimationFrame(flush);
    });
    source.addEventListener("done", () => {
      source.close();
      state("");
      flush();
      refresh();
    });
    source.addEventListener("dropped", () => state("reconnecting…"));
    source.addEventListener("shutdown", () => state("server restarting, reconnecting…"));
    source.addEventListener("error", () => {
      if (source.readyState === EventSource.CONNECTING) state("reconnecting…");
    });
  }

  // Memory, CPU and disk over the run's life, every 5 s while it runs.
  async function loadUsage(active) {
    try {
      const u = await api.request("GET", `/spaces/${encodeURIComponent(space)}/runs/${encodeURIComponent(runId)}/usage`);
      if (!stopped) renderUsage(usage, u, active);
    } catch {
      /* no usage: leave the section empty */
    }
  }

  refresh().then((run) => {
    if (!run || stopped) return;
    connect();
    if (ACTIVE.has(run.status)) {
      poll = setInterval(refresh, 1500);
      loadUsage(true);
      usagePoll = setInterval(() => loadUsage(true), 5000);
    }
  });

  return () => {
    stopped = true;
    if (shown) shown.dispose();
    clearInterval(poll);
    clearInterval(usagePoll);
    if (frame) cancelAnimationFrame(frame);
    if (source) source.close();
  };
}
