// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0
//
// Previews of files the editor doesn't open: images, PDFs, workbooks
// (.xlsx) and decks (.pptx), from bytes the UI has already fetched. The
// browser never navigates to a file's URL (files and artifacts are served
// as attachments), so a file can't run as a page on the UI's origin:
// - images are shown as data: images (an SVG's scripts don't run there);
// - a PDF goes to the browser's own PDF viewer in a frame, from a blob: URL
//   whose type the UI sets to application/pdf, after checking the bytes
//   start like a PDF;
// - workbooks and decks are zip archives of XML: read here (zip.js) and
//   shown as text, never as HTML.
// Everything is capped: the file's size before it is fetched, each part
// after it is inflated, and the rows, columns and slides shown.

import { el } from "./dom.js";
import { ZipError, zipEntries, zipRead, zipText } from "./zip.js";

/** The largest file previewed (it is fetched whole). */
export const MAX_BINARY_PREVIEW_BYTES = 25 * 1024 * 1024;
export const MAX_SHEET_ROWS = 200;
export const MAX_SHEET_COLS = 40;
export const MAX_SLIDES = 100;
const MAX_XML_BYTES = 8 * 1024 * 1024; // one worksheet, slide or other part, inflated
const MAX_STRINGS_BYTES = 16 * 1024 * 1024; // a workbook's shared strings, inflated
const MAX_IMAGE_BYTES = 5 * 1024 * 1024; // one picture in a deck
const MAX_IMAGES_BYTES = 40 * 1024 * 1024; // all of a deck's pictures

const IMAGE_TYPES = {
  png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp", bmp: "image/bmp", svg: "image/svg+xml",
};

function ext(path) {
  const base = path.split("/").pop();
  const i = base.lastIndexOf(".");
  return i > 0 ? base.slice(i + 1).toLowerCase() : "";
}

/** "image", "pdf", "sheet" or "slides" for a file previewed here, else "". */
export function previewKind(path) {
  const e = ext(path);
  if (IMAGE_TYPES[e]) return "image";
  if (e === "pdf") return "pdf";
  if (e === "xlsx" || e === "xlsm") return "sheet";
  if (e === "pptx") return "slides";
  return "";
}

/**
 * Renders a preview of bytes (the file at path): {node, dispose()}. dispose
 * releases what the preview holds (a PDF's blob: URL).
 */
export async function renderPreview(bytes, path) {
  const none = () => {};
  try {
    switch (previewKind(path)) {
      case "image":
        return { node: el("div", { class: "preview-image" }, el("img", { src: await dataUrl(bytes, IMAGE_TYPES[ext(path)]), alt: path.split("/").pop() })), dispose: none };
      case "pdf":
        return renderPdf(bytes);
      case "sheet":
        return { node: await renderWorkbook(bytes), dispose: none };
      case "slides":
        return { node: await renderDeck(bytes), dispose: none };
      default:
        return { node: el("p", { class: "muted" }, "No preview for this kind of file. Use Download."), dispose: none };
    }
  } catch (e) {
    const why = e instanceof ZipError || e instanceof PreviewError ? e.message : "it couldn't be read";
    return { node: el("p", { class: "message bad" }, `No preview: ${why}. Use Download.`), dispose: none };
  }
}

class PreviewError extends Error {}

function dataUrl(bytes, type) {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(r.result);
    r.onerror = () => reject(r.error);
    r.readAsDataURL(new Blob([bytes], { type }));
  });
}

// ---------- PDF ----------

function renderPdf(bytes) {
  // A PDF starts with %PDF- (within its first KB, by the spec's leniency).
  const head = new TextDecoder("latin1").decode(bytes.subarray(0, 1024));
  if (!head.includes("%PDF-")) throw new PreviewError("this isn't a PDF file");
  const url = URL.createObjectURL(new Blob([bytes], { type: "application/pdf" }));
  const node = el(
    "div",
    { class: "preview-pdf" },
    el("p", { class: "muted" }, "Shown by your browser's PDF viewer. Nothing below? Use Download."),
    el("iframe", { src: url, title: "PDF preview", referrerpolicy: "no-referrer" }),
  );
  return { node, dispose: () => URL.revokeObjectURL(url) };
}

// ---------- XML in a zip ----------

function parseXml(text) {
  const doc = new DOMParser().parseFromString(text, "application/xml");
  if (doc.getElementsByTagName("parsererror").length) throw new PreviewError("a part of the file is damaged");
  return doc;
}

