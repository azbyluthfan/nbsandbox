// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0
//
// Connections (docs/connect/overview.md): the user's data sources, a space's
// names for them per environment, and the environment a run, session or
// function call reads in. A secret is write-only: typed in, never shown.

import { ApiError } from "./api.js";
import { el, clear, toast, timeAgo, icon } from "./dom.js";

// The settings of each type, as the server checks them: [key, label,
// placeholder, "pem" for a multi-line certificate field].
const TLS = ["tls", "TLS (off, prefer, require or verify)", "prefer"];
const CA = ["ca", "CA certificates (PEM; with tls verify, or the system's)", "-----BEGIN CERTIFICATE-----", "pem"];
export const TYPES = {
  postgresql: { label: "PostgreSQL", secret: "Password", fields: [["host", "Host"], ["port", "Port", "5432"], ["database", "Database"], ["user", "User"], TLS, CA] },
  mysql: { label: "MySQL", secret: "Password", fields: [["host", "Host"], ["port", "Port", "3306"], ["database", "Database"], ["user", "User"], TLS, CA] },
  sqlserver: { label: "SQL Server", secret: "Password",
    fields: [["host", "Host"], ["port", "Port", "1433"], ["database", "Database"], ["user", "User (a SQL login)"], ["tls", "TLS (off, prefer or require)", "prefer"]] },
  s3: {
    label: "S3-compatible storage", secret: "Secret access key", optionalSecret: true,
    fields: [["endpoint", "Endpoint (host[:port])", "s3.amazonaws.com"], ["bucket", "Bucket"], ["region", "Region", "us-east-1"],
      ["access_key_id", "Access key ID"], ["url_style", "URL style (vhost or path)", "vhost"], ["use_ssl", "HTTPS (true or false)", "true"],
      ["ca", "CA certificates (PEM; optional, trusted beside the system's)", "-----BEGIN CERTIFICATE-----", "pem"]],
  },
  azureblob: { label: "Azure Blob Storage", secret: "Connection string, account key or SAS (per auth)", optionalSecret: true,
    fields: [["account", "Account"], ["container", "Container"],
      ["endpoint", "Endpoint URL (optional; Azure's by default; http only if it says so)"],
      ["auth", "Secret kind (connection_string, account_key, sas or none)", "connection_string"],
      ["ca", "CA certificates (PEM; optional, for https, trusted beside the system's)", "-----BEGIN CERTIFICATE-----", "pem"]] },
  http: { label: "HTTP API", secret: "Token, API key, password or client secret (per auth)", optionalSecret: true,
    fields: [["url", "URL (notebooks call paths under it)", "the API's base URL, with https"],
      ["auth", "Auth (header, basic, oauth2 or none)", "header"],
      ["auth_header", "Header (auth header)", "Authorization"], ["auth_prefix", "Prefix (auth header)", "Bearer "],
      ["credential", "Credential (stored, or per_run: each run supplies its own; auth header, no secret)", "stored"],
      ["user", "User (auth basic)"], ["token_url", "Token URL (auth oauth2)"], ["client_id", "Client ID (auth oauth2)"],
      ["scope", "Scope (auth oauth2, optional)"], ["audience", "Audience (auth oauth2, optional)"],
      ["ca", "CA certificates (PEM; optional, for https, trusted beside the system's)", "-----BEGIN CERTIFICATE-----", "pem"]] },
};

const NAME = /^[a-z][a-z0-9_]{0,62}$/;

/** Whether connections are on: their list answers (404 when off). */
export async function connectionsOn(api) {
  try {
    await api.connections();
    return true;
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) return false;
    return true; // another problem: show the pages, which say what it is
  }
}

// ---------- the environment a space reads in ----------

const envKey = (space) => `nbsandbox.env.${space}`;

/** The environment chosen for a space in this browser ("": its default). */
export function chosenEnvironment(space) {
  try {
    return localStorage.getItem(envKey(space)) || "";
  } catch {
    return "";
  }
}

function chooseEnvironment(space, env) {
  try {
    if (env) localStorage.setItem(envKey(space), env);
    else localStorage.removeItem(envKey(space));
  } catch {
    /* only a convenience */
  }
}

/**
 * A picker for the environment the space's names are read in: shown only
 * when the space has more than one. Runs, sessions and function calls use
 * chosenEnvironment().
 */
