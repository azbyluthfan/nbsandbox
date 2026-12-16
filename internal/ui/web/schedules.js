// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0
//
// Schedules in the UI: the space page's Schedules section, a schedule's own
// page (its next fire times, its fires and their runs, pause, resume, fire
// now, delete) and the dialog that creates or changes one. Runs a schedule
// starts act as its creator, so only the creator changes, resumes or fires
// it; the creator or a space owner pauses or deletes it (docs/use/schedules.md).

import { ApiError } from "./api.js";
import { el, clear, toast, badge, timeAgo, icon } from "./dom.js";
import { allows } from "./members.js";

// Common cron expressions, offered as a starting point.
const PRESETS = [
  ["Every hour", "0 * * * *"],
  ["Every day at 08:00", "0 8 * * *"],
  ["Weekdays at 08:00", "0 8 * * 1-5"],
  ["Mondays at 08:00", "0 8 * * 1"],
  ["The 1st of the month at 08:00", "0 8 1 * *"],
];

const LOCAL_ZONE = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

const OUTCOME = { started: "succeeded", pending: "queued", skipped: "cancelled", refused: "failed" };

/** A fire's outcome as a badge, colored like run statuses. */
function outcomeBadge(outcome) {
  const b = badge(OUTCOME[outcome] || outcome);
  b.textContent = outcome;
  return b;
}

/** A UTC time as the viewer's local time, with its time zone shown on hover. */
function when(iso, tz) {
  if (!iso) return "";
  const d = new Date(iso);
  const opts = { dateStyle: "medium", timeStyle: "short" };
  const local = d.toLocaleString(undefined, opts);
  if (!tz) return local;
  try {
    return `${d.toLocaleString(undefined, { ...opts, timeZone: tz })} (${tz})`;
  } catch {
    return local;
  }
}

function target(s) {
  if (s.notebook) return s.notebook;
  return s.version ? `${s.function} v${s.version}` : `${s.function} (latest)`;
}

/** What the caller may do with schedule s: {change, pause}. */
function rights(s, me, role) {
  const creator = s.creator === me;
  return { change: creator, pause: creator || allows(role, "owner") };
}

/**
 * The Schedules section of a space's page. Hidden when the server has no
 * schedules (an older nbsandbox) or the list can't be read. open(name)
 * shows a schedule's page; changed() runs after one is created.
 */
export function schedulesSection(state, role, open, changed) {
  const { api, space } = state;
  const section = el("section", { class: "section schedules", hidden: true });
  api.schedules(space).then((list) => {
    if (!section.isConnected && section.dataset.shown) return;
    section.dataset.shown = "1";
    section.hidden = false;
    const add = allows(role, "read")
      ? el("button", { type: "button", class: "ghost small", onclick: () => scheduleDialog(state, null, (s) => { changed(); open(s.name); }) },
        icon("plus"), "New schedule")
      : null;
    const head = el("div", { class: "section-head" }, el("h2", {}, "Schedules"),
      el("span", { class: "muted" }, "runs started at set times, as their creator"), el("span", { class: "spacer" }), add);
    if (!list.length) {
      clear(section).append(head, el("div", { class: "card" }, el("p", { class: "muted" },
        "None yet. A schedule runs a notebook or a function on a cron expression, in a time zone of your choice: a daily report, a refresh every hour.")));
      return;
    }
    const rows = list.map((s) => {
      const last = s.last_fire;
      const tr = el("tr", { class: "clickable", title: s.cron + " · " + s.time_zone },
        el("td", {}, el("div", { class: "name-cell" }, icon("clock"), el("span", {}, s.name))),
        el("td", { class: "hide-narrow" }, target(s)),
        el("td", {}, s.state === "paused" ? el("span", { class: "badge cancelled" }, "paused") : el("span", { class: "badge succeeded" }, "on")),
        el("td", { class: "when" }, s.state === "paused" ? "" : when((s.next_fires || [])[0])),
        el("td", {}, last ? outcomeBadge(last.outcome) : el("span", { class: "muted" }, "never")));
      tr.addEventListener("click", () => open(s.name));
      return tr;
    });
    clear(section).append(head, el("div", { class: "card table-card" }, el("table", { class: "list" },
      el("thead", {}, el("tr", {}, el("th", {}, "Name"), el("th", { class: "hide-narrow" }, "Runs"), el("th", {}, "State"),
        el("th", {}, "Next"), el("th", {}, "Last fire"))),
      el("tbody", {}, rows))));
  }).catch(() => {});
  return section;
}

