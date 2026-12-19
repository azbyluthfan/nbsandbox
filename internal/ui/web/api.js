// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0
//
// API client for the web UI. Without sign-in every call goes through
// /ui/api/as/{user}/v1, which runs the normal API as the chosen user; signed
// in, through /ui/api/v1, as the session's user. Every request carries the
// UI's header (the server refuses changes without it), and a 401 while
// signed in goes to the sign-in page.

export class ApiError extends Error {
  constructor(status, code, message, body) {
    super(message);
    this.status = status;
    this.code = code;
    this.body = body;
  }
}

const enc = encodeURIComponent;

// Server messages are written for API callers; a few read better in the UI.
function friendly(err) {
  if (err.code === "docker_unavailable") {
    return "Runs can't start right now: Docker isn't reachable from nbsandboxd. Nothing was queued; try again in a few seconds.";
  }
  return err.message;
}

function unquote(etag) {
  return (etag || "").replace(/^W\//, "").replace(/^"|"$/g, "");
}

/** Encodes a relative file path segment by segment, keeping the slashes. */
export function encodePath(p) {
  return p.split("/").map(enc).join("/");
}

const UI_HEADER = "X-Nbsandbox-UI";
let signedIn = false;

/** Goes to the sign-in page, coming back here afterwards. */
export function signIn() {
  location.href = "/ui/login?return=" + enc("/" + location.hash);
}

async function send(url, init = {}) {
  const headers = new Headers(init.headers || {});
  headers.set(UI_HEADER, "1");
  const r = await fetch(url, { ...init, headers, credentials: "same-origin" });
  if (r.status === 401 && signedIn) {
    signIn();
    throw new ApiError(401, "unauthorized", "Signed out: signing in again…", null);
  }
  return r;
}

/**
 * How this UI signs people in: {mode: "none"}, or {mode: "basic" | "oidc",
 * user, name, scopes} for the signed-in user. Not signed in: goes to the
 * sign-in page.
 */
export async function session() {
  const r = await fetch("/ui/api/session", { cache: "no-store", credentials: "same-origin" });
  if (r.status === 401) {
    signIn();
    return new Promise(() => {}); // the page is going away
  }
  if (!r.ok) throw new ApiError(r.status, "", "cannot reach nbsandbox", null);
  const info = await r.json();
  signedIn = info.mode !== "none";
  return info;
}

/** Ends the session and goes where the server says (the provider's sign-out, or the sign-in page). */
export async function signOut() {
  const r = await send("/ui/logout", { method: "POST" });
  const data = await r.json().catch(() => ({}));
  location.href = data.next || "/ui/login";
}

export async function listUsers() {
  const r = await send("/ui/api/users");
  if (!r.ok) throw new ApiError(r.status, "", "cannot load users", null);
  return (await r.json()).users;
}

export class Api {
  constructor(user) {
    this.user = user;
    this.base = signedIn ? "/ui/api/v1" : `/ui/api/as/${enc(user)}/v1`;
  }

  url(path) {
    return this.base + path;
  }

  async request(method, path, body, headers = {}) {
    const init = { method, headers: { ...headers } };
    if (body !== undefined) {
      init.headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }
    const r = await send(this.url(path), init);
    const text = await r.text();
    let data = null;
    try {
      data = text ? JSON.parse(text) : null;
    } catch {
      data = null;
    }
    if (!r.ok) {
      const err = data && data.error ? data.error : { code: "", message: text || r.statusText };
      throw new ApiError(r.status, err.code, friendly(err), data);
    }
    return data;
  }

  spaces() {
    return this.request("GET", "/spaces?limit=200").then((d) => d.items);
  }

  /** Creates a space; image: a name from images() (none or "default": the runner image). */
  createSpace(name, image) {
    const body = { name };
    if (image && image !== "default") body.image = image;
    return this.request("POST", "/spaces", body);
  }

  /** The runner images a space can use (GET /v1/images): default first. */
  images() {
    return this.request("GET", "/images").then((d) => d.items);
  }

  /** Changes a space (owners): {name}, {expires_after} ("72h"; null removes it), {image}, or several. */
  updateSpace(space, patch) {
    return this.request("PATCH", `/spaces/${enc(space)}`, patch);
  }

  /** Files and folders (type "file" | "folder"), each file with its version. */
  files(space) {
    return this.request("GET", `/spaces/${enc(space)}/files`).then((d) => d.items);
  }

  /** A file's bytes and the version they are (from the ETag). */
  async fileWithVersion(space, path) {
    const r = await send(this.fileUrl(space, path), { cache: "no-store" });
    if (!r.ok) throw new ApiError(r.status, "", r.status === 404 ? `${path} no longer exists` : `cannot open ${path}`, null);
    return { bytes: new Uint8Array(await r.arrayBuffer()), version: unquote(r.headers.get("ETag")) };
  }

  /** "same", "changed" or "gone": whether the file is still at version. */
  async checkVersion(space, path, version) {
    const r = await send(this.fileUrl(space, path), { method: "GET", cache: "no-store", headers: { "If-None-Match": `"${version}"` } });
    if (r.status === 304) return "same";
    if (r.status === 404) return "gone";
    return r.ok ? "changed" : "same"; // other errors: don't alarm the editor
  }

  /**
   * Saves text to path. version: the version being replaced, or null to
   * create (fails if the file exists). A 412 ApiError carries
   * body.current_version.
   */
  async saveFile(space, path, text, version) {
    const headers = { "Content-Type": "application/octet-stream" };
    if (version) headers["If-Match"] = `"${version}"`;
    else headers["If-None-Match"] = "*";
    const r = await send(this.fileUrl(space, path), { method: "PUT", headers, body: text });
    const data = await r.json().catch(() => null);
    if (!r.ok) {
      const err = data && data.error ? data.error : { code: "", message: r.statusText };
      throw new ApiError(r.status, err.code, err.message, data);
    }
    return data;
  }

  move(space, path, to) {
    return this.request("PATCH", `/spaces/${enc(space)}/files/${encodePath(path)}`, { path: to });
  }

  createFolder(space, path) {
    return this.request("POST", `/spaces/${enc(space)}/folders`, { path });
  }

  remove(space, path, recursive) {
    return this.request("DELETE", `/spaces/${enc(space)}/files/${encodePath(path)}${recursive ? "?recursive=true" : ""}`);
  }

  /** Uploads File objects into folder ("" = top level), all or nothing. */
  async upload(space, folder, files) {
    const form = new FormData();
    for (const f of files) form.append("file", f, f.name);
    const q = folder ? `?folder=${enc(folder)}` : "";
    const r = await send(this.url(`/spaces/${enc(space)}/files${q}`), { method: "POST", body: form });
    const data = await r.json().catch(() => null);
    if (!r.ok) throw new ApiError(r.status, data && data.error ? data.error.code : "", data && data.error ? data.error.message : r.statusText, data);
    return data;
  }

  /** The space's own packages (its requirements.txt, built into a package set). */
  packages(space) {
    return this.request("GET", `/spaces/${enc(space)}/packages`);
  }

  /** Builds the space's requirements.txt now. */
  buildPackages(space) {
    return this.request("POST", `/spaces/${enc(space)}/packages`);
  }

  /** The runtime of an image (none or "default": the runner image). */
  runtime(image) {
    return this.request("GET", "/runtime" + imageQuery(image));
  }

  functions(space) {
    return this.request("GET", `/spaces/${enc(space)}/functions`).then((d) => d.items);
  }

  fn(space, name) {
    return this.request("GET", `/spaces/${enc(space)}/functions/${enc(name)}`);
  }

  fnVersion(space, name, version) {
    return this.request("GET", `/spaces/${enc(space)}/functions/${enc(name)}/versions/${version}`);
  }

  publish(space, name, notebook, files, contract) {
    const body = { notebook, files };
    if (contract) body.contract = contract;
    return this.request("POST", `/spaces/${enc(space)}/functions/${enc(name)}/versions`, body);
  }

  invoke(space, name, version, parameters, environment) {
    const path = version ? `/versions/${version}/invoke` : "/invoke";
    const body = { parameters };
    if (environment) body.environment = environment;
    return this.request("POST", `/spaces/${enc(space)}/functions/${enc(name)}${path}`, body);
  }

  connections() {
    return this.request("GET", "/connections").then((d) => d.items);
  }

  /** The operator's connections: what a space's owner may declare a name as (`defined:<name>`). */
  definedConnections() {
    return this.request("GET", "/connections/defined").then((d) => d.items);
  }

  createConnection(body) {
    return this.request("POST", "/connections", body);
  }

  updateConnection(id, patch) {
    return this.request("PATCH", `/connections/${enc(id)}`, patch);
  }

  deleteConnection(id) {
    return this.request("DELETE", `/connections/${enc(id)}`);
  }

  spaceConnections(space) {
    return this.request("GET", `/spaces/${enc(space)}/connections`);
  }

  setSpaceConnections(space, body) {
    return this.request("PUT", `/spaces/${enc(space)}/connections`, body);
  }

  // A space's declared names (docs/project/plan-shared-spaces.md).
  spaceNames(space) {
    return this.request("GET", `/spaces/${enc(space)}/names`);
  }

  setSpaceNames(space, body) {
    return this.request("PUT", `/spaces/${enc(space)}/names`, body);
  }

  // A shared space's members.
  async members(space) {
    return (await this.request("GET", `/spaces/${enc(space)}/members`)).items;
  }

  putMember(space, principal, role) {
    return this.request("PUT", `/spaces/${enc(space)}/members/${enc(principal)}`, { role });
  }

  deleteMember(space, principal) {
    return this.request("DELETE", `/spaces/${enc(space)}/members/${enc(principal)}`);
  }

  transfer(space, to) {
    return this.request("POST", `/spaces/${enc(space)}/transfer`, { to });
  }

  deleteFunction(space, name) {
    return this.request("DELETE", `/spaces/${enc(space)}/functions/${enc(name)}`);
  }

  schedules(space) {
    return this.request("GET", `/spaces/${enc(space)}/schedules`).then((d) => d.items);
  }

  schedule(space, name) {
    return this.request("GET", `/spaces/${enc(space)}/schedules/${enc(name)}`);
  }

  createSchedule(space, body) {
    return this.request("POST", `/spaces/${enc(space)}/schedules`, body);
  }

  updateSchedule(space, name, body) {
    return this.request("PATCH", `/spaces/${enc(space)}/schedules/${enc(name)}`, body);
  }

  pauseSchedule(space, name, reason) {
    return this.request("POST", `/spaces/${enc(space)}/schedules/${enc(name)}/pause`, { reason });
  }

  resumeSchedule(space, name) {
    return this.request("POST", `/spaces/${enc(space)}/schedules/${enc(name)}/resume`);
  }

  fireSchedule(space, name) {
    return this.request("POST", `/spaces/${enc(space)}/schedules/${enc(name)}/fire`);
  }

  deleteSchedule(space, name) {
    return this.request("DELETE", `/spaces/${enc(space)}/schedules/${enc(name)}`);
  }

  scheduleFires(space, name, limit = 50) {
    return this.request("GET", `/spaces/${enc(space)}/schedules/${enc(name)}/fires?limit=${limit}`).then((d) => d.items);
  }

  result(space, id) {
    return this.request("GET", `/spaces/${enc(space)}/runs/${enc(id)}/result`);
  }

  eventsUrl(space, id) {
    return this.url(`/spaces/${enc(space)}/runs/${enc(id)}/events`);
  }

  fileUrl(space, path) {
    return this.url(`/spaces/${enc(space)}/files/${encodePath(path)}`);
  }

  async fileBytes(space, path) {
    const r = await send(this.fileUrl(space, path));
    if (!r.ok) throw new ApiError(r.status, "", `cannot open ${path}`, null);
    return new Uint8Array(await r.arrayBuffer());
  }

  runs(space) {
    return this.request("GET", `/spaces/${enc(space)}/runs?limit=30`).then((d) => d.items);
  }

  run(space, id) {
    return this.request("GET", `/spaces/${enc(space)}/runs/${enc(id)}`);
  }

  startRun(space, notebook, parameters, readOnly, environment) {
    const body = { notebook };
    if (parameters) body.parameters = parameters;
    if (readOnly) body.space = "read-only";
    if (environment) body.environment = environment;
    return this.request("POST", `/spaces/${enc(space)}/runs`, body);
  }

  cancelRun(space, id, reason) {
    return this.request("POST", `/spaces/${enc(space)}/runs/${enc(id)}/cancel`, reason ? { reason } : undefined);
  }

  artifacts(space, id) {
    return this.request("GET", `/spaces/${enc(space)}/runs/${enc(id)}/artifacts`).then((d) => d.items);
  }

  runUrl(space, id, rest) {
    return this.url(`/spaces/${enc(space)}/runs/${enc(id)}${rest}`);
  }

  /** An artifact's bytes. */
  async artifactBytes(space, id, path) {
    const r = await send(this.runUrl(space, id, "/artifacts/" + encodePath(path)));
    if (!r.ok) throw new ApiError(r.status, "", `cannot open ${path}`, null);
    return new Uint8Array(await r.arrayBuffer());
  }
}

/** ?image=<name> for a catalog image other than default ("" otherwise). */
export function imageQuery(image) {
  return image && image !== "default" ? `?image=${encodeURIComponent(image)}` : "";
}
