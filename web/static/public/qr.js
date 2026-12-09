// Adds a QR-code button after each link in the article body. Clicking it opens
// a dialog with a QR code for the link (rendered in the browser on a canvas,
// resizable in place, downloadable as PNG). The QR library is loaded on first
// use only, so pages whose readers never click pay nothing for it.
(function () {
  "use strict";

  var MIN = 128, MAX = 1024, STEP = 32, DEFAULT = 256, NUM_MIN = 64, NUM_MAX = 2048;
  var STORAGE_KEY = "mdpub.qrSize";
  var ICON = '<svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" fill="currentColor">' +
    '<path d="M1 1h6v6H1zm1.5 1.5v3h3v-3zM9 1h6v6H9zm1.5 1.5v3h3v-3zM1 9h6v6H1zm1.5 1.5v3h3v-3z"/>' +
    '<path d="M3 3h2v2H3zm8 0h2v2h-2zM3 11h2v2H3zm6-2h2v2H9zm2 2h2v2h-2zm2-2h2v2h-2zm0 4h2v2h-2zm-4 0h2v2H9z"/></svg>';

  // ?v=<asset version> of this script, reused for the lazily loaded library.
  var me = document.currentScript;
  var query = me && me.src.indexOf("?") >= 0 ? me.src.slice(me.src.indexOf("?")) : "";
  var LIB = "/_assets/vendor/qrcode-generator/qrcode.js" + query;

  var libPromise = null;
  function loadLib() {
    if (window.qrcode) return Promise.resolve(window.qrcode);
    if (!libPromise) {
      libPromise = new Promise(function (resolve, reject) {
        var s = document.createElement("script");
        s.src = LIB;
        s.onload = function () {
          if (!window.qrcode) { reject(new Error("qrcode not defined")); return; }
          window.qrcode.stringToBytes = window.qrcode.stringToBytesFuncs["UTF-8"];
          resolve(window.qrcode);
        };
        s.onerror = function () { libPromise = null; reject(new Error("failed to load " + LIB)); };
        document.head.appendChild(s);
      });
    }
    return libPromise;
  }

  function clamp(n, lo, hi) {
    n = Math.round(Number(n));
    if (!(n >= lo)) return lo;
    return n > hi ? hi : n;
  }
  function savedSize() {
    var n = 0;
    try { n = parseInt(localStorage.getItem(STORAGE_KEY), 10); } catch (e) { /* storage disabled */ }
    return n >= NUM_MIN && n <= NUM_MAX ? n : DEFAULT;
  }
  function saveSize(n) {
    try { localStorage.setItem(STORAGE_KEY, String(n)); } catch (e) { /* storage disabled */ }
  }

  // Draws the code with whole-pixel modules (equal widths scan better) and a
  // 4-module quiet zone, centred on a size×size white canvas.
  function draw(canvas, qr, size) {
    var count = qr.getModuleCount();
    var modules = count + 8;
    if (size < modules) size = modules;
    var scale = Math.floor(size / modules);
    var off = Math.floor((size - modules * scale) / 2) + 4 * scale;
    canvas.width = canvas.height = size;
    var ctx = canvas.getContext("2d");
    ctx.fillStyle = "#fff";
    ctx.fillRect(0, 0, size, size);
    ctx.fillStyle = "#000";
    for (var r = 0; r < count; r++) {
      for (var c = 0; c < count; c++) {
        if (qr.isDark(r, c)) ctx.fillRect(off + c * scale, off + r * scale, scale, scale);
      }
    }
  }

  function filename(url, size) {
    var name = url.replace(/^https?:\/\//, "").replace(/[^A-Za-z0-9_-]+/g, "-").replace(/^-+|-+$/g, "");
    return "qr-" + (name.slice(0, 80) || "link") + "-" + size + ".png";
  }

  var dialog = null;
  function buildDialog() {
    var d = document.createElement("dialog");
    d.className = "qr-dialog";
    d.setAttribute("aria-label", "QRコード");
    d.innerHTML =
      '<div class="qr-head"><strong>QRコード</strong>' +
      '<button type="button" class="qr-close" aria-label="閉じる" title="閉じる (Esc)">×</button></div>' +
      '<div class="qr-url"></div>' +
      '<div class="qr-stage"><canvas class="qr-canvas" role="img"></canvas></div>' +
      '<p class="qr-error" hidden></p>' +
      '<div class="qr-controls">' +
      '<label class="qr-size-label">サイズ <input type="range" class="qr-range" min="' + MIN + '" max="' + MAX + '" step="' + STEP + '"></label>' +
      '<span class="qr-size-num"><input type="number" class="qr-number" min="' + NUM_MIN + '" max="' + NUM_MAX + '" step="' + STEP + '" aria-label="サイズ（px）"> px</span>' +
      '</div>' +
      '<div class="qr-actions">' +
      '<button type="button" class="qr-copy">URLをコピー</button>' +
      '<button type="button" class="qr-download qr-primary">PNGをダウンロード</button>' +
      '</div>';
    document.body.appendChild(d);

    var canvas = d.querySelector(".qr-canvas");
    var range = d.querySelector(".qr-range");
    var number = d.querySelector(".qr-number");
    var errorEl = d.querySelector(".qr-error");
    var copyBtn = d.querySelector(".qr-copy");
    var qr = null, size = DEFAULT;

    function setSize(n) {
      size = clamp(n, NUM_MIN, NUM_MAX);
      range.value = size;
      if (document.activeElement !== number) number.value = size;
      canvas.style.width = size + "px";
      saveSize(size);
      if (qr) draw(canvas, qr, size);
    }
    range.addEventListener("input", function () { setSize(range.value); });
    number.addEventListener("change", function () { setSize(number.value); number.value = size; });
    number.addEventListener("keydown", function (e) {
      if (e.key === "Enter") { e.preventDefault(); setSize(number.value); number.value = size; }
    });
    d.querySelector(".qr-close").addEventListener("click", function () { d.close(); });
    d.addEventListener("click", function (e) {
      if (e.target !== d) return;
      var r = d.getBoundingClientRect();
      if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) d.close();
    });
    copyBtn.addEventListener("click", function () {
      var url = d.dataset.url;
      var p = navigator.clipboard ? navigator.clipboard.writeText(url) : Promise.reject(new Error("no clipboard"));
      p.then(function () { copyBtn.textContent = "コピーしました"; },
        function () { window.prompt("URLをコピーしてください", url); });
      setTimeout(function () { copyBtn.textContent = "URLをコピー"; }, 1500);
    });
    d.querySelector(".qr-download").addEventListener("click", function () {
      if (!qr) return;
      canvas.toBlob(function (blob) {
        if (!blob) return;
        var a = document.createElement("a");
        a.href = URL.createObjectURL(blob);
        a.download = filename(d.dataset.url, canvas.width);
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(function () { URL.revokeObjectURL(a.href); }, 10000);
      }, "image/png");
    });

    d.mdpubOpen = function (url) {
      d.dataset.url = url;
      d.querySelector(".qr-url").textContent = url;
      canvas.setAttribute("aria-label", "QRコード: " + url);
      errorEl.hidden = true;
      canvas.hidden = false;
      qr = null;
      setSize(savedSize());
      if (!d.open) d.showModal();
      range.focus();
      loadLib().then(function (lib) {
        if (d.dataset.url !== url) return; // reopened for another link meanwhile
        var code = lib(0, "M");
        code.addData(url, "Byte");
        code.make();
        qr = code;
        draw(canvas, qr, size);
      }).catch(function (e) {
        console.error(e);
        canvas.hidden = true;
        errorEl.hidden = false;
        errorEl.textContent = "QRコードを生成できませんでした（URLが長すぎる可能性があります）";
      });
    };
    return d;
  }

  function open(url) {
    if (!dialog) dialog = buildDialog();
    dialog.mdpubOpen(url);
  }

  // Links worth a QR code: real http(s) links with visible text. Skips in-page
  // anchors (footnotes, #section), mailto:/tel:, image-only links, links in
  // code, and SVG links inside Mermaid diagrams.
  function eligible(a) {
    if (!(a instanceof HTMLAnchorElement)) return false;
    var raw = a.getAttribute("href");
    if (!raw || raw.charAt(0) === "#") return false;
    if (a.protocol !== "http:" && a.protocol !== "https:") return false;
    if (!a.textContent.trim()) return false;
    if (a.closest("pre, code, .mermaid")) return false;
    return true;
  }

  function attach(root) {
    root.querySelectorAll("a[href]").forEach(function (a) {
      if (a.dataset.qrAttached || !eligible(a)) return;
      a.dataset.qrAttached = "1";
      var b = document.createElement("button");
      b.type = "button";
      b.className = "qr-btn";
      b.title = "QRコードを表示";
      b.setAttribute("aria-label", "QRコードを表示: " + a.href);
      b.innerHTML = ICON;
      b.addEventListener("click", function (e) {
        e.preventDefault();
        open(a.href);
      });
      a.insertAdjacentElement("afterend", b);
    });
  }

  function init() {
    document.querySelectorAll(".markdown-body").forEach(attach);
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init);
  else init();
})();