/** Shows the schedule `name`. Returns {stop()}. */
export function showSchedule(main, state, name, role, { openRun, deleted }) {
  const { api, space } = state;
  let stopped = false;
  let timer = null;
  clear(main).append(el("p", { class: "muted" }, "Loading…"));

  async function render() {
    let s;
    let fires;
    try {
      [s, fires] = await Promise.all([api.schedule(space, name), api.scheduleFires(space, name, 30)]);
    } catch (e) {
      clear(main).append(el("p", { class: "message bad" }, e instanceof ApiError && e.status === 404 ? `There is no schedule "${name}".` : e.message));
      return;
    }
    if (stopped) return;
    const may = rights(s, state.user, role);
    const act = (label, iconName, fn, cls = "") => el("button", { type: "button", class: cls, onclick: async (e) => {
      e.currentTarget.disabled = true;
      try {
        await fn();
      } catch (err) {
        toast(err.message);
      }
      if (!stopped) render();
    } }, icon(iconName), label);

    const actions = [];
    if (may.change) {
      actions.push(act("Fire now", "play", async () => {
        const f = await api.fireSchedule(space, name);
        if (f.outcome === "started") toast("Fired: a run started.", "info");
        else toast(`Fired: ${f.outcome}${f.reason ? ` (${f.reason})` : ""}.`, f.outcome === "refused" ? "error" : "info");
      }, "secondary"));
      actions.push(el("button", { type: "button", class: "secondary", onclick: () => scheduleDialog(state, s, () => render()) }, icon("pencil"), "Change"));
    }
    if (s.state === "paused" && may.change) actions.push(act("Resume", "play", () => api.resumeSchedule(space, name)));
    if (s.state !== "paused" && may.pause) {
      actions.push(act("Pause", "pause", async () => {
        const reason = prompt("Pause this schedule. Reason (optional, shown to members):", "");
        if (reason === null) return;
        await api.pauseSchedule(space, name, reason);
      }, "secondary"));
    }
    if (may.pause) {
      actions.push(el("button", { type: "button", class: "danger", onclick: async () => {
        if (!confirm(`Delete the schedule ${name}? Its fire history goes with it; the runs it started stay.`)) return;
        try {
          await api.deleteSchedule(space, name);
          deleted();
        } catch (e) {
          toast(e.message);
        }
      } }, icon("trash"), "Delete"));
    }

    const state_ = s.state === "paused"
      ? el("p", { class: "message bad" }, `Paused by ${s.paused.by}${s.paused.at ? `, ${timeAgo(s.paused.at)}` : ""}`,
        s.paused.reason ? `: ${s.paused.reason}` : "", s.paused.by === "nbsandbox" ? " Fix the cause, then resume it." : "")
      : null;
    const facts = el("table", { class: "list facts" }, el("tbody", {},
      [["Runs", target(s)], ["When", el("span", {}, el("code", {}, s.cron), ` in ${s.time_zone}`)], ["As", s.creator === state.user ? `${s.creator} (you)` : s.creator],
        ["Parameters", s.parameters && Object.keys(s.parameters).length ? el("code", {}, JSON.stringify(s.parameters)) : el("span", { class: "muted" }, "none")],
        s.environment ? ["Environment", s.environment] : null, s.size ? ["Size", s.size] : null]
        .filter(Boolean).map(([k, v]) => el("tr", {}, el("th", {}, k), el("td", {}, v)))));
    const next = s.state === "paused" || !(s.next_fires || []).length
      ? el("p", { class: "muted" }, "None while paused.")
      : el("ul", { class: "plain" }, s.next_fires.map((t) => el("li", {}, when(t, s.time_zone),
        s.time_zone === LOCAL_ZONE ? null : el("span", { class: "muted" }, ` · your time ${when(t)}`))));
    const fireRows = fires.map((f) => {
      const tr = el("tr", { class: f.run_id ? "clickable" : "" },
        el("td", { class: "when" }, when(f.fire_time, s.time_zone)),
        el("td", {}, outcomeBadge(f.outcome), f.manual ? el("span", { class: "muted small" }, ` fired by ${f.fired_by}`) : null),
        el("td", {}, f.run_status ? badge(f.run_status) : null),
        el("td", { class: "muted" }, f.reason || ""));
      if (f.run_id) tr.addEventListener("click", () => openRun(f.run_id));
      return tr;
    });
    const section = (title, ...body) => el("section", { class: "section" }, el("div", { class: "section-head" }, el("h2", {}, title)), ...body);
    main.replaceChildren(...[
      el("div", { class: "file-head" }, el("h1", {}, name), s.state === "paused" ? el("span", { class: "badge cancelled" }, "paused") : el("span", { class: "badge succeeded" }, "on"),
        el("span", { class: "spacer" }), ...actions),
      el("p", { class: "page-sub" }, "Each fire starts a run as the schedule's creator. A fire is skipped while the previous run is still going."),
      state_,
      section("Schedule", el("div", { class: "card table-card" }, facts)),
      section("Next fires", el("div", { class: "card" }, next)),
      section("Fires", fires.length
        ? el("div", { class: "card table-card" }, el("table", { class: "list" },
          el("thead", {}, el("tr", {}, el("th", {}, "Fire time"), el("th", {}, "Outcome"), el("th", {}, "Run"), el("th", {}, "Why"))),
          el("tbody", {}, fireRows)))
        : el("p", { class: "muted" }, "It hasn't fired yet.")),
    ].filter(Boolean));
    // Keep the fires current while one is pending or its run is going.
    clearTimeout(timer);
    if (fires.some((f) => f.outcome === "pending" || ["queued", "running"].includes(f.run_status))) timer = setTimeout(() => !stopped && render(), 3000);
  }
  render();
  return { stop() { stopped = true; clearTimeout(timer); } };
}

