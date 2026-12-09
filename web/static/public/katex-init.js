// Renders .math-inline / .math-display elements produced by mdpub with KaTeX.
(function () {
  "use strict";
  function render(root) {
    if (!window.katex) return;
    root.querySelectorAll(".math-inline, .math-display").forEach(function (el) {
      if (el.dataset.rendered) return;
      var tex = el.textContent;
      try {
        window.katex.render(tex, el, {
          displayMode: el.classList.contains("math-display"),
          throwOnError: false,
        });
        el.dataset.rendered = "1";
        el.setAttribute("data-tex", tex);
      } catch (e) {
        console.error(e);
      }
    });
  }
  window.mdpubRenderMath = render;
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { render(document); });
  } else {
    render(document);
  }
})();
