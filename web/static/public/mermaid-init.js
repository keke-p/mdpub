// Renders <pre class="mermaid"> blocks with the bundled mermaid.js.
(function () {
  "use strict";
  var dark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  var initialized = false;
  function render(root) {
    if (!window.mermaid) return;
    if (!initialized) {
      window.mermaid.initialize({ startOnLoad: false, securityLevel: "strict", theme: dark ? "dark" : "default" });
      initialized = true;
    }
    var nodes = Array.prototype.slice.call(root.querySelectorAll("pre.mermaid:not([data-processed])"));
    if (nodes.length) {
      window.mermaid.run({ nodes: nodes }).catch(function (e) { console.error(e); });
    }
  }
  window.mdpubRenderMermaid = render;
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { render(document); });
  } else {
    render(document);
  }
})();