// Office XML uses namespaces; elements are matched by their local names.
const all = (node, name) => Array.from(node.getElementsByTagNameNS("*", name));
const first = (node, name) => node.getElementsByTagNameNS("*", name)[0] || null;
const kids = (node, name) => Array.from(node.children).filter((c) => c.localName === name);

/** A prefixed attribute by local name (r:id, r:embed). */
function relAttr(node, local) {
  for (const a of node.attributes) if (a.prefix && a.localName === local) return a.value;
  return null;
}

class Package {
  constructor(bytes) {
    this.bytes = bytes;
    this.entries = zipEntries(bytes);
  }

  async xml(name, max = MAX_XML_BYTES) {
    const t = await zipText(this.bytes, this.entries, name, max);
    if (!t) return null;
    if (t.truncated) throw new PreviewError(`${name} is too large to preview`);
    return parseXml(t.text);
  }

  async text(name, max) {
    return zipText(this.bytes, this.entries, name, max);
  }

  async raw(name, max) {
    const entry = this.entries.get(name);
    if (!entry || entry.size > max) return null;
    return (await zipRead(this.bytes, entry, max)).bytes;
  }

  /** A part's relationships: Map id -> {type, path} (internal targets only). */
  async rels(part) {
    const dir = part.slice(0, part.lastIndexOf("/") + 1);
    const doc = await this.xml(`${dir}_rels/${part.slice(dir.length)}.rels`);
    const out = new Map();
    if (!doc) return out;
    for (const r of all(doc, "Relationship")) {
      if (r.getAttribute("TargetMode") === "External") continue;
      out.set(r.getAttribute("Id"), { type: r.getAttribute("Type") || "", path: resolve(dir, r.getAttribute("Target") || "") });
    }
    return out;
  }

  /** The main part (xl/workbook.xml, ppt/presentation.xml), from the package's relationships. */
  async main(fallback) {
    const rels = await this.rels("");
    for (const r of rels.values()) if (r.type.endsWith("/officeDocument")) return r.path;
    return fallback;
  }
}

function resolve(dir, target) {
  const parts = (target.startsWith("/") ? target.slice(1) : dir + target).split("/");
  const out = [];
  for (const p of parts) {
    if (p === "..") out.pop();
    else if (p !== "." && p !== "") out.push(p);
  }
  return out.join("/");
}

// ---------- workbooks ----------

// Built-in number formats that are dates or times.
const DATE_FORMATS = new Set([14, 15, 16, 17, 18, 19, 20, 21, 22, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 45, 46, 47, 50, 51, 52, 53, 54, 55, 56, 57, 58]);

function isDateFormat(code) {
  // Drop quoted text, escapes and [colours]/[conditions]; dates have d, m, y, h or s left.
  const bare = code.replace(/"[^"]*"/g, "").replace(/\\./g, "").replace(/\[[^\]]*\]/g, "");
  return /[dmyhs]/i.test(bare) && !/^general$/i.test(bare.trim());
}

function columnIndex(letters) {
  let n = 0;
  for (const c of letters) n = n * 26 + (c.charCodeAt(0) - 64);
  return n - 1;
}

function columnName(i) {
  let s = "";
  for (i += 1; i > 0; i = Math.floor((i - 1) / 26)) s = String.fromCharCode(65 + ((i - 1) % 26)) + s;
  return s;
}

function formatNumber(v) {
  const n = Number(v);
  return Number.isFinite(n) ? String(Number(n.toPrecision(12))) : v;
}

/** A date serial (days since 1899-12-30, or 1904-01-01) as ISO text. */
function formatDate(v, date1904) {
  const n = Number(v);
  if (!Number.isFinite(n)) return v;
  const epoch = date1904 ? Date.UTC(1904, 0, 1) : Date.UTC(1899, 11, 30);
  const iso = new Date(epoch + Math.round(n * 86400000)).toISOString(); // YYYY-MM-DDTHH:MM:SS.sssZ
  const time = iso.slice(11, 19);
  if (n >= 0 && n < 1) return time; // a time of day
  return time === "00:00:00" ? iso.slice(0, 10) : `${iso.slice(0, 10)} ${time}`;
}

