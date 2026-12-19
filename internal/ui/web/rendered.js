// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0
//
// Markdown and HTML files shown rendered, in the preview frame
// (frame/preview.html). The frame is served as a sandbox with a unique
// origin and no network (ui.go, framePolicy): its scripts run, so an HTML
// file's charts work, but nothing in it can reach this page, the API or any
// other site. This page posts the text in once the frame says it is ready,
// and sizes the frame to the height it reports, within bounds.

import { el } from "./dom.js";

const MIN_HEIGHT = 80;
const MAX_HEIGHT = 4000; // taller content scrolls inside the frame

/** "markdown" or "html" for a file shown rendered, else "". */
export function renderedKind(path) {
  const base = path.split("/").pop().toLowerCase();
  if (base.endsWith(".md") || base.endsWith(".markdown")) return "markdown";
  if (base.endsWith(".html") || base.endsWith(".htm")) return "html";
  return "";
}

/** The file's text rendered in the preview frame: {node, dispose()}. */
export function renderRendered(text, kind) {
  const frame = el("iframe", {
    class: "preview-frame",
    src: "frame/preview.html",
    sandbox: "allow-scripts",
    referrerpolicy: "no-referrer",
    title: kind === "html" ? "HTML preview" : "Markdown preview",
  });
  frame.style.height = `${MIN_HEIGHT * 3}px`;
  let sent = false;
  function onMessage(e) {
    if (e.source !== frame.contentWindow || !e.data || typeof e.data !== "object") return;
    if (e.data.nbsPreview === "ready" && !sent) {
      sent = true;
      frame.contentWindow.postMessage({ nbsPreview: "render", kind, text }, "*");
    } else if (e.data.nbsPreview === "height" && Number.isFinite(e.data.height)) {
      frame.style.height = `${Math.min(Math.max(Math.ceil(e.data.height) + 2, MIN_HEIGHT), MAX_HEIGHT)}px`;
    }
  }
  window.addEventListener("message", onMessage);
  const note = kind === "html"
    ? "Rendered in a sandbox: its scripts run, but it can't load anything from the network or reach nbsandbox."
    : "Rendered Markdown. Images and links to other files or sites don't load here.";
  const node = el("div", { class: "preview-rendered" }, el("p", { class: "muted" }, note), frame);
  return { node, dispose: () => window.removeEventListener("message", onMessage) };
}
