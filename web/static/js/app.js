(function () {
  "use strict";

  function csrfToken() {
    var meta = document.querySelector('meta[name="csrf-token"]');
    return meta ? meta.getAttribute("content") : "";
  }

  window.chaguziCSRF = csrfToken;

  function createSVGIcon(pathD, size, strokeWidth) {
    var svgNS = "http://www.w3.org/2000/svg";
    var svg = document.createElementNS(svgNS, "svg");
    svg.setAttribute("width", String(size));
    svg.setAttribute("height", String(size));
    svg.setAttribute("viewBox", "0 0 16 16");
    svg.setAttribute("fill", "none");
    svg.setAttribute("aria-hidden", "true");
    var paths = Array.isArray(pathD) ? pathD : [pathD];
    paths.forEach(function (d) {
      var path = document.createElementNS(svgNS, "path");
      path.setAttribute("d", d);
      path.setAttribute("stroke", "currentColor");
      path.setAttribute("stroke-width", String(strokeWidth || 1.75));
      path.setAttribute("stroke-linecap", "round");
      path.setAttribute("stroke-linejoin", "round");
      svg.appendChild(path);
    });
    return svg;
  }

  // Button spinner helper
  function setButtonLoading(btn, label) {
    if (!btn || btn.dataset.submitting === "1") return;
    btn.dataset.submitting = "1";
    if (!btn.dataset.originalHtml) {
      btn.dataset.originalHtml = btn.innerHTML;
    }
    btn.disabled = true;
    btn.setAttribute("aria-busy", "true");
    btn.textContent = "";
    var spin = document.createElement("span");
    spin.className = "btn-spinner";
    spin.setAttribute("aria-hidden", "true");
    btn.appendChild(spin);
    btn.appendChild(document.createTextNode(label || "Working..."));
  }

  function clearButtonLoading(btn) {
    if (!btn) return;
    btn.disabled = false;
    btn.removeAttribute("aria-busy");
    if (btn.dataset.originalHtml) {
      btn.innerHTML = btn.dataset.originalHtml;
      delete btn.dataset.originalHtml;
    }
    delete btn.dataset.submitting;
  }

  window.chaguziSetButtonLoading = setButtonLoading;
  window.chaguziClearButtonLoading = clearButtonLoading;

  // Clipboard helper
  function copyText(text, onSuccess) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        if (onSuccess) onSuccess();
      }).catch(function () {});
      return;
    }
    var tmp = document.createElement("textarea");
    tmp.value = text;
    tmp.className = "sr-only";
    document.body.appendChild(tmp);
    tmp.select();
    try {
      document.execCommand("copy");
      if (onSuccess) onSuccess();
    } catch (_) {}
    tmp.remove();
  }

  // Modal stack & focus management
  var activeModals = [];
  var modalTriggers = new WeakMap();

  function getFocusableElements(root) {
    if (!root) return [];
    var selector = [
      'a[href]:not([disabled]):not([tabindex="-1"])',
      'button:not([disabled]):not([tabindex="-1"])',
      'input:not([disabled]):not([type="hidden"]):not([tabindex="-1"])',
      'textarea:not([disabled]):not([tabindex="-1"])',
      'select:not([disabled]):not([tabindex="-1"])',
      '[tabindex]:not([tabindex="-1"]):not([disabled])'
    ].join(",");
    return Array.prototype.slice.call(root.querySelectorAll(selector)).filter(function (el) {
      return el.offsetParent !== null || el.getClientRects().length > 0;
    });
  }

  function resetProfileModalToView() {
    var viewPane = document.getElementById("profileViewPane");
    var editForm = document.getElementById("profileEditForm");
    var titleEl = document.getElementById("editProfileModalTitle");
    var subEl = document.getElementById("editProfileModalSubtitle");
    var preview = document.getElementById("profileAvatarPreview");
    if (viewPane) viewPane.classList.remove("hidden");
    if (editForm) {
      editForm.classList.add("hidden");
      editForm.reset();
    }
    if (preview) {
      preview.textContent = "";
      preview.classList.add("hidden");
      preview.classList.remove("is-error");
    }
    if (titleEl) titleEl.textContent = "My Profile";
    if (subEl) subEl.textContent = "Your administrator account details.";
  }

  function openModal(modal, triggerEl) {
    if (!modal) return;
    if (modal.id === "editProfileModal") {
      resetProfileModalToView();
    }
    if (triggerEl) {
      modalTriggers.set(modal, triggerEl);
    } else if (document.activeElement && document.activeElement !== document.body) {
      modalTriggers.set(modal, document.activeElement);
    }
    if (activeModals.indexOf(modal) === -1) {
      activeModals.push(modal);
    }
    modal.classList.add("active");
    document.body.classList.add("modal-open");

    var card = modal.querySelector(".modal-card") || modal;
    window.requestAnimationFrame(function () {
      var preferred = card.querySelector(
        'input:not([type="hidden"]):not([disabled]), textarea:not([disabled]), .ch-select-trigger:not([disabled])'
      );
      if (preferred && (preferred.offsetParent !== null || preferred.getClientRects().length > 0)) {
        preferred.focus();
        return;
      }
      var focusables = getFocusableElements(card);
      if (focusables.length > 0) {
        focusables[0].focus();
      }
    });
  }

  function closeModal(modal, force) {
    if (!modal) return;
    if (!force && modal.getAttribute("data-modal-locked") === "1") return;
    closeAllCustomSelects();
    if (modal.id === "editProfileModal") {
      resetProfileModalToView();
    }
    modal.classList.remove("active");
    activeModals = activeModals.filter(function (m) {
      return m !== modal;
    });
    if (activeModals.length === 0) {
      document.body.classList.remove("modal-open");
    }
    var trigger = modalTriggers.get(modal);
    if (trigger && typeof trigger.focus === "function" && document.contains(trigger)) {
      trigger.focus();
    }
    modalTriggers.delete(modal);
  }

  window.chaguziOpenModal = openModal;
  window.chaguziCloseModal = closeModal;

  // Custom Accessible Dropdown Engine (.ch-select) with body-portal for modals/scroll containers
  var openSelects = [];
  var portaledMenus = new WeakMap(); // wrapper -> { menu, placeholder }

  function restorePortaledMenu(wrapper) {
    var rec = portaledMenus.get(wrapper);
    if (!rec) return;
    rec.menu.classList.remove("ch-select-menu-portal", "is-open", "is-up");
    rec.menu.style.position = "";
    rec.menu.style.top = "";
    rec.menu.style.bottom = "";
    rec.menu.style.left = "";
    rec.menu.style.width = "";
    rec.menu.style.maxHeight = "";
    delete rec.menu._ownerWrapper;
    if (rec.placeholder && rec.placeholder.parentNode) {
      rec.placeholder.parentNode.insertBefore(rec.menu, rec.placeholder);
      rec.placeholder.remove();
    } else if (!wrapper.contains(rec.menu)) {
      wrapper.appendChild(rec.menu);
    }
    portaledMenus.delete(wrapper);
  }

  function getSelectMenu(wrapper) {
    var rec = portaledMenus.get(wrapper);
    if (rec) return rec.menu;
    return wrapper.querySelector(".ch-select-menu");
  }

  function closeCustomSelect(wrapper, restoreFocus) {
    if (!wrapper || !wrapper.classList.contains("open")) return;
    wrapper.classList.remove("open", "is-up");
    var trigger = wrapper.querySelector(".ch-select-trigger");
    var menu = getSelectMenu(wrapper);
    if (trigger) {
      trigger.setAttribute("aria-expanded", "false");
      if (restoreFocus) trigger.focus();
    }
    restorePortaledMenu(wrapper);
    if (menu) {
      menu.style.position = "";
      menu.style.top = "";
      menu.style.bottom = "";
      menu.style.left = "";
      menu.style.width = "";
      menu.style.maxHeight = "";
    }
    openSelects = openSelects.filter(function (item) {
      return item !== wrapper;
    });
  }

  function closeAllCustomSelects(exceptWrapper) {
    openSelects.slice().forEach(function (w) {
      if (w !== exceptWrapper) {
        closeCustomSelect(w, false);
      }
    });
  }

  function positionCustomMenu(wrapper, trigger, menu) {
    var needsPortal = Boolean(wrapper.closest(".table-responsive") || wrapper.closest(".modal-body") || wrapper.closest(".modal-card"));
    var rect = trigger.getBoundingClientRect();
    var spaceBelow = window.innerHeight - rect.bottom - 12;
    var spaceAbove = rect.top - 12;
    var naturalHeight = Math.min(260, Math.max(120, menu.scrollHeight || 200));
    var shouldFlip = spaceBelow < naturalHeight && spaceAbove > spaceBelow;

    wrapper.classList.toggle("is-up", shouldFlip);

    if (needsPortal) {
      if (!portaledMenus.has(wrapper)) {
        var placeholder = document.createComment("ch-select-menu-anchor");
        menu.parentNode.insertBefore(placeholder, menu);
        menu._ownerWrapper = wrapper;
        document.body.appendChild(menu);
        portaledMenus.set(wrapper, { menu: menu, placeholder: placeholder });
      }
      var minW = Math.max(rect.width, 200);
      var maxAllowedH = Math.max(120, Math.min(260, shouldFlip ? spaceAbove : spaceBelow));
      menu.classList.add("ch-select-menu-portal", "is-open");
      menu.classList.toggle("is-up", shouldFlip);
      menu.style.position = "fixed";
      menu.style.left = Math.max(8, Math.min(rect.left, window.innerWidth - minW - 8)) + "px";
      menu.style.width = Math.min(minW, window.innerWidth - 16) + "px";
      menu.style.maxHeight = maxAllowedH + "px";
      if (shouldFlip) {
        menu.style.top = "auto";
        menu.style.bottom = window.innerHeight - rect.top + 6 + "px";
      } else {
        menu.style.bottom = "auto";
        menu.style.top = rect.bottom + 6 + "px";
      }
    }
  }

  function initCustomSelect(selectEl) {
    if (!selectEl || selectEl.dataset.enhanced === "1") return;
    selectEl.dataset.enhanced = "1";

    var isCompact = selectEl.classList.contains("form-control-sm");
    var wrapper = document.createElement("div");
    wrapper.className = "ch-select" + (isCompact ? " ch-select-compact" : "");

    selectEl.parentNode.insertBefore(wrapper, selectEl);
    wrapper.appendChild(selectEl);
    selectEl.classList.add("sr-only");
    selectEl.tabIndex = -1;
    selectEl.setAttribute("aria-hidden", "true");

    var trigger = document.createElement("button");
    trigger.type = "button";
    trigger.className = "ch-select-trigger";
    trigger.setAttribute("aria-haspopup", "listbox");
    trigger.setAttribute("aria-expanded", "false");
    if (selectEl.disabled) trigger.disabled = true;

    var valueSpan = document.createElement("span");
    valueSpan.className = "ch-select-value";

    var chevronSpan = document.createElement("span");
    chevronSpan.className = "ch-select-chevron";
    chevronSpan.appendChild(createSVGIcon("M4 6l4 4 4-4", 14, 1.75));

    trigger.appendChild(valueSpan);
    trigger.appendChild(chevronSpan);
    wrapper.appendChild(trigger);

    var menu = document.createElement("div");
    menu.className = "ch-select-menu";
    menu.setAttribute("role", "listbox");
    wrapper.appendChild(menu);

    var optionButtons = [];
    var focusedIndex = Math.max(0, selectEl.selectedIndex);

    function syncDisplay() {
      var opts = Array.prototype.slice.call(selectEl.options);
      var selIdx = selectEl.selectedIndex;
      var activeOpt = selIdx >= 0 ? opts[selIdx] : opts[0];
      valueSpan.textContent = activeOpt ? activeOpt.textContent : "Select option";
      optionButtons.forEach(function (btn, idx) {
        var selected = idx === selIdx;
        btn.classList.toggle("is-selected", selected);
        btn.setAttribute("aria-selected", selected ? "true" : "false");
      });
    }

    function setFocusedOption(idx) {
      if (optionButtons.length === 0) return;
      focusedIndex = (idx + optionButtons.length) % optionButtons.length;
      optionButtons.forEach(function (btn, i) {
        btn.classList.toggle("is-focused", i === focusedIndex);
      });
      var target = optionButtons[focusedIndex];
      if (target && typeof target.scrollIntoView === "function") {
        target.scrollIntoView({ block: "nearest" });
      }
    }

    function selectIndex(idx) {
      if (idx < 0 || idx >= selectEl.options.length) return;
      if (selectEl.selectedIndex !== idx) {
        selectEl.selectedIndex = idx;
        selectEl.dispatchEvent(new Event("change", { bubbles: true }));
      }
      focusedIndex = idx;
      syncDisplay();
      closeCustomSelect(wrapper, true);
    }

    function buildOptions() {
      menu.textContent = "";
      optionButtons = [];
      Array.prototype.slice.call(selectEl.options).forEach(function (opt, idx) {
        var item = document.createElement("button");
        item.type = "button";
        item.className = "ch-select-option";
        item.setAttribute("role", "option");
        item.setAttribute("data-value", opt.value);
        item.tabIndex = -1;
        if (opt.disabled) item.disabled = true;

        var labelSpan = document.createElement("span");
        labelSpan.textContent = opt.textContent;

        var checkSpan = document.createElement("span");
        checkSpan.className = "ch-select-check";
        checkSpan.appendChild(createSVGIcon("M3.5 8.5L6.5 11.5L12.5 5", 14, 2));

        item.appendChild(labelSpan);
        item.appendChild(checkSpan);

        item.addEventListener("click", function (e) {
          e.stopPropagation();
          if (!opt.disabled) selectIndex(idx);
        });
        item.addEventListener("mouseenter", function () {
          setFocusedOption(idx);
        });

        menu.appendChild(item);
        optionButtons.push(item);
      });
      syncDisplay();
    }

    buildOptions();

    function openMenu() {
      if (selectEl.disabled || optionButtons.length === 0) return;
      closeAllCustomSelects(wrapper);
      positionCustomMenu(wrapper, trigger, menu);
      wrapper.classList.add("open");
      trigger.setAttribute("aria-expanded", "true");
      if (openSelects.indexOf(wrapper) === -1) {
        openSelects.push(wrapper);
      }
      setFocusedOption(Math.max(0, selectEl.selectedIndex));
    }

    trigger.addEventListener("click", function (e) {
      e.stopPropagation();
      if (wrapper.classList.contains("open")) {
        closeCustomSelect(wrapper, false);
      } else {
        openMenu();
      }
    });

    trigger.addEventListener("keydown", function (e) {
      var isOpen = wrapper.classList.contains("open");
      if (e.key === "ArrowDown") {
        e.preventDefault();
        if (!isOpen) openMenu();
        else setFocusedOption(focusedIndex + 1);
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        if (!isOpen) openMenu();
        else setFocusedOption(focusedIndex - 1);
      } else if (e.key === "Home" && isOpen) {
        e.preventDefault();
        setFocusedOption(0);
      } else if (e.key === "End" && isOpen) {
        e.preventDefault();
        setFocusedOption(optionButtons.length - 1);
      } else if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        if (!isOpen) openMenu();
        else selectIndex(focusedIndex);
      } else if (e.key === "Escape" && isOpen) {
        e.preventDefault();
        e.stopPropagation();
        closeCustomSelect(wrapper, true);
      } else if (e.key === "Tab" && isOpen) {
        closeCustomSelect(wrapper, false);
      } else if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
        var ch = e.key.toLowerCase();
        var start = isOpen ? focusedIndex + 1 : 0;
        for (var offset = 0; offset < optionButtons.length; offset++) {
          var candIdx = (start + offset) % optionButtons.length;
          var txt = (optionButtons[candIdx].textContent || "").trim().toLowerCase();
          if (txt.indexOf(ch) === 0) {
            if (!isOpen) openMenu();
            setFocusedOption(candIdx);
            break;
          }
        }
      }
    });

    if (selectEl.id) {
      var lbl = document.querySelector('label[for="' + CSS.escape(selectEl.id) + '"]');
      if (lbl) {
        lbl.addEventListener("click", function (e) {
          e.preventDefault();
          trigger.focus();
        });
      }
    }

    selectEl.addEventListener("invalid", function () {
      trigger.focus();
      openMenu();
    });

    selectEl.addEventListener("change", syncDisplay);
  }

  function initPasswordToggle(input) {
    if (!input || input.dataset.pwEnhanced === "1") return;
    input.dataset.pwEnhanced = "1";

    var wrap = document.createElement("div");
    wrap.className = "password-wrap";
    input.parentNode.insertBefore(wrap, input);
    wrap.appendChild(input);

    var btn = document.createElement("button");
    btn.type = "button";
    btn.className = "password-toggle";
    btn.setAttribute("aria-label", "Show password");

    var eyePaths = [
      "M1.5 8s2.5-4.5 6.5-4.5S14.5 8 14.5 8s-2.5 4.5-6.5 4.5S1.5 8 1.5 8z",
      "M8 10a2 2 0 100-4 2 2 0 000 4z"
    ];
    var eyeOffPaths = [
      "M2 2l12 12",
      "M6.6 6.6A2 2 0 009.4 9.4",
      "M1.5 8s2.5-4.5 6.5-4.5c1.1 0 2.1.3 3 .8",
      "M14.5 8s-2.5 4.5-6.5 4.5c-1.1 0-2.1-.3-3-.8"
    ];

    function renderIcon(visible) {
      btn.textContent = "";
      btn.appendChild(createSVGIcon(visible ? eyeOffPaths : eyePaths, 15, 1.5));
      btn.setAttribute("aria-label", visible ? "Hide password" : "Show password");
    }

    renderIcon(false);
    btn.addEventListener("click", function () {
      var show = input.type === "password";
      input.type = show ? "text" : "password";
      renderIcon(show);
    });
    wrap.appendChild(btn);
  }

  function slugifyValue(raw) {
    return (raw || "")
      .toLowerCase()
      .trim()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 48);
  }

  function dismissToast(toast) {
    if (!toast || toast.dataset.dismissed === "1") return;
    toast.dataset.dismissed = "1";
    toast.classList.add("is-leaving");
    setTimeout(function () {
      toast.remove();
    }, 230);
  }

  // Per-page skeleton detection (GET navigations only) + Action progress modal (POST actions)
  var navSkeletonTimer = null;
  var actionSlowTimer = null;
  var actionSafetyTimer = null;

  function detectSkeletonVariant(href) {
    var path = (href || "").split("?")[0].split("#")[0].toLowerCase();
    if (/\/builder\/?$/.test(path)) return "builder";
    if (/\/candidates\/?$/.test(path)) return "candidates";
    if (/\/voters\/?$/.test(path)) return "voters";
    if (/\/admin\/reports(\/|$)/.test(path)) return "reports";
    if (/\/admin\/audit\/?$/.test(path)) return "audit";
    if (/\/admin\/team\/?$/.test(path)) return "team";
    if (/\/ballot\/?$/.test(path)) return "ballot";
    if (/\/results\/?$/.test(path)) return "results";
    if (/\/admin(\/|$)/.test(path)) return "dashboard";
    if (/^\/o\/[^/]+\/?$/.test(path)) return "hub";
    if (/^\/$|^\/o\/[^/]+\/e\/[^/]+\/?$/.test(path)) return "portal";
    return "dashboard";
  }

  function clearNavFeedback() {
    if (navSkeletonTimer) {
      clearTimeout(navSkeletonTimer);
      navSkeletonTimer = null;
    }
    var bar = document.getElementById("pageProgressBar");
    var skel = document.getElementById("navSkeletonOverlay");
    if (bar) bar.classList.remove("is-active");
    if (skel) {
      skel.classList.remove("is-active");
      if (skel.parentElement) skel.parentElement.classList.remove("is-skeleton-loading");
    }
  }

  function startNavFeedback(href) {
    clearNavFeedback();
    var bar = document.getElementById("pageProgressBar");
    var skel = document.getElementById("navSkeletonOverlay");
    if (bar) bar.classList.add("is-active");
    if (skel) skel.setAttribute("data-skeleton-active", detectSkeletonVariant(href));
    navSkeletonTimer = setTimeout(function () {
      if (skel) {
        skel.classList.add("is-active");
        if (skel.parentElement) skel.parentElement.classList.add("is-skeleton-loading");
      }
    }, 320);
  }

  function hideActionProgress() {
    if (actionSlowTimer) {
      clearTimeout(actionSlowTimer);
      actionSlowTimer = null;
    }
    if (actionSafetyTimer) {
      clearTimeout(actionSafetyTimer);
      actionSafetyTimer = null;
    }
    var modal = document.getElementById("actionProgressModal");
    if (modal) closeModal(modal, true);
  }

  function showActionProgress(titleText, messageText, onTimeout) {
    hideActionProgress();
    var bar = document.getElementById("pageProgressBar");
    if (bar) bar.classList.add("is-active");
    var modal = document.getElementById("actionProgressModal");
    var titleEl = document.getElementById("actionProgressTitle");
    var msgEl = document.getElementById("actionProgressMessage");
    var hintEl = document.getElementById("actionProgressHint");
    if (titleEl) titleEl.textContent = titleText || "Processing Request";
    if (msgEl) msgEl.textContent = messageText || "Please wait while we finish your request...";
    if (hintEl) hintEl.classList.add("hidden");
    if (modal) openModal(modal);
    actionSlowTimer = setTimeout(function () {
      if (hintEl) hintEl.classList.remove("hidden");
    }, 5000);
    actionSafetyTimer = setTimeout(function () {
      hideActionProgress();
      clearNavFeedback();
      if (typeof onTimeout === "function") onTimeout();
    }, 30000);
  }

  window.addEventListener("pageshow", function () {
    clearNavFeedback();
    hideActionProgress();
    document.querySelectorAll('form button[type="submit"][data-submitting="1"], #confirmModalExecute[data-submitting="1"]').forEach(clearButtonLoading);
  });

  // Simple CSV line splitter respecting quotes
  function parseCSVLine(line) {
    var cols = [];
    var cur = "";
    var inQuotes = false;
    for (var i = 0; i < line.length; i++) {
      var ch = line.charAt(i);
      if (ch === '"') {
        if (inQuotes && line.charAt(i + 1) === '"') {
          cur += '"';
          i++;
        } else {
          inQuotes = !inQuotes;
        }
      } else if (ch === "," && !inQuotes) {
        cols.push(cur.trim());
        cur = "";
      } else {
        cur += ch;
      }
    }
    cols.push(cur.trim());
    return cols;
  }

  document.addEventListener("DOMContentLoaded", function () {
    // Navbar subtle scroll shadow
    var navbar = document.querySelector(".navbar");
    if (navbar) {
      var syncScrollState = function () {
        navbar.classList.toggle("is-scrolled", window.scrollY > 4);
      };
      syncScrollState();
      window.addEventListener("scroll", syncScrollState, { passive: true });
    }

    // Public Navbar mobile hamburger menu
    var pubToggle = document.getElementById("publicNavToggle");
    var pubLinks = document.getElementById("publicNavLinks");
    if (pubToggle && pubLinks) {
      pubToggle.addEventListener("click", function () {
        var open = pubLinks.classList.toggle("is-open");
        pubToggle.setAttribute("aria-expanded", open ? "true" : "false");
      });
    }

    // Collapsible Admin Sidebar (desktop collapse + mobile slide-over drawer)
    var adminShell = document.getElementById("adminShell");
    var collapseBtn = document.getElementById("sidebarCollapseBtn");
    var mobileToggle = document.getElementById("sidebarMobileToggle");
    var sidebarBackdrop = document.getElementById("sidebarBackdrop");

    if (adminShell) {
      try {
        if (localStorage.getItem("chaguzi_sidebar_collapsed") === "1" && window.innerWidth > 1024) {
          adminShell.classList.add("is-collapsed");
        }
      } catch (_) {}

      if (collapseBtn) {
        collapseBtn.addEventListener("click", function () {
          var collapsed = adminShell.classList.toggle("is-collapsed");
          collapseBtn.setAttribute("aria-label", collapsed ? "Expand sidebar" : "Collapse sidebar");
          try {
            localStorage.setItem("chaguzi_sidebar_collapsed", collapsed ? "1" : "0");
          } catch (_) {}
        });
      }

      function setMobileSidebar(open) {
        adminShell.classList.toggle("is-mobile-open", open);
        if (mobileToggle) mobileToggle.setAttribute("aria-expanded", open ? "true" : "false");
        document.body.classList.toggle("modal-open", open);
      }

      if (mobileToggle) {
        mobileToggle.addEventListener("click", function () {
          setMobileSidebar(!adminShell.classList.contains("is-mobile-open"));
        });
      }
      if (sidebarBackdrop) {
        sidebarBackdrop.addEventListener("click", function () {
          setMobileSidebar(false);
        });
      }
      window.addEventListener("resize", function () {
        if (window.innerWidth > 1024 && adminShell.classList.contains("is-mobile-open")) {
          setMobileSidebar(false);
        }
      });
    }

    // Navigation progress bar + per-page slow-load skeleton overlay (GET links only)
    document.querySelectorAll('a[href^="/"]').forEach(function (link) {
      if (link.hasAttribute("data-no-skeleton")) return;
      if (link.getAttribute("target") === "_blank") return;
      var href = link.getAttribute("href") || "";
      if (href.charAt(0) !== "/" || href.indexOf("/logout") !== -1 || /\.(pdf|csv)(\?|$)/i.test(href)) return;
      link.addEventListener("click", function (e) {
        if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return;
        startNavFeedback(href);
      });
    });

    // Media skeleton image fade-in & broken-image initials fallback
    document.querySelectorAll(".media-skeleton img").forEach(function (img) {
      var wrap = img.closest(".media-skeleton");
      var fallback = wrap ? wrap.querySelector(".avatar-fallback, .candidate-photo-placeholder") : null;
      var showLoaded = function () {
        if (wrap) wrap.classList.add("media-loaded");
      };
      var showFallback = function () {
        img.classList.add("hidden");
        if (fallback) fallback.classList.remove("hidden");
        if (wrap) wrap.classList.add("media-loaded");
      };
      if (img.complete) {
        if (img.naturalWidth > 0) showLoaded();
        else showFallback();
      } else {
        img.addEventListener("load", showLoaded);
        img.addEventListener("error", showFallback);
      }
    });

    // Flash messages: promote ALL outcomes (success, danger/error, info) to modal so users always see what happened
    document.querySelectorAll(".toast-item").forEach(function (toast) {
      var fType = (toast.getAttribute("data-flash-type") || "info").toLowerCase();
      var fMsg = toast.getAttribute("data-flash-msg") || "";
      var inviteMatch = fMsg.match(/(\/o\/[^\s]+\/admin\/accept-invite\?token=[a-f0-9]+)/i);
      var fm = document.getElementById("flashAlertModal");

      if (fm && fMsg !== "") {
        var card = fm.querySelector(".modal-card");
        var title = document.getElementById("flashAlertModalTitle");
        var body = document.getElementById("flashAlertModalMessage");
        var copyWrap = document.getElementById("flashAlertCopyWrap");
        var copyVal = document.getElementById("flashAlertCopyValue");
        var copyBtn = document.getElementById("flashAlertCopyBtn");
        var closeBtnEl = document.getElementById("flashAlertCloseBtn");
        var isErr = fType === "danger" || fType === "error";
        var isSuccess = fType === "success";
        if (card) {
          card.classList.remove("modal-tone-danger", "modal-tone-accent", "modal-tone-success", "modal-tone-neutral");
          if (isErr) card.classList.add("modal-tone-danger");
          else if (isSuccess || inviteMatch) card.classList.add("modal-tone-success");
          else card.classList.add("modal-tone-neutral");
        }
        if (title) {
          if (isErr) title.textContent = "Action Required";
          else if (inviteMatch) title.textContent = "Invitation Link Ready";
          else if (isSuccess) title.textContent = "Done";
          else title.textContent = "Notice";
        }
        if (closeBtnEl) {
          closeBtnEl.classList.remove("btn-accent", "btn-danger");
          if (isErr) closeBtnEl.classList.add("btn-danger");
          else if (isSuccess || inviteMatch) closeBtnEl.classList.add("btn-accent");
        }
        if (body) body.textContent = fMsg;
        if (copyWrap && copyVal && copyBtn && inviteMatch) {
          var valToCopy = window.location.origin + inviteMatch[1];
          copyVal.textContent = valToCopy;
          copyWrap.classList.remove("hidden");
          copyBtn.textContent = "Copy Link";
          copyBtn.classList.remove("is-copied");
          copyBtn.onclick = function () {
            copyText(valToCopy, function () {
              copyBtn.textContent = "Copied";
              copyBtn.classList.add("is-copied");
            });
          };
        } else if (copyWrap) {
          copyWrap.classList.add("hidden");
        }
        toast.remove();
        openModal(fm);
        return;
      }

      var closeBtn = toast.querySelector(".toast-close");
      if (closeBtn) {
        closeBtn.addEventListener("click", function () {
          dismissToast(toast);
        });
      }
    });

    // Safe image fallback without inline onerror
    document.querySelectorAll("img[data-fallback]").forEach(function (img) {
      img.addEventListener("error", function () {
        var fallback = img.getAttribute("data-fallback");
        if (fallback && img.src !== fallback) {
          img.src = fallback;
        }
      });
    });

    // Initialize accessible custom dropdowns & password visibility toggles
    document.querySelectorAll("select.form-control").forEach(initCustomSelect);
    document.querySelectorAll('input[type="password"].form-control').forEach(initPasswordToggle);

    // Auto-slug helper for workspace and election creation forms
    document.querySelectorAll("[data-slug-source]").forEach(function (sourceEl) {
      var targetID = sourceEl.getAttribute("data-slug-source");
      var targetEl = targetID ? document.getElementById(targetID) : null;
      if (!targetEl) return;

      targetEl.addEventListener("input", function () {
        targetEl.dataset.manualEdit = targetEl.value.trim() !== "" ? "1" : "";
      });
      sourceEl.addEventListener("input", function () {
        if (targetEl.dataset.manualEdit === "1") return;
        targetEl.value = slugifyValue(sourceEl.value);
      });
    });

    // Returning organization quick-jump redirect
    var quickJumpForm = document.getElementById("orgQuickJumpForm");
    if (quickJumpForm) {
      quickJumpForm.addEventListener("submit", function (e) {
        e.preventDefault();
        var input = document.getElementById("orgQuickJumpSlug");
        var slug = slugifyValue(input ? input.value : "");
        if (!slug) {
          if (input) input.focus();
          return;
        }
        var btn = quickJumpForm.querySelector('button[type="submit"]');
        if (btn) setButtonLoading(btn, "Opening...");
        startNavFeedback(window.location.pathname);
        window.location.href = "/o/" + encodeURIComponent(slug) + "/admin/login";
      });
    }

    // OTP numeric input sanitizer (handles copy-paste with spaces/hyphens)
    document.querySelectorAll(".otp-input").forEach(function (otpEl) {
      otpEl.addEventListener("input", function () {
        var digits = otpEl.value.replace(/\D+/g, "").slice(0, 6);
        if (otpEl.value !== digits) {
          otpEl.value = digits;
        }
      });
    });

    // OTP Countdown Timer
    document.querySelectorAll("[data-countdown-seconds]").forEach(function (el) {
      var remaining = parseInt(el.getAttribute("data-countdown-seconds") || "600", 10);
      if (isNaN(remaining) || remaining <= 0) return;
      var tick = function () {
        if (remaining <= 0) {
          el.classList.add("is-expired");
          el.textContent = "Code expired — request a new verification code.";
          return;
        }
        var m = Math.floor(remaining / 60);
        var s = remaining % 60;
        var formatted = m + ":" + (s < 10 ? "0" + s : s);
        var strong = el.querySelector("strong");
        if (strong) strong.textContent = formatted;
        remaining--;
        setTimeout(tick, 1000);
      };
      tick();
    });

    // Print receipt button
    document.querySelectorAll("[data-print-page]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        window.print();
      });
    });

    // Progressive list preview ("Show more" / "Show all")
    document.querySelectorAll("[data-preview-list]").forEach(function (container) {
      var limit = parseInt(container.getAttribute("data-preview-list") || "6", 10);
      var noun = container.getAttribute("data-preview-noun") || "items";
      var items = Array.prototype.slice.call(container.querySelectorAll('[data-preview-item="1"]'));
      if (isNaN(limit) || items.length <= limit) return;

      var shown = limit;
      var footer = document.createElement("div");
      var isCompact = container.classList.contains("sidebar-election-list");
      footer.className = "preview-footer" + (isCompact ? " preview-footer-compact" : "");

      var statusSpan = document.createElement("span");
      var actions = document.createElement("div");
      actions.className = "preview-footer-actions";
      var moreBtn = document.createElement("button");
      moreBtn.type = "button";
      moreBtn.className = "btn-sm-edit";
      actions.appendChild(moreBtn);
      footer.appendChild(statusSpan);
      footer.appendChild(actions);
      container.insertAdjacentElement("afterend", footer);

      function renderPreview() {
        items.forEach(function (it, idx) {
          it.classList.toggle("hidden", idx >= shown);
        });
        if (shown >= items.length) {
          statusSpan.textContent = "Showing all " + items.length + " " + noun;
          moreBtn.textContent = "Show less";
        } else {
          statusSpan.textContent = "Showing " + shown + " of " + items.length + " " + noun;
          moreBtn.textContent = "Show all (" + items.length + ")";
        }
      }

      moreBtn.addEventListener("click", function () {
        shown = shown >= items.length ? limit : items.length;
        renderPreview();
      });
      renderPreview();
    });

    // Progressive table preview + integrated live filtering
    var tableControllers = {};

    document.querySelectorAll("table[data-preview-limit]").forEach(function (table) {
      var limit = parseInt(table.getAttribute("data-preview-limit") || "10", 10);
      var step = parseInt(table.getAttribute("data-preview-step") || "20", 10);
      var noun = table.getAttribute("data-preview-noun") || "rows";
      var rows = Array.prototype.slice.call(table.querySelectorAll("tbody tr[data-filter-row]"));
      if (isNaN(limit) || rows.length <= limit) return;

      var shown = limit;
      var filtering = false;
      var wrap = table.closest(".table-responsive") || table;
      var footer = document.createElement("div");
      footer.className = "preview-footer";

      var statusSpan = document.createElement("span");
      var actions = document.createElement("div");
      actions.className = "preview-footer-actions";

      var moreBtn = document.createElement("button");
      moreBtn.type = "button";
      moreBtn.className = "btn-sm-edit";

      var allBtn = document.createElement("button");
      allBtn.type = "button";
      allBtn.className = "btn-sm-edit";

      actions.appendChild(moreBtn);
      actions.appendChild(allBtn);
      footer.appendChild(statusSpan);
      footer.appendChild(actions);
      wrap.insertAdjacentElement("afterend", footer);

      function apply() {
        if (filtering) {
          footer.classList.add("hidden");
          return;
        }
        footer.classList.remove("hidden");
        rows.forEach(function (row, idx) {
          row.classList.toggle("hidden", idx >= shown);
        });
        statusSpan.textContent = "Showing " + Math.min(shown, rows.length) + " of " + rows.length + " " + noun;
        var hasMore = shown < rows.length;
        moreBtn.classList.toggle("hidden", !hasMore);
        if (hasMore) {
          var nextChunk = Math.min(step, rows.length - shown);
          moreBtn.textContent = "Show " + nextChunk + " more";
          allBtn.textContent = "Show all";
        } else {
          allBtn.textContent = "Show fewer";
        }
      }

      moreBtn.addEventListener("click", function () {
        shown = Math.min(rows.length, shown + step);
        apply();
      });
      allBtn.addEventListener("click", function () {
        shown = shown >= rows.length ? limit : rows.length;
        apply();
      });

      if (table.id) {
        tableControllers[table.id] = function (isFiltering) {
          filtering = isFiltering;
          apply();
        };
      }
      apply();
    });

    // Live table filtering for candidates, voter roll, and audit log
    document.querySelectorAll("[data-table-filter]").forEach(function (input) {
      var tableID = input.getAttribute("data-table-filter");
      var table = tableID ? document.getElementById(tableID) : null;
      if (!table) return;

      var rows = Array.prototype.slice.call(table.querySelectorAll("tbody tr[data-filter-row]"));
      var emptyRow = table.querySelector("tbody tr[data-filter-empty]");

      input.addEventListener("input", function () {
        var q = input.value.toLowerCase().trim();
        var visible = 0;
        if (q === "" && tableControllers[tableID]) {
          tableControllers[tableID](false);
          if (emptyRow) emptyRow.classList.add("hidden");
          return;
        }
        if (tableControllers[tableID]) {
          tableControllers[tableID](true);
        }
        rows.forEach(function (row) {
          var hay = (row.getAttribute("data-filter-text") || row.textContent || "").toLowerCase();
          var match = hay.indexOf(q) !== -1;
          row.classList.toggle("hidden", !match);
          if (match) visible++;
        });
        if (emptyRow) {
          emptyRow.classList.toggle("hidden", !(q !== "" && visible === 0));
        }
      });
    });

    // Live Image Upload Preview (client-side format & 4MB validation)
    document.querySelectorAll("[data-image-preview]").forEach(function (input) {
      var boxID = input.getAttribute("data-image-preview");
      var box = boxID ? document.getElementById(boxID) : null;
      if (!box) return;

      input.addEventListener("change", function () {
        box.textContent = "";
        box.classList.remove("is-error");
        var file = input.files && input.files[0];
        if (!file) {
          box.classList.add("hidden");
          return;
        }
        box.classList.remove("hidden");
        var allowed = file.type === "image/jpeg" || file.type === "image/png";
        var maxBytes = 4 * 1024 * 1024;
        if (!allowed) {
          box.classList.add("is-error");
          box.textContent = "Please upload a JPEG or PNG photo (SVG files are not allowed).";
          input.value = "";
          return;
        }
        if (file.size > maxBytes) {
          box.classList.add("is-error");
          box.textContent = "Image exceeds the 4 MB limit (" + (file.size / (1024 * 1024)).toFixed(1) + " MB). Choose a smaller photo.";
          input.value = "";
          return;
        }
        var reader = new FileReader();
        reader.onload = function (ev) {
          var wrap = document.createElement("div");
          wrap.className = "upload-preview-media";
          var img = document.createElement("img");
          img.className = "upload-preview-thumb";
          img.alt = "Selected photo preview";
          img.src = String(ev.target.result || "");
          var meta = document.createElement("div");
          meta.className = "upload-preview-meta";
          var title = document.createElement("strong");
          title.textContent = file.name;
          var size = document.createElement("span");
          size.textContent = Math.max(1, Math.round(file.size / 1024)) + " KB · Ready to upload";
          meta.appendChild(title);
          meta.appendChild(size);
          wrap.appendChild(img);
          wrap.appendChild(meta);
          box.appendChild(wrap);
        };
        reader.readAsDataURL(file);
      });
    });

    // Live CSV Voter Roll Preview (row count + first 3 rows)
    document.querySelectorAll("[data-csv-preview]").forEach(function (input) {
      var boxID = input.getAttribute("data-csv-preview");
      var box = boxID ? document.getElementById(boxID) : null;
      if (!box) return;

      input.addEventListener("change", function () {
        box.textContent = "";
        box.classList.remove("is-error");
        var file = input.files && input.files[0];
        if (!file) {
          box.classList.add("hidden");
          return;
        }
        box.classList.remove("hidden");
        var reader = new FileReader();
        reader.onload = function (ev) {
          var text = String(ev.target.result || "");
          var lines = text.split(/\r?\n/).filter(function (l) {
            return l.trim() !== "";
          });
          if (lines.length === 0) {
            box.classList.add("is-error");
            box.textContent = "This CSV file appears to be empty.";
            return;
          }
          var headerCols = parseCSVLine(lines[0]);
          var hasHeader = headerCols.some(function (h) {
            return h.toLowerCase().indexOf("email") !== -1;
          });
          var dataLines = hasHeader ? lines.slice(1) : lines;
          var summary = document.createElement("div");
          summary.textContent = "Detected " + dataLines.length + " voter row(s) in " + file.name + (dataLines.length > 3 ? " (previewing first 3):" : ":");
          box.appendChild(summary);

          if (dataLines.length > 0) {
            var tbl = document.createElement("table");
            tbl.className = "csv-preview-table";
            var thead = document.createElement("thead");
            var htr = document.createElement("tr");
            var cols = hasHeader ? headerCols : ["email", "full_name", "tags"];
            cols.slice(0, 3).forEach(function (c) {
              var th = document.createElement("th");
              th.textContent = c;
              htr.appendChild(th);
            });
            thead.appendChild(htr);
            tbl.appendChild(thead);

            var tbody = document.createElement("tbody");
            dataLines.slice(0, 3).forEach(function (ln) {
              var vals = parseCSVLine(ln);
              var tr = document.createElement("tr");
              for (var i = 0; i < Math.min(3, cols.length); i++) {
                var td = document.createElement("td");
                td.textContent = vals[i] || "—";
                tr.appendChild(td);
              }
              tbody.appendChild(tr);
            });
            tbl.appendChild(tbody);
            box.appendChild(tbl);
          }
        };
        reader.readAsText(file);
      });
    });

    // Close custom dropdowns on outside click (including body-portaled menus), resize, or container scroll
    document.addEventListener("click", function (e) {
      var target = e.target;
      if (target && target.closest && (target.closest(".ch-select") || target.closest(".ch-select-menu-portal"))) {
        return;
      }
      closeAllCustomSelects();
    });
    window.addEventListener("resize", function () {
      closeAllCustomSelects();
    });
    document.querySelectorAll(".table-responsive, .modal-body").forEach(function (wrap) {
      wrap.addEventListener("scroll", function () {
        closeAllCustomSelects();
      }, { passive: true });
    });

    // Modal openers / closers / backdrop / focus trap
    document.querySelectorAll("[data-modal-open]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var id = btn.getAttribute("data-modal-open");
        var modal = document.getElementById(id);
        if (modal) openModal(modal, btn);
      });
    });

    document.querySelectorAll("[data-modal-close]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var overlay = btn.closest(".modal-overlay");
        if (overlay) closeModal(overlay);
      });
    });

    document.querySelectorAll(".modal-overlay").forEach(function (overlay) {
      overlay.addEventListener("click", function (e) {
        if (e.target === overlay) {
          closeModal(overlay);
        }
      });
    });

    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape") {
        if (openSelects.length > 0) {
          closeCustomSelect(openSelects[openSelects.length - 1], true);
          return;
        }
        if (activeModals.length > 0) {
          e.preventDefault();
          closeModal(activeModals[activeModals.length - 1]);
          return;
        }
        if (adminShell && adminShell.classList.contains("is-mobile-open")) {
          adminShell.classList.remove("is-mobile-open");
          document.body.classList.remove("modal-open");
          if (mobileToggle) mobileToggle.setAttribute("aria-expanded", "false");
        }
        return;
      }

      if (e.key === "Tab" && activeModals.length > 0) {
        var topModal = activeModals[activeModals.length - 1];
        var card = topModal.querySelector(".modal-card") || topModal;
        var focusables = getFocusableElements(card);
        if (focusables.length === 0) return;
        var first = focusables[0];
        var last = focusables[focusables.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    });

    // Reusable Detail Preview Modal (candidate manifestos & formatted audit JSON)
    document.querySelectorAll("[data-detail-open]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var modal = document.getElementById("detailPreviewModal");
        if (!modal) return;
        var titleEl = document.getElementById("detailPreviewTitle");
        var subEl = document.getElementById("detailPreviewSubtitle");
        var preEl = document.getElementById("detailPreviewPre");
        var textEl = document.getElementById("detailPreviewText");
        var hashWrap = document.getElementById("detailPreviewHashWrap");
        var hashVal = document.getElementById("detailPreviewHashValue");
        var copyBtn = document.getElementById("detailPreviewCopyBtn");

        if (titleEl) titleEl.textContent = btn.getAttribute("data-detail-title") || "Details";
        var sub = btn.getAttribute("data-detail-subtitle") || "";
        if (subEl) {
          subEl.textContent = sub;
          subEl.classList.toggle("hidden", sub === "");
        }

        var jsonRaw = btn.getAttribute("data-detail-json");
        var textRaw = btn.getAttribute("data-detail-text");
        if (jsonRaw && preEl && textEl) {
          textEl.classList.add("hidden");
          preEl.classList.remove("hidden");
          try {
            preEl.textContent = JSON.stringify(JSON.parse(jsonRaw), null, 2);
          } catch (_) {
            preEl.textContent = jsonRaw;
          }
        } else if (preEl && textEl) {
          preEl.classList.add("hidden");
          textEl.classList.remove("hidden");
          textEl.textContent = textRaw || "";
        }

        var hash = btn.getAttribute("data-detail-hash") || "";
        if (hashWrap && hashVal && copyBtn) {
          hashWrap.classList.toggle("hidden", hash === "");
          hashVal.textContent = hash;
          copyBtn.textContent = "Copy";
          copyBtn.classList.remove("is-copied");
          copyBtn.onclick = function () {
            copyText(hash, function () {
              copyBtn.textContent = "Copied";
              copyBtn.classList.add("is-copied");
            });
          };
        }
        openModal(modal, btn);
      });
    });

    // Confirmation modal wiring with tone, custom label & in-button spinner
    var pendingForm = null;
    var confirmModal = document.getElementById("confirmModal");
    var confirmCard = confirmModal ? confirmModal.querySelector(".modal-card") : null;
    var confirmTitle = document.getElementById("confirmModalTitle");
    var confirmMsg = document.getElementById("confirmModalMessage");
    var confirmExec = document.getElementById("confirmModalExecute");

    document.querySelectorAll("form[data-confirm-message]").forEach(function (form) {
      form.addEventListener("submit", function (e) {
        if (form.dataset.confirmed === "1") return;
        e.preventDefault();
        pendingForm = form;
        var tone = form.getAttribute("data-confirm-tone") || "danger";
        if (confirmTitle) {
          confirmTitle.textContent = form.getAttribute("data-confirm-title") || "Confirm Action";
        }
        if (confirmMsg) {
          confirmMsg.textContent = form.getAttribute("data-confirm-message") || "Are you sure?";
        }
        if (confirmCard) {
          confirmCard.classList.remove("modal-tone-danger", "modal-tone-accent");
          if (tone === "danger") confirmCard.classList.add("modal-tone-danger");
          else if (tone === "accent") confirmCard.classList.add("modal-tone-accent");
        }
        if (confirmExec) {
          clearButtonLoading(confirmExec);
          confirmExec.classList.remove("btn-danger", "btn-accent");
          if (tone === "danger") confirmExec.classList.add("btn-danger");
          else if (tone === "accent") confirmExec.classList.add("btn-accent");
          confirmExec.textContent = form.getAttribute("data-confirm-label") || "Confirm";
        }
        if (confirmModal) {
          var submitter = e.submitter || form.querySelector('button[type="submit"]');
          openModal(confirmModal, submitter);
        }
      });
    });

    if (confirmExec) {
      confirmExec.addEventListener("click", function () {
        if (!pendingForm) return;
        var target = pendingForm;
        pendingForm = null;
        var loadText = target.getAttribute("data-loading-text") || "Working...";
        var titleText = target.getAttribute("data-confirm-title") || "Processing Action";
        if (confirmModal) closeModal(confirmModal, true);
        setButtonLoading(confirmExec, loadText);
        showActionProgress(titleText, loadText, function () {
          clearButtonLoading(confirmExec);
        });
        target.dataset.confirmed = "1";
        target.submit();
      });
    }

    // Read-only-first profile modal toggle
    var enterEditBtn = document.getElementById("enterEditProfileBtn");
    var cancelEditBtn = document.getElementById("cancelEditProfileBtn");
    if (enterEditBtn) {
      enterEditBtn.addEventListener("click", function () {
        var viewPane = document.getElementById("profileViewPane");
        var editForm = document.getElementById("profileEditForm");
        var titleEl = document.getElementById("editProfileModalTitle");
        var subEl = document.getElementById("editProfileModalSubtitle");
        var nameInput = document.getElementById("prof_name");
        if (viewPane) viewPane.classList.add("hidden");
        if (editForm) editForm.classList.remove("hidden");
        if (titleEl) titleEl.textContent = "Edit Profile";
        if (subEl) subEl.textContent = "Update your account details, password, or photo.";
        if (nameInput) nameInput.focus();
      });
    }
    if (cancelEditBtn) {
      cancelEditBtn.addEventListener("click", function () {
        resetProfileModalToView();
      });
    }

    // Prevent double submissions & show clear progress modal (never page skeleton) on POST forms
    document.querySelectorAll("form").forEach(function (form) {
      if (form.hasAttribute("data-confirm-message") || form.id === "orgQuickJumpForm") return;
      form.addEventListener("submit", function (e) {
        if (e.defaultPrevented) return;
        var submitBtn = e.submitter || form.querySelector('button[type="submit"]');
        if (submitBtn && !submitBtn.disabled) {
          var loadText = form.getAttribute("data-loading-text") || "Saving...";
          var progressTitle = form.getAttribute("data-progress-title") || "Processing Request";
          setButtonLoading(submitBtn, loadText);
          showActionProgress(progressTitle, loadText, function () {
            if (document.contains(submitBtn)) {
              clearButtonLoading(submitBtn);
            }
          });
        }
      });
    });

    // Copy-to-clipboard buttons
    document.querySelectorAll("[data-copy-text]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var raw = btn.getAttribute("data-copy-text") || "";
        var text = btn.getAttribute("data-copy-absolute") === "1" && raw.charAt(0) === "/"
          ? window.location.origin + raw
          : raw;
        var originalLabel = btn.getAttribute("data-copy-label") || btn.textContent;
        btn.setAttribute("data-copy-label", originalLabel);
        copyText(text, function () {
          btn.textContent = "Copied";
          btn.classList.add("is-copied");
          setTimeout(function () {
            btn.textContent = originalLabel;
            btn.classList.remove("is-copied");
          }, 1800);
        });
      });
    });

    // Category filter pills & Candidate live search
    var activeCat = "all";
    var searchInput = document.getElementById("candidateSearchInput");
    var searchEmpty = document.getElementById("candidateSearchEmpty");

    function applyPortalFilters() {
      var q = searchInput ? searchInput.value.toLowerCase().trim() : "";
      var visibleTotal = 0;

      document.querySelectorAll(".category-section").forEach(function (sec) {
        var catMatch = activeCat === "all" || sec.getAttribute("data-cat-slug") === activeCat;
        if (!catMatch) {
          sec.classList.add("hidden");
          sec.classList.remove("section-reveal");
          return;
        }

        var cards = sec.querySelectorAll(".cand-item-card");
        var visibleInSection = 0;
        cards.forEach(function (card) {
          var name = (card.getAttribute("data-name") || "").toLowerCase();
          var pos = (card.getAttribute("data-position") || "").toLowerCase();
          var match = q === "" || name.indexOf(q) !== -1 || pos.indexOf(q) !== -1;
          card.classList.toggle("hidden", !match);
          if (match) visibleInSection++;
        });

        var showSection = q === "" || visibleInSection > 0;
        sec.classList.toggle("hidden", !showSection);
        if (showSection) {
          sec.classList.add("section-reveal");
          visibleTotal += visibleInSection;
        } else {
          sec.classList.remove("section-reveal");
        }
      });

      if (searchEmpty) {
        searchEmpty.classList.toggle("hidden", !(q !== "" && visibleTotal === 0));
      }
    }

    document.querySelectorAll("[data-filter-cat]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        activeCat = btn.getAttribute("data-filter-cat") || "all";
        document.querySelectorAll("[data-filter-cat]").forEach(function (b) {
          b.classList.remove("active");
        });
        btn.classList.add("active");
        applyPortalFilters();
      });
    });

    if (searchInput) {
      searchInput.addEventListener("input", applyPortalFilters);
    }

    // Notice modal helper
    window.showNoticeModal = function (title, message) {
      var m = document.getElementById("noticeModal");
      var t = document.getElementById("noticeModalTitle");
      var b = document.getElementById("noticeModalMessage");
      if (t) t.textContent = title;
      if (b) b.textContent = message;
      if (m) openModal(m);
    };

    // Edit category modal population
    document.querySelectorAll("[data-edit-category]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var form = document.getElementById("editCategoryForm");
        var nameInput = document.getElementById("editCategoryName");
        var descInput = document.getElementById("editCategoryDesc");
        var modal = document.getElementById("editCategoryModal");
        if (form) form.action = btn.getAttribute("data-action") || "";
        if (nameInput) nameInput.value = btn.getAttribute("data-name") || "";
        if (descInput) descInput.value = btn.getAttribute("data-desc") || "";
        if (modal) openModal(modal, btn);
      });
    });

    // Auto-open profile modal when routed with ?open=profile
    try {
      var params = new URLSearchParams(window.location.search);
      if (params.get("open") === "profile") {
        var pm = document.getElementById("editProfileModal");
        if (pm) openModal(pm);
      }
    } catch (_) {}

    // Progress bar widths from data-width attribute (animated via rAF)
    window.requestAnimationFrame(function () {
      document.querySelectorAll(".progress-fill[data-width]").forEach(function (el) {
        var w = parseFloat(el.getAttribute("data-width") || "0");
        if (!isNaN(w)) {
          el.style.width = Math.min(100, Math.max(0, w)).toFixed(1) + "%";
        }
      });
    });
  });

  // Inject CSRF header on HTMX requests
  document.addEventListener("htmx:configRequest", function (evt) {
    var tok = csrfToken();
    if (tok) {
      evt.detail.headers["X-CSRF-Token"] = tok;
    }
  });
})();