/** Text of a shared or inline string (<si>, <is>): its runs, without phonetic hints. */
function stringText(node) {
  let s = "";
  for (const t of all(node, "t")) if (!(t.parentElement && t.parentElement.localName === "rPh")) s += t.textContent;
  return s;
}

async function renderWorkbook(bytes) {
  const pkg = new Package(bytes);
  const main = await pkg.main("xl/workbook.xml");
  const wb = await pkg.xml(main);
  if (!wb) throw new PreviewError("this isn't an Excel workbook");
  const rels = await pkg.rels(main);
  const pr = first(wb, "workbookPr");
  const date1904 = pr ? ["1", "true"].includes(pr.getAttribute("date1904")) : false;
  const sheets = all(wb, "sheet").map((s) => {
    const rel = rels.get(relAttr(s, "id"));
    return { name: s.getAttribute("name") || "?", state: s.getAttribute("state") || "visible", path: rel ? rel.path : "", chart: rel ? rel.type.endsWith("/chartsheet") : false };
  });
  if (!sheets.length) throw new PreviewError("the workbook has no sheets");

  // Shared strings and cell styles, for every sheet.
  let strings = [];
  let stringsCut = false;
  for (const r of rels.values()) {
    if (!r.type.endsWith("/sharedStrings")) continue;
    const t = await pkg.text(r.path, MAX_STRINGS_BYTES);
    if (!t) break;
    let text = t.text;
    if (t.truncated) {
      // Keep the strings read whole; later ones show as "…".
      const m = text.match(/^[\s\S]*<\/(?:[\w.-]+:)?si>/);
      const root = text.match(/<([\w.-]+:)?sst[\s>]/);
      text = (m ? m[0] : "") + `</${root && root[1] ? root[1] : ""}sst>`;
      stringsCut = true;
    }
    strings = all(parseXml(text), "si").map(stringText);
  }
  let dateStyles = [];
  for (const r of rels.values()) {
    if (!r.type.endsWith("/styles")) continue;
    const st = await pkg.xml(r.path);
    if (!st) break;
    const custom = new Map(all(st, "numFmt").map((f) => [Number(f.getAttribute("numFmtId")), f.getAttribute("formatCode") || ""]));
    const xfs = first(st, "cellXfs");
    dateStyles = xfs
      ? kids(xfs, "xf").map((xf) => {
          const id = Number(xf.getAttribute("numFmtId") || 0);
          return custom.has(id) ? isDateFormat(custom.get(id)) : DATE_FORMATS.has(id);
        })
      : [];
  }

  const value = (c) => {
    const t = c.getAttribute("t") || "n";
    const v = first(c, "v");
    const f = first(c, "f");
    if (t === "inlineStr") {
      const is = first(c, "is");
      return { text: is ? stringText(is) : "" };
    }
    if (!v || (v.textContent === "" && t !== "str")) return f ? { text: `=${f.textContent}`, cls: "formula" } : null;
    const raw = v.textContent;
    if (t === "s") {
      const i = Number(raw);
      return { text: i < strings.length ? strings[i] : stringsCut ? "…" : "" };
    }
    if (t === "b") return { text: raw === "1" ? "TRUE" : "FALSE", cls: "num" };
    if (t === "e") return { text: raw, cls: "error" };
    if (t === "str") return { text: raw };
    if (t === "d") return { text: raw, cls: "num" };
    return { text: dateStyles[Number(c.getAttribute("s") || 0)] ? formatDate(raw, date1904) : formatNumber(raw), cls: "num" };
  };

  async function sheetTable(sheet) {
    if (sheet.chart) return el("p", { class: "muted" }, "A chart sheet: no preview.");
    const t = await pkg.text(sheet.path, MAX_XML_BYTES);
    if (!t) return el("p", { class: "message bad" }, "This sheet is missing from the file.");
    // Only the first rows are shown: cut the XML after them (and after
    // what was inflated), closing what is still open.
    let text = t.text;
    let cut = t.truncated;
    const ends = /<\/(?:[\w.-]+:)?row>/g;
    let at = -1;
    let more = false; // rows after the last one shown
    for (let n = 0, m; (m = ends.exec(text)); n++) {
      if (n === MAX_SHEET_ROWS) {
        more = true;
        break;
      }
      at = m.index + m[0].length;
    }
    if (at >= 0 && (t.truncated || more)) {
      const data = text.match(/<([\w.-]+:)?sheetData[\s>]/);
      const root = text.match(/<([\w.-]+:)?worksheet[\s>]/);
      text = text.slice(0, at) + `</${data && data[1] ? data[1] : ""}sheetData></${root && root[1] ? root[1] : ""}worksheet>`;
      cut = true;
    } else if (t.truncated) {
      throw new PreviewError("the sheet is too large to preview");
    }
    const doc = parseXml(text);
    const dim = first(doc, "dimension");
    const lastRow = dim ? Number(((dim.getAttribute("ref") || "").split(":").pop().match(/\d+$/) || ["0"])[0]) : 0;
    const rows = [];
    let maxCol = -1;
    let wideCut = false;
    let rowNo = 0;
    for (const row of all(doc, "row").slice(0, MAX_SHEET_ROWS)) {
      rowNo = Number(row.getAttribute("r")) || rowNo + 1;
      const cells = new Map();
      let col = -1;
      for (const c of kids(row, "c")) {
        const ref = (c.getAttribute("r") || "").match(/^([A-Z]+)\d*$/);
        col = ref ? columnIndex(ref[1]) : col + 1;
        if (col >= MAX_SHEET_COLS) {
          wideCut = true;
          continue;
        }
        const v = value(c);
        if (!v) continue;
        cells.set(col, v);
        maxCol = Math.max(maxCol, col);
      }
      rows.push({ n: rowNo, cells });
    }
    if (!rows.length || maxCol < 0) return el("p", { class: "muted" }, "This sheet is empty.");
    const cols = Array.from({ length: maxCol + 1 }, (_, i) => i);
    const table = el(
      "table",
      { class: "data sheet" },
      el("thead", {}, el("tr", {}, el("th", { class: "rowno" }, ""), cols.map((i) => el("th", {}, columnName(i))))),
      el("tbody", {}, rows.map((r) => el("tr", {}, el("th", { class: "rowno" }, String(r.n)), cols.map((i) => {
        const v = r.cells.get(i);
        return el("td", { class: v && v.cls ? v.cls : null }, v ? v.text : "");
      })))),
    );
    const notes = [];
    if (cut) notes.push(lastRow > rowNo ? `Showing rows up to ${rowNo} of ${lastRow}.` : `Showing the first ${rows.length} rows.`);
    else notes.push(`${rows.length} rows.`);
    if (wideCut) notes.push(`Only the first ${MAX_SHEET_COLS} columns (to ${columnName(MAX_SHEET_COLS - 1)}).`);
    notes.push("Values as last calculated; formulas never calculated show as =….");
    return el("div", {}, el("p", { class: "muted" }, notes.join(" ")), el("div", { class: "table-wrap" }, table));
  }

  const shown = el("div", {});
  const pick = el("select", { "aria-label": "Sheet" }, sheets.map((s, i) => el("option", { value: String(i) }, s.name + (s.state !== "visible" ? " (hidden)" : ""))));
  const show = async () => {
    const sheet = sheets[Number(pick.value)];
    shown.replaceChildren(el("p", { class: "muted" }, "Loading…"));
    let node;
    try {
      node = await sheetTable(sheet);
    } catch (e) {
      node = el("p", { class: "message bad" }, e instanceof PreviewError || e instanceof ZipError ? `No preview: ${e.message}.` : "No preview: the sheet couldn't be read.");
    }
    shown.replaceChildren(node);
  };
  pick.addEventListener("change", show);
  const firstVisible = sheets.findIndex((s) => s.state === "visible");
  pick.value = String(Math.max(0, firstVisible));
  await show();
  return el(
    "div",
    { class: "preview-sheet" },
    el("div", { class: "actions" }, el("label", {}, "Sheet ", pick), el("span", { class: "muted" }, `${sheets.length} sheet${sheets.length === 1 ? "" : "s"}`)),
    shown,
  );
}

