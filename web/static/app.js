(function () {
  "use strict";

  var reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)");

  function fmt(sec) {
    sec = Math.max(0, Math.floor(sec));
    var m = Math.floor(sec / 60), s = sec % 60;
    return m + ":" + (s < 10 ? "0" : "") + s;
  }

  function post(url, values) {
    return htmx.ajax("POST", url, { values: values, swap: "none" });
  }

  // --- Live updates are morphed into the page rather than replacing whole
  // sections, so only what changed is touched. The server doesn't know
  // about state this script puts on elements (scroll fades, toggle knob
  // placement, rows that already animated in, the open row menu), so it's
  // carried over onto the incoming element before each morph. A focused
  // input (the volume slider mid-drag) keeps its value. ---
  var CLIENT_CLASSES = ["no-anim", "ft", "fb", "cur", "same-view", "menu-open"];
  var CLIENT_PROPS = ["--x", "--w", "--i"];
  Idiomorph.defaults.ignoreActiveValue = true;
  Idiomorph.defaults.callbacks.beforeNodeMorphed = function (oldNode, newNode) {
    if (oldNode.nodeType !== Node.ELEMENT_NODE || newNode.nodeType !== Node.ELEMENT_NODE) return true;
    CLIENT_CLASSES.forEach(function (c) {
      if (oldNode.classList.contains(c)) newNode.classList.add(c);
    });
    CLIENT_PROPS.forEach(function (p) {
      var v = oldNode.style.getPropertyValue(p);
      if (v && !newNode.style.getPropertyValue(p)) newNode.style.setProperty(p, v);
    });
    if (oldNode.getAttribute("role") === "radio" && oldNode.hasAttribute("tabindex")) {
      newNode.setAttribute("tabindex", oldNode.getAttribute("tabindex"));
    }
    if (oldNode.getAttribute("aria-expanded") === "true") newNode.setAttribute("aria-expanded", "true");
    return true;
  };

  // --- Segmented toggles: the knob is sized and placed from the checked
  // button itself, so labels of any width fit. ---
  function placeKnob(tg, animate) {
    var knob = tg.querySelector(".knob");
    var on = tg.querySelector('[role=radio][aria-checked="true"]');
    if (!knob || !on) return;
    if (!animate) knob.style.transition = "none";
    tg.style.setProperty("--x", on.offsetLeft + "px");
    tg.style.setProperty("--w", on.offsetWidth + "px");
    if (!animate) {
      void knob.offsetWidth;
      knob.style.transition = "";
    }
  }

  function selectRadio(btn) {
    var tg = btn.closest(".tg");
    tg.querySelectorAll("[role=radio]").forEach(function (b) {
      b.setAttribute("aria-checked", String(b === btn));
      b.tabIndex = b === btn ? 0 : -1;
    });
    placeKnob(tg, !reduceMotion.matches);
    var loop = tg.closest(".loopw");
    if (loop) {
      var off = btn.dataset.value === "off";
      tg.classList.toggle("off", off);
      loop.classList.toggle("on", !off);
    }
  }

  document.addEventListener("click", function (e) {
    var btn = e.target.closest(".tg [role=radio]");
    if (btn && btn.getAttribute("aria-checked") !== "true") selectRadio(btn);
  });

  document.addEventListener("keydown", function (e) {
    var btn = e.target.closest && e.target.closest(".tg [role=radio]");
    if (!btn || (e.key !== "ArrowLeft" && e.key !== "ArrowRight")) return;
    var all = Array.prototype.slice.call(btn.closest(".tg").querySelectorAll("[role=radio]"));
    var next = all[(all.indexOf(btn) + (e.key === "ArrowRight" ? 1 : -1) + all.length) % all.length];
    e.preventDefault();
    next.focus();
    next.click();
  });

  var knobResize = new ResizeObserver(function (entries) {
    entries.forEach(function (en) { placeKnob(en.target, false); });
  });

  function initToggles(root) {
    root.querySelectorAll(".tg").forEach(function (tg) {
      tg.querySelectorAll("[role=radio]").forEach(function (b) {
        b.tabIndex = b.getAttribute("aria-checked") === "true" ? 0 : -1;
      });
      placeKnob(tg, false);
      knobResize.observe(tg);
    });
  }
  if (document.fonts) document.fonts.ready.then(function () { initToggles(document); });

  // --- Scroll areas: soft fades on the edges that have more content. ---
  function updateFade(el) {
    el.classList.toggle("ft", el.scrollTop > 2);
    el.classList.toggle("fb", el.scrollTop + el.clientHeight < el.scrollHeight - 2);
  }
  function updateFades() {
    document.querySelectorAll(".fade").forEach(updateFade);
  }
  document.addEventListener("scroll", function (e) {
    if (e.target.classList && e.target.classList.contains("fade")) updateFade(e.target);
    markPinnedDay();
    placeQueueMenu();
  }, true);

  // --- History: the day strip lights the day whose heading is pinned at
  // the top of the list. ---
  function markPinnedDay() {
    var c = document.getElementById("history-container");
    if (!c) return;
    var hl = c.querySelector(".hl");
    var heads = c.querySelectorAll(".dayhead");
    if (!hl || !heads.length) return;
    var top = Math.max(hl.getBoundingClientRect().top, 0) + 1;
    var cur = heads[0];
    heads.forEach(function (h) { if (h.getBoundingClientRect().top < top + h.offsetHeight / 2) cur = h; });
    c.querySelectorAll(".days .day").forEach(function (d) {
      d.classList.toggle("cur", d.dataset.key === cur.dataset.key);
    });
  }
  window.addEventListener("resize", function () {
    updateFades();
    placeQueueMenu();
  });

  // --- Progress bar: elapsed text, hover preview and seeking. ---
  function barState(bar) {
    var total = parseFloat(bar.dataset.total) || 0;
    var pos = parseFloat(bar.dataset.position) || 0;
    if (bar.classList.contains("is-playing")) pos += (Date.now() - (bar._loadedAt || Date.now())) / 1000;
    return { total: total, pos: Math.min(pos, total) };
  }

  setInterval(function () {
    document.querySelectorAll(".bar.is-playing").forEach(function (bar) {
      if (bar._dragging) return;
      var st = barState(bar);
      var el = bar.closest(".prog").querySelector(".elapsed");
      if (el) el.textContent = fmt(st.pos);
      bar.setAttribute("aria-valuenow", Math.floor(st.pos));
      bar.setAttribute("aria-valuetext", fmt(st.pos) + " of " + fmt(st.total));
    });
  }, 500);

  function fraction(bar, clientX) {
    var r = bar.getBoundingClientRect();
    return Math.min(1, Math.max(0, (clientX - r.left) / r.width));
  }

  function previewAt(bar, f) {
    var total = parseFloat(bar.dataset.total) || 0;
    bar.style.setProperty("--h", f * 100 + "%");
    var tip = bar.querySelector(".tipt");
    if (tip) tip.textContent = fmt(f * total);
  }

  function seekTo(bar, seconds) {
    var total = parseFloat(bar.dataset.total) || 0;
    seconds = Math.max(0, Math.min(seconds, total - 1));
    bar.style.setProperty("--p", (seconds / total) * 100 + "%", "important");
    var el = bar.closest(".prog").querySelector(".elapsed");
    if (el) el.textContent = fmt(seconds);
    post(bar.dataset.seekUrl, { position: seconds.toFixed(1) });
  }

  document.addEventListener("pointermove", function (e) {
    var bar = e.target.closest && e.target.closest(".bar.seekable");
    if (!bar) return;
    var f = fraction(bar, e.clientX);
    previewAt(bar, f);
    if (bar._dragging) {
      bar.style.setProperty("--p", f * 100 + "%", "important");
      var el = bar.closest(".prog").querySelector(".elapsed");
      if (el) el.textContent = fmt(f * (parseFloat(bar.dataset.total) || 0));
    }
  });

  document.addEventListener("pointerdown", function (e) {
    var bar = e.target.closest && e.target.closest(".bar.seekable");
    if (!bar || (e.pointerType === "mouse" && e.button !== 0)) return;
    e.preventDefault();
    bar._dragging = true;
    bar.setPointerCapture(e.pointerId);
    bar.style.setProperty("--p", fraction(bar, e.clientX) * 100 + "%", "important");
  });

  function endDrag(e, commit) {
    var bar = e.target.closest && e.target.closest(".bar.seekable");
    if (!bar || !bar._dragging) return;
    bar._dragging = false;
    if (commit) seekTo(bar, fraction(bar, e.clientX) * (parseFloat(bar.dataset.total) || 0));
    else bar.style.removeProperty("--p");
  }
  document.addEventListener("pointerup", function (e) { endDrag(e, true); });
  document.addEventListener("pointercancel", function (e) { endDrag(e, false); });

  var keySeek = null;
  document.addEventListener("keydown", function (e) {
    var bar = e.target.closest && e.target.closest(".bar.seekable");
    if (!bar || (e.key !== "ArrowLeft" && e.key !== "ArrowRight")) return;
    e.preventDefault();
    if (!keySeek || keySeek.bar !== bar) keySeek = { bar: bar, target: barState(bar).pos, timer: 0 };
    keySeek.target += e.key === "ArrowRight" ? 10 : -10;
    var total = parseFloat(bar.dataset.total) || 0;
    keySeek.target = Math.max(0, Math.min(keySeek.target, total - 1));
    bar.style.setProperty("--p", (keySeek.target / total) * 100 + "%", "important");
    var el = bar.closest(".prog").querySelector(".elapsed");
    if (el) el.textContent = fmt(keySeek.target);
    clearTimeout(keySeek.timer);
    var pending = keySeek;
    keySeek.timer = setTimeout(function () {
      keySeek = null;
      seekTo(pending.bar, pending.target);
    }, 400);
  });

  // --- Volume: each wheel notch nudges by 1%, and the POST is debounced
  // so a run of notches sends one request. ---
  document.addEventListener("input", function (e) {
    if (e.target.matches('.vol input[name="level"]')) {
      e.target.nextElementSibling.value = e.target.value + "%";
    }
  });
  var wheelTimer = null;
  document.addEventListener("wheel", function (e) {
    var input = e.target.closest && e.target.closest('.vol input[name="level"]');
    if (!input) return;
    e.preventDefault();
    var next = Math.min(100, Math.max(0, parseInt(input.value, 10) + (e.deltaY < 0 ? 1 : -1)));
    if (next === parseInt(input.value, 10)) return;
    input.value = next;
    input.nextElementSibling.value = next + "%";
    clearTimeout(wheelTimer);
    wheelTimer = setTimeout(function () {
      input.dispatchEvent(new Event("change", { bubbles: true }));
    }, 250);
  }, { passive: false });

  // --- Popup menus. The account menu sits next to its button. The queue's
  // row menu is a single fixed-position element outside the scrolling
  // queue (so neither the list's clipping nor later rows can cover it),
  // placed against whichever row's button opened it and kept pointed at
  // that track across live updates. ---
  var menuTrack = null;

  function queueRow(id) {
    return id ? document.querySelector('.queue-list li[data-id="' + CSS.escape(id) + '"]') : null;
  }

  function placeQueueMenu() {
    var menu = document.getElementById("queue-menu");
    var row = queueRow(menuTrack);
    if (!menu || menu.hidden || !row) return;
    var btn = row.querySelector(".more");
    var r = btn.getBoundingClientRect();
    var scroller = row.closest(".ql");
    var view = scroller ? scroller.getBoundingClientRect() : { top: 0, bottom: window.innerHeight };
    if (r.bottom <= view.top || r.top >= view.bottom) {
      closeMenus(null);
      return;
    }
    var gap = 4, edge = 8;
    var h = menu.offsetHeight, w = menu.offsetWidth;
    var top = r.bottom + gap;
    if (top + h > window.innerHeight - edge) top = Math.max(edge, r.top - gap - h);
    var left = Math.max(edge, Math.min(r.right - w, window.innerWidth - edge - w));
    menu.style.top = top + "px";
    menu.style.left = left + "px";
  }

  function syncQueueMenu() {
    var menu = document.getElementById("queue-menu");
    if (!menu || menu.hidden) return;
    var row = queueRow(menuTrack);
    if (!row) {
      closeMenus(null);
      return;
    }
    document.querySelectorAll(".qi.menu-open").forEach(function (other) {
      if (other === row) return;
      other.classList.remove("menu-open");
      other.querySelector(".more").setAttribute("aria-expanded", "false");
    });
    row.classList.add("menu-open");
    row.querySelector(".more").setAttribute("aria-expanded", "true");
    menu.querySelectorAll('input[name="id"]').forEach(function (input) { input.value = menuTrack; });
    menu.querySelector('[data-act="next"]').disabled = !row.previousElementSibling;
    placeQueueMenu();
  }

  function openQueueMenu(btn) {
    var menu = document.getElementById("queue-menu");
    if (!menu) return;
    menuTrack = btn.closest(".qi").dataset.id;
    menu.hidden = false;
    syncQueueMenu();
    var first = menu.querySelector("button:not([disabled])");
    if (first) first.focus();
  }

  function closeMenus(except) {
    var queueMenu = document.getElementById("queue-menu");
    if (queueMenu && queueMenu !== except && !queueMenu.hidden) {
      queueMenu.hidden = true;
      menuTrack = null;
      document.querySelectorAll(".qi.menu-open").forEach(function (row) {
        row.classList.remove("menu-open");
        row.querySelector(".more").setAttribute("aria-expanded", "false");
      });
    }
    document.querySelectorAll(".me-menu:not([hidden])").forEach(function (m) {
      if (m === except) return;
      m.hidden = true;
      m.previousElementSibling.setAttribute("aria-expanded", "false");
    });
  }

  document.addEventListener("click", function (e) {
    var more = e.target.closest(".qi .more");
    if (more) {
      var reopen = menuTrack !== more.closest(".qi").dataset.id;
      closeMenus(null);
      if (reopen) openQueueMenu(more);
      return;
    }
    var me = e.target.closest(".me");
    if (me) {
      var menu = me.nextElementSibling;
      var open = menu.hidden;
      closeMenus(menu);
      menu.hidden = !open;
      me.setAttribute("aria-expanded", String(open));
      if (open) {
        var first = menu.querySelector("button:not([disabled])");
        if (first) first.focus();
      }
      return;
    }
    if (!e.target.closest(".menu, .me-menu")) closeMenus(null);
  });
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape") return;
    var owner = null;
    if (e.target.closest && e.target.closest("#queue-menu")) {
      var row = queueRow(menuTrack);
      owner = row && row.querySelector(".more");
    }
    closeMenus(null);
    if (owner) owner.focus();
  });
  document.addEventListener("submit", function (e) {
    if (e.target.closest(".menu")) setTimeout(function () { closeMenus(null); }, 0);
  });

  // --- Search suggestions: picking one queues it straight away. ---
  var activeSuggestion = -1;
  function suggestions() {
    var list = document.getElementById("suggest-list");
    return list ? Array.prototype.slice.call(list.querySelectorAll("li")) : [];
  }
  function setActiveSuggestion(i) {
    var els = suggestions();
    if (!els.length) return;
    els.forEach(function (li) { li.classList.remove("active"); });
    activeSuggestion = (i + els.length) % els.length;
    els[activeSuggestion].classList.add("active");
    els[activeSuggestion].scrollIntoView({ block: "nearest" });
  }
  function closeSuggestions() {
    var list = document.getElementById("suggest-list");
    if (list) list.innerHTML = "";
    activeSuggestion = -1;
  }
  function queueSuggestion(li) {
    var input = document.getElementById("query-input");
    var form = document.getElementById("play-form");
    if (!input || !form || !li.dataset.url) return;
    input.value = li.dataset.url;
    closeSuggestions();
    form.requestSubmit();
  }
  document.addEventListener("mousedown", function (e) {
    var li = e.target.closest("#suggest-list li");
    if (!li) return;
    e.preventDefault();
    queueSuggestion(li);
  });
  document.addEventListener("keydown", function (e) {
    if (e.target.id !== "query-input") return;
    var els = suggestions();
    if (e.key === "ArrowDown" && els.length) {
      e.preventDefault();
      setActiveSuggestion(activeSuggestion + 1);
    } else if (e.key === "ArrowUp" && els.length) {
      e.preventDefault();
      setActiveSuggestion(activeSuggestion - 1);
    } else if (e.key === "Enter" && activeSuggestion >= 0 && els[activeSuggestion]) {
      e.preventDefault();
      queueSuggestion(els[activeSuggestion]);
    } else if (e.key === "Escape") {
      closeSuggestions();
    }
  });
  document.addEventListener("focusout", function (e) {
    if (e.target.id === "query-input") closeSuggestions();
  });
  document.addEventListener("htmx:afterSwap", function (e) {
    if (e.detail.target && e.detail.target.id === "suggest-list") activeSuggestion = -1;
  });

  // --- Entrance animations: only rows that weren't on screen before
  // animate in, so a live update doesn't replay the whole list. ---
  var seenQueue = null;
  function markQueue(root) {
    var list = root.querySelector(".queue-list");
    var current = {};
    if (list) {
      list.querySelectorAll("li[data-id]").forEach(function (li) {
        current[li.dataset.id] = true;
        if (seenQueue === null || seenQueue[li.dataset.id]) li.classList.add("no-anim");
      });
    }
    seenQueue = current;
  }

  var historyView = null, seenHistory = {};
  function markHistory(container) {
    var key = container.dataset.day + "|" + container.dataset.order;
    var same = key === historyView;
    var current = {};
    container.querySelectorAll(".history-list > li").forEach(function (li, i) {
      li.style.setProperty("--i", i);
      var k = li.dataset.key;
      if (!k) return;
      current[k] = true;
      if (historyView === null || (same && seenHistory[k])) li.classList.add("no-anim");
    });
    container.classList.toggle("same-view", same);
    historyView = key;
    seenHistory = current;
  }

  // --- History: day grouping follows the browser's time zone, and live
  // pushes only replace the unfiltered newest-first view. ---
  function historyViewURL(c) {
    return c.dataset.viewUrl + "?day=" + encodeURIComponent(c.dataset.day) + "&order=" + encodeURIComponent(c.dataset.order);
  }
  document.addEventListener("htmx:oobBeforeSwap", function (e) {
    if (!e.detail.target || e.detail.target.id !== "history-container") return;
    var incoming = e.detail.fragment && e.detail.fragment.firstElementChild;
    var live = document.getElementById("history-container");
    if (!incoming || !live || incoming.dataset.source !== "sse") return;
    if (live.dataset.day === "" && live.dataset.order === "desc") return;
    e.detail.shouldSwap = false;
    htmx.ajax("GET", historyViewURL(live), { swap: "none" });
  });

  function syncTimeZone() {
    var c = document.getElementById("history-container");
    if (!c) return;
    var tz = "";
    try { tz = Intl.DateTimeFormat().resolvedOptions().timeZone || ""; } catch (err) { tz = ""; }
    var cookie = document.cookie.split("; ").find(function (x) { return x.indexOf("noctune_tz=") === 0; });
    var known = cookie ? decodeURIComponent(cookie.slice("noctune_tz=".length)) : "";
    if (tz && tz !== known) {
      document.cookie = "noctune_tz=" + encodeURIComponent(tz) + "; path=/; max-age=31536000; samesite=lax";
      htmx.ajax("GET", historyViewURL(c), { swap: "none" });
    }
  }

  // --- Queue drag-to-reorder. A live update replacing the queue mid-drag
  // would pull the row out from under the pointer, so queue swaps wait
  // until the drag settles. ---
  var dragState = { active: false, awaiting: false, pending: null };
  document.addEventListener("htmx:oobBeforeSwap", function (e) {
    if (!(dragState.active || dragState.awaiting) || !e.detail.target || e.detail.target.id !== "queue-section") return;
    var el = e.detail.fragment && e.detail.fragment.firstElementChild;
    if (!el) return;
    e.detail.shouldSwap = false;
    dragState.pending = el.outerHTML;
  });

  function flushPending() {
    var html = dragState.pending;
    dragState.pending = null;
    var section = document.getElementById("queue-section");
    if (html && section) htmx.swap(section, html, { swapStyle: "morph" }, { contextElement: section });
  }

  var drag = null;
  var EDGE = 40;

  function rows(list) {
    return Array.prototype.slice.call(list.querySelectorAll("li[data-id]"));
  }
  function renumber(list) {
    rows(list).forEach(function (li, i) {
      var idx = li.querySelector(".idx");
      if (idx) idx.textContent = i + 1;
    });
  }
  function applyOrder(list, ids) {
    var byId = {};
    rows(list).forEach(function (li) { byId[li.dataset.id] = li; });
    ids.forEach(function (id) { if (byId[id]) list.appendChild(byId[id]); });
    renumber(list);
  }

  function submitOrder(list, previousIds) {
    var body = rows(list).map(function (li) { return "id=" + encodeURIComponent(li.dataset.id); }).join("&");
    dragState.awaiting = true;
    fetch(list.dataset.reorderUrl, {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: body
    }).then(function (resp) { return resp.text(); }).then(function (html) {
      dragState.awaiting = false;
      if (!html) {
        flushPending();
        return;
      }
      var tmp = document.createElement("div");
      tmp.innerHTML = html;
      var toast = tmp.querySelector("#toast");
      var target = document.getElementById("toast");
      if (toast && target) target.replaceWith(toast);
      if (dragState.pending) flushPending();
      else applyOrder(list, previousIds);
    }).catch(function () {
      dragState.awaiting = false;
      if (dragState.pending) flushPending();
      else applyOrder(list, previousIds);
    });
  }

  function contentY(clientY) {
    return clientY + drag.scroller.scrollTop;
  }

  function updateDrag() {
    var dy = contentY(drag.clientY) - drag.startY;
    dy = Math.max(drag.minDy, Math.min(drag.maxDy, dy));
    drag.el.style.transform = "translateY(" + dy + "px)";
    var center = drag.mids[drag.from] + dy;
    var to = drag.from;
    for (var i = 0; i < drag.items.length; i++) {
      if (i < drag.from && center < drag.mids[i]) { to = i; break; }
    }
    for (var j = drag.items.length - 1; j > drag.from; j--) {
      if (center > drag.mids[j]) { to = j; break; }
    }
    drag.to = to;
    drag.items.forEach(function (li, k) {
      if (k === drag.from) return;
      var shift = 0;
      if (k > drag.from && k <= to) shift = -drag.slot;
      else if (k < drag.from && k >= to) shift = drag.slot;
      li.style.transform = shift ? "translateY(" + shift + "px)" : "";
    });
  }

  function autoscroll() {
    if (!drag) return;
    var r = drag.scroller.getBoundingClientRect();
    var speed = 0;
    if (drag.clientY < r.top + EDGE) speed = -Math.ceil((r.top + EDGE - drag.clientY) / 4);
    else if (drag.clientY > r.bottom - EDGE) speed = Math.ceil((drag.clientY - (r.bottom - EDGE)) / 4);
    if (speed) {
      drag.scroller.scrollTop += speed;
      updateDrag();
    }
    drag.raf = requestAnimationFrame(autoscroll);
  }

  function finishDrag(commit) {
    if (!drag) return;
    var d = drag;
    drag = null;
    cancelAnimationFrame(d.raf);
    document.documentElement.classList.remove("queue-reordering");
    var previousIds = d.items.map(function (li) { return li.dataset.id; });
    var moved = commit && d.to !== d.from;
    if (moved) {
      d.list.classList.add("settle");
      if (d.to > d.from) d.list.insertBefore(d.el, d.items[d.to].nextSibling);
      else d.list.insertBefore(d.el, d.items[d.to]);
      d.items.forEach(function (li) { li.style.transform = ""; });
      void d.list.offsetHeight;
      d.list.classList.remove("settle");
      renumber(d.list);
    } else {
      d.items.forEach(function (li) { li.style.transform = ""; });
    }
    d.list.classList.remove("reordering");
    d.el.classList.remove("dragging");
    dragState.active = false;
    if (moved) submitOrder(d.list, previousIds);
    else if (dragState.pending) flushPending();
  }

  document.addEventListener("pointerdown", function (e) {
    var handle = e.target.closest && e.target.closest(".queue-list .drag-handle");
    if (!handle || drag || dragState.awaiting || (e.pointerType === "mouse" && e.button !== 0)) return;
    var list = handle.closest(".queue-list");
    var li = handle.closest("li[data-id]");
    var items = rows(list);
    if (!li || items.length < 2) return;
    e.preventDefault();
    var scroller = list.closest(".ql") || document.scrollingElement;
    var rects = items.map(function (it) { return it.getBoundingClientRect(); });
    var from = items.indexOf(li);
    var first = rects[0], last = rects[rects.length - 1], own = rects[from];
    var gap = rects.length > 1 ? rects[1].top - rects[0].bottom : 0;
    drag = {
      list: list,
      scroller: scroller,
      el: li,
      items: items,
      from: from,
      to: from,
      slot: own.height + gap,
      mids: [],
      startY: 0,
      clientY: e.clientY,
      minDy: first.top - own.top,
      maxDy: last.bottom - own.bottom,
      raf: 0
    };
    drag.mids = rects.map(function (r) { return contentY(r.top + r.height / 2); });
    drag.startY = contentY(e.clientY);
    dragState.active = true;
    closeMenus(null);
    items.forEach(function (it) { it.classList.add("no-anim"); });
    list.classList.add("reordering");
    li.classList.add("dragging");
    document.documentElement.classList.add("queue-reordering");
    handle.setPointerCapture(e.pointerId);
    drag.raf = requestAnimationFrame(autoscroll);
  });
  document.addEventListener("pointermove", function (e) {
    if (!drag) return;
    drag.clientY = e.clientY;
    updateDrag();
  });
  document.addEventListener("pointerup", function () { finishDrag(true); });
  document.addEventListener("pointercancel", function () { finishDrag(false); });
  document.addEventListener("keydown", function (e) {
    if (drag && e.key === "Escape") {
      e.preventDefault();
      finishDrag(false);
    }
  }, true);

  // --- Narrow screens: the mini player shows once the big one scrolls away. ---
  function watchHero() {
    var hero = document.getElementById("hero");
    if (!hero || !("IntersectionObserver" in window)) return;
    new IntersectionObserver(function (entries) {
      document.body.classList.toggle("hero-away", !entries[0].isIntersecting);
    }).observe(hero);
  }

  // --- Wiring for every piece of content htmx puts on the page. ---
  htmx.onLoad(function (root) {
    if (!root.querySelectorAll) return;
    var scope = root.parentNode || root;
    initToggles(scope);
    scope.querySelectorAll(".bar").forEach(function (bar) {
      if (!bar._loadedAt) bar._loadedAt = Date.now();
    });
    if (root.id === "queue-section" || root.querySelector(".queue-list, #queue-section")) {
      markQueue(document.getElementById("queue-section") || root);
      syncQueueMenu();
    }
    var hist = root.id === "history-container" ? root : root.querySelector("#history-container");
    if (hist) markHistory(hist);
    updateFades();
    markPinnedDay();
  });

  document.addEventListener("DOMContentLoaded", function () {
    syncTimeZone();
    watchHero();
    updateFades();
  });
})();
