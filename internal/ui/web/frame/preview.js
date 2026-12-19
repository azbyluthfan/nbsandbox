// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0
//
// Runs in the preview frame (preview.html), never in the UI's page. The page
// posts {nbsPreview: "render", kind, text} once; the frame renders it and
// posts {nbsPreview: "height", height} as its size changes.
//   - markdown: marked (GitHub-flavoured), sanitized with DOMPurify (a
//     Markdown file's own HTML can't run scripts), then mermaid blocks drawn
//     with Mermaid (loaded only when there is one), in its strict mode;
//   - html: the document written as it is, its scripts included: the frame's
//     sandbox and policy (no network, a unique origin) are what contain it.
// Links and images that point elsewhere don't load: the frame has no network.
(function () {
  "use strict";
  var resize = null, mutations = null, last = -1;

  function report() {
    var h = Math.ceil(Math.max(document.documentElement.scrollHeight, document.body ? document.body.scrollHeight : 0));
    if (h === last) return;
    last = h;
    parent.postMessage({ nbsPreview: "height", height: h }, "*");
  }

  // The height changes as the content lays out, often after scripts run
  // (a chart is drawn after load): watch the root and the body for size
  // changes, the tree for changes, and report again once loaded.
  function watch() {
    if (resize) resize.disconnect();
    if (mutations) mutations.disconnect();
    last = -1;
    resize = new ResizeObserver(report);
    resize.observe(document.documentElement);
    if (document.body) resize.observe(document.body);
    mutations = new MutationObserver(report);
    mutations.observe(document.documentElement, { childList: true, subtree: true, attributes: true });
    window.addEventListener("load", report);
    report();
  }

  function loadMermaid() {
    return new Promise(function (resolve, reject) {
      if (window.nbsMermaid) return resolve(window.nbsMermaid.mermaid);
      var s = document.createElement("script");
      s.src = "../vendor/mermaid.js";
      s.onload = function () { resolve(window.nbsMermaid.mermaid); };
      s.onerror = function () { reject(new Error("Mermaid couldn't be loaded")); };
      document.head.appendChild(s);
    });
  }

  function renderMarkdown(text) {
    var v = window.nbsPreviewVendor;
    var html = v.DOMPurify.sanitize(v.marked.parse(text, { gfm: true }), { USE_PROFILES: { html: true } });
    var main = document.createElement("main");
    main.className = "md";
    main.innerHTML = html;
    document.body.appendChild(main);
    var blocks = main.querySelectorAll("pre > code.language-mermaid");
    watch();
    if (blocks.length === 0) return;
    var nodes = [];
    blocks.forEach(function (code) {
      var div = document.createElement("div");
      div.className = "mermaid";
      div.textContent = code.textContent;
      code.parentNode.replaceWith(div);
      nodes.push(div);
    });
    loadMermaid().then(function (mermaid) {
      mermaid.initialize({ startOnLoad: false, securityLevel: "strict" });
      return mermaid.run({ nodes: nodes, suppressErrors: true });
    }).catch(function (e) {
      nodes.forEach(function (n) {
        var p = document.createElement("p");
        p.className = "diagram-error";
        p.textContent = "Diagram not drawn: " + (e && e.message ? e.message : e);
        n.appendChild(p);
      });
    });
  }

  function renderHTML(text) {
    // The same global survives document.open, so this script goes on to
    // watch the new document's size.
    document.open();
    document.write(text);
    document.close();
    watch();
  }

  window.addEventListener("message", function onMessage(e) {
    if (e.source !== parent || !e.data || e.data.nbsPreview !== "render") return;
    window.removeEventListener("message", onMessage);
    if (e.data.kind === "html") renderHTML(String(e.data.text));
    else renderMarkdown(String(e.data.text));
  });
  parent.postMessage({ nbsPreview: "ready" }, "*");
})();