export function environmentPicker(api, space) {
  const select = el("select", { "aria-label": "Environment" });
  const label = el("label", { class: "env-picker", hidden: true, title: "Which environment's connections the space's names mean" },
    icon("table"), select);
  select.addEventListener("change", () => chooseEnvironment(space, select.value));
  api.spaceConnections(space).then((sc) => {
    const envs = Object.keys(sc.environments || {}).sort();
    if (envs.length < 2) return;
    let current = chosenEnvironment(space);
    if (!envs.includes(current)) current = "";
    select.append(...envs.map((e) => el("option", { value: e === sc.default_environment ? "" : e, selected: e === (current || sc.default_environment) },
      e + (e === sc.default_environment ? " (default)" : ""))));
    label.hidden = false;
  }).catch(() => {});
  return label;
}

// ---------- the user's connections ----------

/** The Connections page: the user's connections, to add, change or delete. */
export async function showConnections(api, page) {
  clear(page).append(el("div", { class: "hero" }, el("h1", {}, "Connections"),
    el("p", {}, "Your databases, object storage and APIs. A space gives each a short name (crm, lake, events) that notebooks use: ",
      el("code", {}, 'nbsandbox.sql("SELECT … FROM crm.orders")'), " or ", el("code", {}, 'nbsandbox.http("events").get("orders")'),
      ". Secrets are kept by nbsandbox's secret provider and never shown again. The API's own permissions for a credential are what limits it.")));
  const list = el("div", { class: "section" }, el("p", { class: "muted" }, "Loading…"));
  page.append(list);
  const render = async () => {
    let items;
    try {
      items = await api.connections();
    } catch (e) {
      return clear(list).append(el("p", { class: "error-text" }, e.message));
    }
    clear(list).append(
      el("div", { class: "section-head" }, el("h2", {}, `${items.length} connection${items.length === 1 ? "" : "s"}`),
        el("button", { type: "button", onclick: () => editDialog(api, null, render) }, icon("plus"), "New connection")),
      items.length ? el("table", { class: "list connections" }, el("tbody", {}, items.map((c) => el("tr", {},
        el("td", {}, el("strong", {}, c.name)),
        el("td", { class: "muted" }, (TYPES[c.type] || { label: c.type }).label),
        el("td", { class: "muted" }, endpointOf(c)),
        el("td", { class: "muted" }, secretOf(c)),
        el("td", { class: "muted" }, accessOf(c)),
        el("td", { class: "muted" }, `changed ${timeAgo(c.updated_at)}`),
        el("td", {},
          el("button", { type: "button", class: "ghost small", title: "Change", onclick: () => editDialog(api, c, render) }, icon("pencil")),
          el("button", { type: "button", class: "ghost small", title: "Delete", onclick: () => remove(api, c, render) }, icon("trash")))))))
        : el("p", { class: "muted" }, "None yet. Add one, then give it a name in a space."));
  };
  await render();
}

function endpointOf(c) {
  const s = c.settings || {};
  if (s.host) return `${s.host}${s.port ? ":" + s.port : ""}/${s.database || ""}`;
  if (s.bucket) return `${s.endpoint || ""}/${s.bucket}`;
  if (s.container) return `${s.account}/${s.container}`;
  return s.url || "";
}

// Writable connections (docs/connect/writes.md): what runs may write.
const WRITABLE = { postgresql: "tables", mysql: "tables", sqlserver: "tables", s3: "prefix", azureblob: "prefix" };

function accessOf(c) {
  if (c.access !== "read_write") return "read-only";
  if (c.write_prefix) return `writes under ${c.write_prefix}`;
  const ups = c.upsert_tables || [];
  const creates = c.create_schemas || [];
  const parts = [];
  if ((c.write_tables || []).length) parts.push(`writes ${c.write_tables.join(", ")}`);
  if (creates.length) parts.push(`creates tables in ${creates.join(", ")}`);
  if (ups.length) parts.push(`upserts ${ups.join(", ")}`);
  return parts.join("; ");
}

function secretOf(c) {
  const s = c.secret || {};
  if (s.mode === "referenced") return `secret: ${s.ref}`;
  if (s.mode === "managed") return "secret: stored";
  return "no secret";
}

async function remove(api, c, done) {
  if (!confirm(`Delete the connection ${c.name}? Its stored secret is deleted too.`)) return;
  try {
    await api.deleteConnection(c.id);
    done();
  } catch (e) {
    toast(e.status === 409 ? `${c.name} is used by a space: give that name another connection first. ${e.message}` : e.message);
  }
}