/**
 * The dialog that creates a schedule (existing null) or changes one.
 * done(schedule) runs after it is saved.
 */
export function scheduleDialog(state, existing, done) {
  const { api, space } = state;
  // Notebooks, and Python scripts (which run as notebooks do).
  const notebooks = state.files.filter((f) => f.type !== "folder" && /\.(ipynb|py)$/i.test(f.path)).map((f) => f.path).sort();
  const functions = state.functions.map((f) => f.name);
  const s = existing || {};
  const name = el("input", { type: "text", value: s.name || "", pattern: "[a-z0-9][a-z0-9_-]{0,62}", placeholder: "daily-report", disabled: !!existing });
  const kind = el("select", {}, el("option", { value: "notebook" }, "a notebook or script"), el("option", { value: "function" }, "a function"));
  kind.value = s.function ? "function" : "notebook";
  const nb = el("select", {}, notebooks.map((p) => el("option", { value: p, selected: p === s.notebook }, p)));
  const fn = el("select", {}, functions.map((f) => el("option", { value: f, selected: f === s.function }, f)));
  const version = el("input", { type: "number", min: "1", step: "1", placeholder: "latest", value: s.version || "" });
  const cron = el("input", { type: "text", value: s.cron || "0 8 * * 1-5", spellcheck: "false", placeholder: "minute hour day month weekday" });
  const preset = el("select", { "aria-label": "Common schedules", onchange: () => { if (preset.value) cron.value = preset.value; preset.value = ""; } },
    el("option", { value: "" }, "Common…"), PRESETS.map(([label, c]) => el("option", { value: c }, label)));
  const here = LOCAL_ZONE;
  const tz = el("input", { type: "text", value: s.time_zone || here, list: "nb-time-zones", spellcheck: "false" });
  const zones = el("datalist", { id: "nb-time-zones" },
    (typeof Intl.supportedValuesOf === "function" ? Intl.supportedValuesOf("timeZone") : [here, "UTC"]).map((z) => el("option", { value: z })));
  const params = el("textarea", { rows: "3", spellcheck: "false", placeholder: "{\"region\": \"jakarta\"}" },
    s.parameters && Object.keys(s.parameters).length ? JSON.stringify(s.parameters, null, 2) : "");
  const env = el("input", { type: "text", value: s.environment || "", placeholder: "the space's default" });

  const which = el("div", { class: "form-grid" });
  const drawTarget = () => {
    clear(which).append(...(kind.value === "notebook"
      ? [el("label", {}, "Notebook or script"), notebooks.length ? nb : el("span", { class: "muted" }, "The space has no notebooks or Python scripts.")]
      : [el("label", {}, "Function"), functions.length ? fn : el("span", { class: "muted" }, "The space has no published functions."),
        el("label", {}, "Version"), version, el("span", { class: "hint" }, "Empty: the latest version at each fire.")]));
  };
  kind.addEventListener("change", drawTarget);
  drawTarget();

  const dialog = el("dialog", { class: "publish schedule-dialog" });
  const close = () => { dialog.close(); dialog.remove(); };
  const save = el("button", { type: "button" }, existing ? "Save" : "Create");
  save.addEventListener("click", async () => {
    let parameters;
    try {
      parameters = params.value.trim() ? JSON.parse(params.value) : {};
    } catch {
      toast("Parameters must be a JSON object.");
      return;
    }
    const body = { cron: cron.value.trim(), time_zone: tz.value.trim() || "UTC", parameters, environment: env.value.trim() };
    if (kind.value === "notebook") body.notebook = nb.value;
    else {
      body.function = fn.value;
      if (version.value) body.version = Number(version.value);
    }
    if (!existing) body.name = name.value.trim();
    save.disabled = true;
    try {
      const saved = existing ? await api.updateSchedule(space, s.name, body) : await api.createSchedule(space, body);
      toast(existing ? `Saved ${saved.name}.` : `Created ${saved.name}.`, "info");
      close();
      done(saved);
    } catch (e) {
      toast(e.message);
    } finally {
      save.disabled = false;
    }
  });
  dialog.append(
    el("h2", {}, existing ? `Change ${s.name}` : "New schedule"),
    el("p", { class: "muted" }, "Its runs start as you, with your role, your connections and your run limits. If you lose access, nbsandbox pauses it."),
    el("div", { class: "form-grid" },
      el("label", {}, "Name"), name,
      el("label", {}, "Runs"), kind),
    which,
    el("div", { class: "form-grid" },
      el("label", {}, "Cron"), el("div", { class: "row" }, cron, preset),
      el("span", { class: "hint" }, "minute hour day-of-month month day-of-week, e.g. 0 8 * * 1-5 is weekdays at 08:00"),
      el("label", {}, "Time zone"), tz,
      el("label", {}, "Parameters"), params,
      el("label", {}, "Environment"), env),
    zones,
    el("div", { class: "actions" }, el("button", { type: "button", class: "secondary", onclick: close }, "Cancel"), save),
  );
  document.body.append(dialog);
  dialog.showModal();
}
