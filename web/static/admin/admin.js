// mdpub admin editor: Write/Preview tabs, image upload (paste / drop / picker),
// Ctrl+S save, unsaved-changes warning, Tab indentation and Markdown helpers.
(function () {
  "use strict";

  var csrf = document.body.dataset.csrf || "";
  var assetVersion = document.body.dataset.assetVersion || "";

  // Confirmation dialogs for destructive forms.
  document.querySelectorAll("form[data-confirm]").forEach(function (form) {
    form.addEventListener("submit", function (e) {
      if (!window.confirm(form.dataset.confirm)) e.preventDefault();
    });
  });


  // ---- QR codes: a button after every a[data-qr] opens a resizable popup ----
  var baseURL = document.body.dataset.baseUrl || "";
  var QR_MIN = 128, QR_MAX = 1024, QR_STEP = 32, QR_DEFAULT = 256;
  var QR_ICON = '<svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" fill="currentColor">' +
    '<path d="M1 1h6v6H1zm1.5 1.5v3h3v-3zM9 1h6v6H9zm1.5 1.5v3h3v-3zM1 9h6v6H1zm1.5 1.5v3h3v-3z"/>' +
    '<path d="M3 3h2v2H3zm8 0h2v2h-2zM3 11h2v2H3zm6-2h2v2H9zm2 2h2v2h-2zm2-2h2v2h-2zm0 4h2v2h-2zm-4 0h2v2H9z"/></svg>';
  var qrDialog = null;

  function qrSavedSize() {
    var n = parseInt(localStorage.getItem("mdpub.qrSize"), 10);
    return n >= QR_MIN && n <= QR_MAX ? n : QR_DEFAULT;
  }
  function qrSrc(path, size, download) {
    return "/_admin/qr?path=" + encodeURIComponent(path) + "&size=" + size + (download ? "&download=1" : "");
  }
  function buildQRDialog() {
    var d = document.createElement("dialog");
    d.className = "qr-dialog";
    d.innerHTML =
      '<div class="qr-head"><strong>QRコード</strong>' +
      '<button type="button" class="qr-close" aria-label="閉じる" title="閉じる (Esc)">×</button></div>' +
      '<div class="qr-url"></div>' +
      '<div class="qr-stage"><img class="qr-img" alt=""></div>' +
      '<div class="qr-controls">' +
      '<label class="qr-size-label">サイズ <input type="range" class="qr-range" min="' + QR_MIN + '" max="' + QR_MAX + '" step="' + QR_STEP + '"></label>' +
      '<span class="qr-size-num"><input type="number" class="qr-number" min="' + QR_MIN + '" max="' + QR_MAX + '" step="' + QR_STEP + '" aria-label="サイズ（px）"> px</span>' +
      '</div>' +
      '<div class="qr-actions">' +
      '<button type="button" class="qr-copy">URLをコピー</button>' +
      '<a class="qr-download qr-primary" href="#">PNGをダウンロード</a>' +
      '</div>';
    document.body.appendChild(d);
    var img = d.querySelector(".qr-img");
    var range = d.querySelector(".qr-range");
    var number = d.querySelector(".qr-number");
    var dl = d.querySelector(".qr-download");
    var copyBtn = d.querySelector(".qr-copy");
    var timer = 0;

    function setSize(n, immediate) {
      n = Math.round(Number(n));
      if (!(n >= QR_MIN)) n = QR_MIN;
      if (n > QR_MAX) n = QR_MAX;
      range.value = n;
      if (document.activeElement !== number) number.value = n;
      // Resize at once (pixelated upscale looks the same), then fetch a
      // crisp image at the exact size once the slider settles.
      img.style.width = n + "px";
      dl.href = qrSrc(d.dataset.path, n, true);
      localStorage.setItem("mdpub.qrSize", String(n));
      clearTimeout(timer);
      var load = function () { img.src = qrSrc(d.dataset.path, n, false); };
      if (immediate) load(); else timer = setTimeout(load, 150);
    }
    range.addEventListener("input", function () { setSize(range.value); });
    number.addEventListener("change", function () { setSize(number.value, true); number.value = Math.min(QR_MAX, Math.max(QR_MIN, Math.round(Number(number.value)) || QR_MIN)); });
    number.addEventListener("keydown", function (e) { if (e.key === "Enter") { e.preventDefault(); number.blur(); setSize(number.value, true); } });
    img.addEventListener("error", function () { d.querySelector(".qr-url").textContent = "QRコードを生成できませんでした"; });
    d.querySelector(".qr-close").addEventListener("click", function () { d.close(); });
    // Click on the backdrop (outside the dialog box) closes it.
    d.addEventListener("click", function (e) {
      if (e.target !== d) return;
      var r = d.getBoundingClientRect();
      if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) d.close();
    });
    copyBtn.addEventListener("click", function () {
      var url = d.dataset.url;
      (navigator.clipboard ? navigator.clipboard.writeText(url) : Promise.reject()).then(function () {
        copyBtn.textContent = "コピーしました";
      }, function () {
        window.prompt("URLをコピーしてください", url);
      });
      setTimeout(function () { copyBtn.textContent = "URLをコピー"; }, 1500);
    });
    d.mdpubOpen = function (path) {
      d.dataset.path = path;
      d.dataset.url = baseURL + path;
      d.querySelector(".qr-url").textContent = baseURL + path;
      img.alt = "QRコード: " + baseURL + path;
      img.removeAttribute("src");
      setSize(qrSavedSize(), true);
      d.showModal();
      range.focus();
    };
    return d;
  }
  function openQR(path) {
    if (!qrDialog) qrDialog = buildQRDialog();
    qrDialog.mdpubOpen(path);
  }
  function attachQR(a) {
    if (a.dataset.qrAttached) return;
    a.dataset.qrAttached = "1";
    var b = document.createElement("button");
    b.type = "button";
    b.className = "qr-btn";
    b.title = "QRコードを表示";
    b.setAttribute("aria-label", "QRコードを表示: " + baseURL + a.dataset.qr);
    b.innerHTML = QR_ICON;
    b.addEventListener("click", function (e) { e.preventDefault(); openQR(a.dataset.qr); });
    a.insertAdjacentElement("afterend", b);
  }
  document.querySelectorAll("a[data-qr]").forEach(attachQR);

  var form = document.getElementById("article-form");
  if (!form) return;
  var ta = document.getElementById("body");
  var fileInput = document.getElementById("file-input");
  var preview = document.querySelector('[data-panel="preview"]');
  var writePanel = document.querySelector('[data-panel="write"]');
  var statusEl = document.getElementById("save-status");
  var dirty = false;
  var saving = false;

  function setStatus(msg, isError) {
    statusEl.textContent = msg;
    statusEl.style.color = isError ? "var(--danger)" : "";
  }

  // ---- dirty tracking ----
  form.addEventListener("input", function () { dirty = true; setStatus("未保存の変更があります"); });
  form.addEventListener("change", function () { dirty = true; });
  window.addEventListener("beforeunload", function (e) {
    if (dirty) { e.preventDefault(); e.returnValue = ""; }
  });

  // ---- save (fetch; falls back to a normal POST without JS) ----
  form.addEventListener("submit", function (e) {
    e.preventDefault();
    save();
  });
  function save() {
    if (saving) return;
    if (ta.value.indexOf("![Uploading ") !== -1) {
      setStatus("画像のアップロード完了を待ってから保存してください", true);
      return;
    }
    if (!form.reportValidity()) return;
    saving = true;
    setStatus("保存中…");
    fetch(form.action, {
      method: "POST",
      body: new FormData(form),
      headers: { "Accept": "application/json", "X-CSRF-Token": csrf },
      credentials: "same-origin",
    }).then(function (res) {
      return res.json().catch(function () { return { error: "HTTP " + res.status }; });
    }).then(function (j) {
      saving = false;
      if (j.error) { setStatus(j.error, true); return; }
      dirty = false;
      if (j.created) { window.location.href = j.editURL + "?msg=created"; return; }
      setStatus(j.message || "保存しました");
      updatePublicLink(j.publicURL);
      updatePasswordField(j.hasPassword);
    }).catch(function (err) {
      saving = false;
      setStatus("保存に失敗しました: " + err.message, true);
    });
  }
  // ---- visibility + reader password ----
  var statusSel = document.getElementById("status");
  var pwField = document.getElementById("password-field");
  var pwInput = document.getElementById("page-password");
  var pwClear = document.getElementById("password-clear");
  var pwState = document.getElementById("password-state");
  function syncPasswordVisibility() {
    if (pwField && statusSel) pwField.hidden = statusSel.value !== "unlisted";
  }
  if (statusSel) statusSel.addEventListener("change", syncPasswordVisibility);
  if (pwClear) {
    var clearBox = pwClear.querySelector("input");
    clearBox.addEventListener("change", function () {
      pwInput.disabled = clearBox.checked;
      if (clearBox.checked) pwInput.value = "";
    });
  }
  function updatePasswordField(has) {
    if (!pwField) return;
    pwInput.value = "";
    pwInput.disabled = false;
    pwInput.placeholder = has ? "変更する場合のみ入力" : "設定する場合は入力（4文字以上）";
    pwState.textContent = has ? "🔒 設定済み" : "未設定";
    pwClear.hidden = !has;
    pwClear.querySelector("input").checked = false;
  }

  function updatePublicLink(url) {
    var holder = document.querySelector(".head-links");
    if (!holder) return;
    holder.textContent = "";
    if (url) {
      var a = document.createElement("a");
      a.id = "public-link"; a.href = url; a.target = "_blank"; a.rel = "noopener";
      a.textContent = "公開ページを開く ↗";
      a.dataset.qr = url;
      holder.appendChild(a);
      attachQR(a);
    }
  }

  document.addEventListener("keydown", function (e) {
    var mod = e.ctrlKey || e.metaKey;
    if (mod && !e.altKey && (e.key === "s" || e.key === "S")) {
      e.preventDefault();
      save();
    }
  });

  // ---- tabs & preview ----
  var tabs = document.querySelectorAll(".tab");
  tabs.forEach(function (tab) {
    tab.addEventListener("click", function () { selectTab(tab.dataset.tab); });
  });
  function selectTab(name) {
    tabs.forEach(function (t) {
      var on = t.dataset.tab === name;
      t.classList.toggle("selected", on);
      t.setAttribute("aria-selected", on ? "true" : "false");
    });
    writePanel.hidden = name !== "write";
    preview.hidden = name !== "preview";
    document.querySelector(".toolbar").style.visibility = name === "write" ? "" : "hidden";
    if (name === "preview") renderPreview(); else ta.focus();
  }
  function renderPreview() {
    if (!ta.value.trim()) {
      preview.innerHTML = '<p class="preview-empty">プレビューする内容がありません</p>';
      return;
    }
    preview.setAttribute("aria-busy", "true");
    var body = new FormData();
    body.append("body", ta.value);
    fetch("/_admin/preview", {
      method: "POST", body: body, credentials: "same-origin",
      headers: { "Accept": "application/json", "X-CSRF-Token": csrf },
    }).then(function (res) { return res.json(); }).then(function (j) {
      preview.removeAttribute("aria-busy");
      if (j.error) { preview.textContent = j.error; return; }
      preview.innerHTML = j.html; // rendered server-side by the publishing renderer
      if (j.hasMath) {
        loadCSS("/_assets/vendor/katex/katex.min.css");
        loadScripts(["/_assets/vendor/katex/katex.min.js", "/_assets/public/katex-init.js"]).then(function () {
          window.mdpubRenderMath(preview);
        });
      }
      if (j.hasMermaid) {
        loadScripts(["/_assets/vendor/mermaid/mermaid.min.js", "/_assets/public/mermaid-init.js"]).then(function () {
          window.mdpubRenderMermaid(preview);
        });
      }
    }).catch(function (err) {
      preview.removeAttribute("aria-busy");
      preview.textContent = "プレビューに失敗しました: " + err.message;
    });
  }
  var loaded = {};
  function loadScript(src) {
    if (!loaded[src]) {
      loaded[src] = new Promise(function (resolve, reject) {
        var s = document.createElement("script");
        s.src = src + "?v=" + assetVersion;
        s.onload = resolve; s.onerror = reject;
        document.head.appendChild(s);
      });
    }
    return loaded[src];
  }
  function loadScripts(list) {
    return list.reduce(function (p, src) { return p.then(function () { return loadScript(src); }); }, Promise.resolve());
  }
  function loadCSS(href) {
    if (loaded[href]) return;
    loaded[href] = true;
    var l = document.createElement("link");
    l.rel = "stylesheet"; l.href = href + "?v=" + assetVersion;
    document.head.appendChild(l);
  }

  // ---- text editing helpers (keep the browser's undo history) ----
  function insertText(text) {
    ta.focus();
    if (!document.execCommand || !document.execCommand("insertText", false, text)) {
      ta.setRangeText(text, ta.selectionStart, ta.selectionEnd, "end");
    }
    ta.dispatchEvent(new Event("input", { bubbles: true }));
  }
  function replaceRange(start, end, text) {
    ta.setSelectionRange(start, end);
    insertText(text);
  }
  function replaceFirst(oldText, newText) {
    var idx = ta.value.indexOf(oldText);
    if (idx === -1) return;
    var s = ta.selectionStart, e = ta.selectionEnd, delta = newText.length - oldText.length;
    replaceRange(idx, idx + oldText.length, newText);
    var adj = function (p) { return p >= idx + oldText.length ? p + delta : (p > idx ? idx + newText.length : p); };
    ta.setSelectionRange(adj(s), adj(e));
  }
  function lineBounds() {
    var v = ta.value;
    var start = v.lastIndexOf("\n", ta.selectionStart - 1) + 1;
    var endSel = ta.selectionEnd;
    if (endSel > ta.selectionStart && v[endSel - 1] === "\n") endSel--;
    var end = v.indexOf("\n", endSel);
    if (end === -1) end = v.length;
    return { start: start, end: end };
  }

  // ---- Tab indentation (Esc then Tab moves focus out) ----
  var escaped = false;
  ta.addEventListener("keydown", function (e) {
    if (e.key === "Escape") { escaped = true; return; }
    if (e.key !== "Tab" || e.ctrlKey || e.metaKey || e.altKey) { escaped = false; return; }
    if (escaped) { escaped = false; return; }
    e.preventDefault();
    var indent = "  ";
    var multi = ta.value.slice(ta.selectionStart, ta.selectionEnd).indexOf("\n") !== -1;
    if (!multi && !e.shiftKey) { insertText(indent); return; }
    var b = lineBounds();
    var lines = ta.value.slice(b.start, b.end).split("\n");
    var out = lines.map(function (l) {
      if (!e.shiftKey) return indent + l;
      return l.replace(/^( {1,2}|\t)/, "");
    }).join("\n");
    replaceRange(b.start, b.end, out);
    ta.setSelectionRange(b.start, b.start + out.length);
  });

  // ---- toolbar & shortcuts ----
  function wrap(before, after, placeholder) {
    var s = ta.selectionStart, e = ta.selectionEnd;
    var sel = ta.value.slice(s, e) || placeholder;
    replaceRange(s, e, before + sel + after);
    ta.setSelectionRange(s + before.length, s + before.length + sel.length);
  }
  function prefixLines(fn) {
    var b = lineBounds();
    var lines = ta.value.slice(b.start, b.end).split("\n");
    var out = lines.map(fn).join("\n");
    replaceRange(b.start, b.end, out);
    ta.setSelectionRange(b.start + out.length, b.start + out.length);
  }
  var actions = {
    heading: function () { prefixLines(function (l) { return /^#{1,5} /.test(l) ? "#" + l : (/^#{6} /.test(l) ? l.replace(/^#+ /, "") : "### " + l); }); },
    bold: function () { wrap("**", "**", "太字"); },
    italic: function () { wrap("_", "_", "斜体"); },
    quote: function () { prefixLines(function (l) { return "> " + l; }); },
    code: function () {
      var sel = ta.value.slice(ta.selectionStart, ta.selectionEnd);
      if (sel.indexOf("\n") !== -1) wrap("```\n", "\n```", "");
      else wrap("`", "`", "code");
    },
    link: function () {
      var s = ta.selectionStart, e = ta.selectionEnd;
      var sel = ta.value.slice(s, e);
      if (/^https?:\/\//.test(sel)) {
        replaceRange(s, e, "[](" + sel + ")");
        ta.setSelectionRange(s + 1, s + 1);
      } else {
        replaceRange(s, e, "[" + sel + "](url)");
        var u = s + sel.length + 3;
        ta.setSelectionRange(u, u + 3);
      }
    },
    ul: function () { prefixLines(function (l) { return "- " + l; }); },
    ol: function () { var n = 0; prefixLines(function (l) { n++; return n + ". " + l; }); },
    task: function () { prefixLines(function (l) { return "- [ ] " + l; }); },
    image: function () { fileInput.click(); },
  };
  document.querySelectorAll("[data-md]").forEach(function (btn) {
    btn.addEventListener("click", function () { actions[btn.dataset.md](); });
  });
  ta.addEventListener("keydown", function (e) {
    if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey) return;
    var map = { b: "bold", i: "italic", e: "code", k: "link" };
    var act = map[e.key.toLowerCase()];
    if (act) { e.preventDefault(); actions[act](); }
  });

  // ---- image upload ----
  function uploadFiles(files) {
    Array.prototype.forEach.call(files, function (file) {
      if (!/^image\//.test(file.type) && !/\.(jpe?g|png|gif|webp)$/i.test(file.name)) return;
      var name = (file.name || "image.png").replace(/[\[\]\n]/g, "");
      var placeholder = "![Uploading " + name + "…]()";
      var s = ta.selectionStart;
      var needsNL = s > 0 && ta.value[s - 1] !== "\n";
      insertText((needsNL ? "\n" : "") + placeholder + "\n");
      var fd = new FormData();
      fd.append("file", file, name);
      fetch("/_admin/upload", {
        method: "POST", body: fd, credentials: "same-origin",
        headers: { "Accept": "application/json", "X-CSRF-Token": csrf },
      }).then(function (res) {
        return res.json().catch(function () { return { error: "HTTP " + res.status }; });
      }).then(function (j) {
        if (j.error) throw new Error(j.error);
        replaceFirst(placeholder, "![image](" + j.url + ")");
      }).catch(function (err) {
        replaceFirst(placeholder, "");
        setStatus("アップロードに失敗しました（" + name + "）: " + err.message, true);
      });
    });
  }
  fileInput.addEventListener("change", function () {
    uploadFiles(fileInput.files);
    fileInput.value = "";
  });
  ta.addEventListener("paste", function (e) {
    var files = e.clipboardData && e.clipboardData.files;
    if (files && files.length) {
      e.preventDefault();
      uploadFiles(files);
    }
  });
  writePanel.addEventListener("dragover", function (e) {
    if (e.dataTransfer && Array.prototype.indexOf.call(e.dataTransfer.types, "Files") !== -1) {
      e.preventDefault();
      writePanel.classList.add("dragover");
    }
  });
  writePanel.addEventListener("dragleave", function () { writePanel.classList.remove("dragover"); });
  writePanel.addEventListener("drop", function (e) {
    writePanel.classList.remove("dragover");
    if (e.dataTransfer && e.dataTransfer.files.length) {
      e.preventDefault();
      ta.focus();
      uploadFiles(e.dataTransfer.files);
    }
  });
})();