/** Creates (c null) or changes a connection, in a dialog. */
function editDialog(api, c, done) {
  const dialog = el("dialog", { class: "dialog connection-dialog" });
  const type = el("select", { "aria-label": "Type", disabled: !!c },
    Object.entries(TYPES).map(([k, t]) => el("option", { value: k, selected: c ? c.type === k : k === "postgresql" }, t.label)));
  const name = el("input", { "aria-label": "Name", value: c ? c.name : "", placeholder: "e.g. crm-prod", autocomplete: "off" });
  const fields = el("div", { class: "fields" });
  const secretMode = el("select", { "aria-label": "Secret" },
    c ? el("option", { value: "keep" }, "Keep the current secret") : null,
    el("option", { value: "value" }, "Enter it (stored by nbsandbox)"),
    el("option", { value: "ref" }, "Reference one your platform keeps"),
    el("option", { value: "none" }, "None"));
  const secret = el("input", { type: "password", autocomplete: "new-password", "aria-label": "Secret" });
  const ref = el("input", { "aria-label": "Reference", placeholder: "name#key (a Kubernetes Secret) or path#key (Vault)", hidden: true });
  const access = el("select", { "aria-label": "Access" },
    el("option", { value: "read", selected: !c || c.access !== "read_write" }, "Read only"),
    el("option", { value: "read_write", selected: !!c && c.access === "read_write" }, "Read and write (to the targets below)"));
  const tables = el("textarea", { rows: "3", spellcheck: "false", "aria-label": "Tables runs may append to",
    placeholder: "schema.table, one per line (e.g. public.scores)" });
  tables.value = c && c.write_tables ? c.write_tables.join("\n") : "";
  const upserts = el("textarea", { rows: "2", spellcheck: "false", "aria-label": "Tables runs may also upsert into",
    placeholder: "some of the tables above, one per line: runs may update their rows too" });
  upserts.value = c && c.upsert_tables ? c.upsert_tables.join("\n") : "";
  const creates = el("textarea", { rows: "2", spellcheck: "false", "aria-label": "Schemas runs may create tables in",
    placeholder: "schema, one per line (e.g. reports): runs may create tables there, and write them" });
  creates.value = c && c.create_schemas ? c.create_schemas.join("\n") : "";
  const prefix = el("input", { "aria-label": "Folder runs may write under", placeholder: "e.g. exports/", value: c && c.write_prefix ? c.write_prefix : "" });
  const writes = el("div", { class: "fields" });
  const drawAccess = () => {
    const kind = WRITABLE[type.value];
    clear(writes);
    if (!kind) return;
    writes.append(el("label", { title: "Runs, sessions and calls whose caller has write in the space may write to these targets only" }, "Access", access));
    if (access.value !== "read_write") return;
    if (kind === "tables") {
      writes.append(el("label", {}, "Tables runs may append to", tables),
        el("label", { title: "nbsandbox.create_table creates a table in these schemas (never drops or alters one); runs may append to tables there too: give the database user CREATE on these schemas only" },
          "Schemas runs may create tables in (optional)", creates),
        el("label", { title: "nbsandbox.upsert updates rows on a key: give the database user UPDATE on these tables only" },
          "Tables runs may also upsert into (optional)", upserts));
    } else {
      writes.append(el("label", {}, "Folder runs may write under", prefix));
    }
  };
  access.addEventListener("change", drawAccess);
  const inputs = {};
  const drawFields = () => {
    const t = TYPES[type.value];
    clear(fields);
    for (const [key, label, placeholder, kind] of t.fields) {
      const v = c && c.settings[key] !== undefined ? String(c.settings[key]) : "";
      inputs[key] = kind === "pem"
        ? el("textarea", { rows: "3", spellcheck: "false", placeholder: placeholder || "", "aria-label": label })
        : el("input", { value: v, placeholder: placeholder || "", "aria-label": label });
      if (kind === "pem") inputs[key].value = v;
      fields.append(el("label", {}, label, inputs[key]));
    }
    secret.placeholder = t.secret;
  };
  const drawSecret = () => {
    secret.hidden = secretMode.value !== "value";
    ref.hidden = secretMode.value !== "ref";
  };
  type.addEventListener("change", drawFields);
  type.addEventListener("change", drawAccess);
  secretMode.addEventListener("change", drawSecret);
  drawFields();
  drawAccess();
  drawSecret();
  const save = el("button", { type: "button" }, icon("save"), c ? "Save" : "Create");
  save.addEventListener("click", async () => {
    const settings = {};
    for (const [key] of TYPES[type.value].fields) {
      const v = inputs[key].value.trim();
      if (v === "") continue;
      settings[key] = key === "port" ? Number(v) : key === "use_ssl" ? v !== "false" : v;
    }
    let sec;
    if (secretMode.value === "value") sec = { value: secret.value };
    if (secretMode.value === "ref") sec = { ref: ref.value.trim() };
    if (secretMode.value === "none") sec = { none: true };
    const acc = {};
    const kind = WRITABLE[type.value];
    if (kind) {
      acc.access = access.value;
      if (access.value === "read_write" && kind === "tables") {
        acc.write_tables = tables.value.split(/[\s,]+/).filter(Boolean);
        acc.upsert_tables = upserts.value.split(/[\s,]+/).filter(Boolean);
        acc.create_schemas = creates.value.split(/[\s,]+/).filter(Boolean);
      }
      if (access.value === "read_write" && kind === "prefix") acc.write_prefix = prefix.value.trim();
    }
    save.disabled = true;
    try {
      if (c) {
        const patch = { settings, ...acc };
        if (name.value.trim() !== c.name) patch.name = name.value.trim();
        if (sec) patch.secret = sec;
        await api.updateConnection(c.id, patch);
      } else {
        await api.createConnection({ name: name.value.trim(), type: type.value, settings, secret: sec || { none: true }, ...acc });
      }
      secret.value = "";
      dialog.close();
      done();
    } catch (e) {
      toast(e.message);
    } finally {
      save.disabled = false;
    }
  });
  dialog.append(
    el("h2", {}, c ? `Change ${c.name}` : "New connection"),
    el("label", {}, "Type", type), el("label", {}, "Name", name), fields,
    el("label", {}, "Secret", secretMode), secret, ref, writes,
    el("p", { class: "muted" }, "Give nbsandbox a read-only user, or for a writable connection one that may write only its targets: the source's own permissions are what really limits a run."),
    el("div", { class: "actions" }, save, el("button", { type: "button", class: "ghost", onclick: () => dialog.close() }, "Cancel")));
  dialog.addEventListener("close", () => dialog.remove());
  document.body.append(dialog);
  dialog.showModal();
}