// ---------- decks ----------

/** A paragraph's text (<a:p>): its runs, fields and line breaks. */
function paragraphText(p) {
  let s = "";
  for (const c of p.children) {
    if (c.localName === "r" || c.localName === "fld") s += Array.from(c.children).filter((x) => x.localName === "t").map((x) => x.textContent).join("");
    else if (c.localName === "br") s += "\n";
  }
  return s;
}

async function renderDeck(bytes) {
  const pkg = new Package(bytes);
  const main = await pkg.main("ppt/presentation.xml");
  const pres = await pkg.xml(main);
  if (!pres) throw new PreviewError("this isn't a PowerPoint deck");
  const rels = await pkg.rels(main);
  const slides = all(pres, "sldId").map((s) => rels.get(relAttr(s, "id"))).filter(Boolean).map((r) => r.path);
  const images = new Map(); // path -> data URL or null
  let imageBytes = 0;

  async function picture(path) {
    if (images.has(path)) return images.get(path);
    const type = IMAGE_TYPES[ext(path)];
    let url = null;
    const entry = pkg.entries.get(path);
    if (type && entry && entry.size <= MAX_IMAGE_BYTES && imageBytes + entry.size <= MAX_IMAGES_BYTES) {
      const b = await pkg.raw(path, MAX_IMAGE_BYTES);
      if (b) {
        imageBytes += b.length;
        url = await dataUrl(b, type);
      }
    }
    images.set(path, url);
    return url;
  }

  async function shapes(container, slideRels, out) {
    for (const node of container.children) {
      switch (node.localName) {
        case "sp": {
          const ph = first(node, "ph");
          const type = ph ? ph.getAttribute("type") || "body" : "";
          const body = first(node, "txBody");
          if (!body) break;
          const paras = kids(body, "p").map((p) => {
            const pPr = kids(p, "pPr")[0];
            return { text: paragraphText(p), level: pPr ? Number(pPr.getAttribute("lvl") || 0) : 0 };
          }).filter((p) => p.text.trim() !== "");
          if (!paras.length) break;
          if (type === "title" || type === "ctrTitle") out.push(el("h3", {}, paras.map((p) => p.text).join(" ")));
          else if (type === "body" || type === "obj" || paras.length > 1) {
            out.push(el("ul", {}, paras.map((p) => el("li", { class: `lvl${Math.min(p.level, 4)}` }, p.text))));
          } else out.push(el("p", { class: type === "subTitle" ? "subtitle" : "" }, paras[0].text));
          break;
        }
        case "pic": {
          const blip = first(node, "blip");
          const rel = blip ? slideRels.get(relAttr(blip, "embed")) : null;
          if (!rel) break;
          const url = await picture(rel.path);
          const name = rel.path.split("/").pop();
          out.push(url ? el("img", { src: url, alt: name, class: "slide-img" }) : el("p", { class: "muted" }, `[picture ${name}: not previewed]`));
          break;
        }
        case "graphicFrame": {
          const tbl = first(node, "tbl");
          if (tbl) {
            out.push(el("div", { class: "table-wrap" }, el("table", { class: "data" }, el("tbody", {}, all(tbl, "tr").slice(0, 30).map((tr) =>
              el("tr", {}, kids(tr, "tc").slice(0, 15).map((tc) => el("td", {}, all(tc, "p").map(paragraphText).join("\n")))))))));
          } else out.push(el("p", { class: "muted" }, first(node, "chart") ? "[chart]" : "[diagram or other object]"));
          break;
        }
        case "grpSp":
          await shapes(node, slideRels, out);
          break;
        case "AlternateContent": {
          const pickOne = kids(node, "Fallback")[0] || kids(node, "Choice")[0];
          if (pickOne) await shapes(pickOne, slideRels, out);
          break;
        }
        default:
      }
    }
  }

  const list = el("div", { class: "slides" });
  for (const [i, path] of slides.slice(0, MAX_SLIDES).entries()) {
    const card = el("section", { class: "slide-card" }, el("div", { class: "slide-no muted" }, `Slide ${i + 1}`));
    try {
      const doc = await pkg.xml(path);
      const tree = doc ? first(doc, "spTree") : null;
      const out = [];
      if (tree) await shapes(tree, await pkg.rels(path), out);
      card.append(...(out.length ? out : [el("p", { class: "muted" }, "No text or pictures.")]));
    } catch (e) {
      card.append(el("p", { class: "message bad" }, e instanceof PreviewError || e instanceof ZipError ? e.message : "This slide couldn't be read."));
    }
    list.append(card);
  }
  const notes = [`${slides.length} slide${slides.length === 1 ? "" : "s"}.`];
  if (slides.length > MAX_SLIDES) notes.push(`Showing the first ${MAX_SLIDES}.`);
  notes.push("An outline of each slide's text and pictures, not how it looks: download it to see the slides.");
  return el("div", { class: "preview-slides" }, el("p", { class: "muted" }, notes.join(" ")), list);
}