// ---------- a space's names ----------

/**
 * The space's names per environment: a table with a row per name and a
 * column per environment. Owners declare the names, their types and the
 * environments (docs/project/plan-shared-spaces.md); every member, owners too,
 * chooses which of their own connections each name means, and sees what
 * their runs still need.
 */
export function spaceConnectionsSection(api, space, role, onConnections) {
  const owner = role === "owner";
  const section = el("section", { class: "section space-connections", hidden: true });
  let model; // {default, envs: [names], names: {name: type}, cells: {env: {name: connId}}}
  let conns = [];
  let defined = []; // the operator's connections: declared as defined:<name>, bound by nobody
  const isDefined = (type) => (type || "").startsWith("defined:");
  const typeLabel = (type) => isDefined(type) ? `Operator's: ${type.slice(8)}` : (TYPES[type] || { label: type }).label;
  const draw = () => {
    const names = Object.keys(model.names).sort();
    const opts = (env, name) => isDefined(model.names[name])
      ? el("span", { class: "muted", title: "The operator's connection: nothing to choose; each run supplies its own credential" }, "the operator's")
      : el("select", { "aria-label": `${name} in ${env}`, onchange: (e) => { model.cells[env][name] = e.target.value; draw(); } },
        el("option", { value: "" }, "—"),
        conns.filter((c) => c.type === model.names[name]).map((c) => el("option", { value: c.id, selected: model.cells[env][name] === c.id }, c.access === "read_write" ? `${c.name} (writable)` : c.name)));
    const typeCell = (name) => owner
      ? el("select", { "aria-label": `${name}'s type`, onchange: (e) => {
        model.names[name] = e.target.value;
        for (const env of model.envs) delete model.cells[env][name]; // connections of the old type
        draw();
      } }, Object.entries(TYPES).map(([k, t]) => el("option", { value: k, selected: model.names[name] === k }, t.label)),
      defined.map((d) => el("option", { value: `defined:${d.name}`, selected: model.names[name] === `defined:${d.name}` }, typeLabel(`defined:${d.name}`))))
      : el("span", { class: "muted" }, typeLabel(model.names[name]));
    // Rows are names, columns environments: say so, and show the
    // environments as the lowercase names they are (the table's headings
    // are uppercase), with which one is the default.
    const table = el("table", { class: "list bindings" },
      el("thead", {},
        el("tr", {}, el("th", {}), el("th", {}), el("th", { colspan: model.envs.length, class: "group" }, "Environments"), el("th", {})),
        el("tr", {}, el("th", {}, "Name"), el("th", {}, "Type"), model.envs.map((env) => el("th", { class: "env" },
          el("label", { title: "Runs, sessions and function calls use the default environment unless they choose another" },
            owner ? el("input", { type: "radio", name: "default-env", checked: env === model.default,
              onchange: () => { model.default = env; draw(); } }) : null,
            el("code", {}, env), env === model.default ? el("span", { class: "default-env" }, "default") : null),
          owner ? el("button", { type: "button", class: "ghost small", title: `Remove ${env}`, onclick: () => {
            model.envs = model.envs.filter((e) => e !== env);
            delete model.cells[env];
            if (model.default === env) model.default = model.envs[0] || "";
            draw();
          } }, icon("x")) : null)), el("th", {}))),
      el("tbody", {}, names.map((name) => el("tr", {}, el("td", {}, el("code", {}, name)), el("td", {}, typeCell(name)),
        model.envs.map((env) => el("td", {}, opts(env, name))),
        el("td", {}, owner ? el("button", { type: "button", class: "ghost small", title: `Remove ${name}`, onclick: () => {
          delete model.names[name];
          for (const env of model.envs) delete model.cells[env][name];
          draw();
        } }, icon("trash")) : null)))));
    const add = (what) => {
      const v = (prompt(what === "name" ? "A name notebooks will use (lowercase, e.g. crm):" : "An environment (lowercase, e.g. prod):") || "").trim();
      if (!v) return;
      if (!NAME.test(v)) return toast("Lowercase letters, digits and _; starting with a letter.");
      if (what === "name" && !model.names[v]) model.names[v] = conns[0] ? conns[0].type : "postgresql";
      if (what === "env" && !model.envs.includes(v)) {
        model.envs.push(v);
        model.cells[v] = {};
        if (!model.default) model.default = v;
      }
      draw();
    };
    // What this caller's runs still need: a run needs every name bound in
    // the environment it uses. Saving with gaps is allowed.
    const missing = model.envs.flatMap((env) => names.filter((n) => !isDefined(model.names[n]) && !model.cells[env][n]).map((n) => `${n} in ${env}`));
    const why = missing.length ? `Your runs need a connection for ${missing.slice(0, 3).join(", ")}${missing.length > 3 ? ", …" : ""}.` : "";
    const save = el("button", { type: "button" }, icon("save"), "Save");
    save.addEventListener("click", async () => {
      const environments = {};
      for (const env of model.envs) {
        environments[env] = {};
        for (const [n, id] of Object.entries(model.cells[env])) if (id && model.names[n] && !isDefined(model.names[n])) environments[env][n] = id;
      }
      save.disabled = true;
      try {
        if (owner) await api.setSpaceNames(space, { default_environment: model.default, environments: model.envs, names: model.names });
        await api.setSpaceConnections(space, { environments });
        toast("Saved.", "info");
        load();
      } catch (e) {
        toast(e.message);
      } finally {
        save.disabled = false;
      }
    });
    const empty = owner
      ? "Add a name notebooks query (crm, lake, events), its type and an environment (dev, prod), then choose which of your connections each name means there."
      : "This space declares no names yet: its owners add them.";
    clear(section).append(
      el("div", { class: "section-head" }, el("h2", {}, "Connections"),
        el("span", { class: "muted" }, owner ? "names notebooks use, per environment; each member chooses their own connections"
          : "names notebooks use: choose your own connection for each")),
      el("div", { class: "card" },
        conns.length || !names.length ? null : el("div", { class: "notice" },
          el("span", {}, "You have no connections yet. Add one (a database, a bucket or an API), then choose it here."),
          el("button", { type: "button", onclick: onConnections }, icon("plus"), "Add a connection")),
        names.length && model.envs.length ? el("div", { class: "scroll-x" }, table) : el("p", { class: "muted" }, empty),
        el("div", { class: "actions" },
          owner ? el("button", { type: "button", class: "ghost", onclick: () => add("name") }, icon("plus"), "Name") : null,
          owner ? el("button", { type: "button", class: "ghost", onclick: () => add("env") }, icon("plus"), "Environment") : null,
          owner || names.length ? save : null,
          why ? el("span", { class: "muted small" }, why) : null)));
  };
  const load = async () => {
    try {
      const [sn, sc, list, ops] = await Promise.all([api.spaceNames(space), api.spaceConnections(space), api.connections(),
        api.definedConnections().catch(() => [])]);
      conns = list;
      defined = ops;
      const envs = [...(sn.environments || [])];
      const cells = {};
      for (const env of envs) {
        cells[env] = {};
        for (const [n, b] of Object.entries((sc.environments || {})[env] || {})) cells[env][n] = b.id;
      }
      model = { default: sn.default_environment || envs[0] || "", envs, names: { ...(sn.names || {}) }, cells };
      section.hidden = false;
      draw();
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 404)) toast(e.message);
    }
  };
  load();
  return section;
}
