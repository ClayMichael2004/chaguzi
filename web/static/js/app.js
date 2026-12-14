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

  function openModal(modal, triggerEl) {
    if (!modal) return;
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

  function closeModal(modal) {
    if (!modal) return;
    closeAllCustomSelects();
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

  // Custom Accessible Dropdown Engine (.ch-select)
  var openSelects = [];

  function closeCustomSelect(wrapper, restoreFocus) {
    if (!wrapper || !wrapper.classList.contains("open")) return;
    wrapper.classList.remove("open", "is-up");
    var trigger = wrapper.querySelector(".ch-select-trigger");
    var menu = wrapper.querySelector(".ch-select-menu");
    if (trigger) {
      trigger.setAttribute("aria-expanded", "false");
      if (restoreFocus) trigger.focus();
    }
    if (menu) {
      menu.style.position = "";
      menu.style.top = "";
      menu.style.bottom = "";
      menu.style.left = "";
      menu.style.width = "";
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
    var rect = trigger.getBoundingClientRect();
    var spaceBelow = window.innerHeight - rect.bottom;
    var spaceAbove = rect.top;
    var menuHeight = Math.min(240, menu.scrollHeight || 200);
    var shouldFlip = spaceBelow < menuHeight + 16 && spaceAbove > spaceBelow;

    wrapper.classList.toggle("is-up", shouldFlip);

    // Escape overflow clipping inside horizontal scroll tables and scrollable modal bodies.
    if (wrapper.closest(".table-responsive") || wrapper.closest(".modal-body")) {
      var minW = Math.max(rect.width, 180);
      menu.style.position = "fixed";
      menu.style.left = Math.max(8, Math.min(rect.left, window.innerWidth - minW - 8)) + "px";
      menu.style.width = minW + "px";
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

  // Re-enable submit buttons if browser restores page from bfcache
  window.addEventListener("pageshow", function () {
    document.querySelectorAll('form button[type="submit"][data-submitting="1"]').forEach(function (btn) {
      btn.disabled = false;
      btn.removeAttribute("aria-busy");
      delete btn.dataset.submitting;
    });
  });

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

    // Auto-dismiss flash toasts with pause on hover
    document.querySelectorAll(".toast-item").forEach(function (toast) {
      var closeBtn = toast.querySelector(".toast-close");
      var timer = setTimeout(function () {
        dismissToast(toast);
      }, 4500);

      toast.addEventListener("mouseenter", function () {
        clearTimeout(timer);
      });
      toast.addEventListener("mouseleave", function () {
        timer = setTimeout(function () {
          dismissToast(toast);
        }, 2500);
      });
      if (closeBtn) {
        closeBtn.addEventListener("click", function () {
          clearTimeout(timer);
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
        rows.forEach(function (row) {
          var hay = (row.getAttribute("data-filter-text") || row.textContent || "").toLowerCase();
          var match = q === "" || hay.indexOf(q) !== -1;
          row.classList.toggle("hidden", !match);
          if (match) visible++;
        });
        if (emptyRow) {
          emptyRow.classList.toggle("hidden", !(q !== "" && visible === 0));
        }
      });
    });

    // Close custom dropdowns on outside click, resize, or scrollable container scroll
    document.addEventListener("click", function (e) {
      if (!e.target.closest || !e.target.closest(".ch-select")) {
        closeAllCustomSelects();
      }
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

    // Confirmation modal wiring for forms with data-confirm-message
    var pendingForm = null;
    var confirmModal = document.getElementById("confirmModal");
    var confirmTitle = document.getElementById("confirmModalTitle");
    var confirmMsg = document.getElementById("confirmModalMessage");
    var confirmExec = document.getElementById("confirmModalExecute");

    document.querySelectorAll("form[data-confirm-message]").forEach(function (form) {
      form.addEventListener("submit", function (e) {
        if (form.dataset.confirmed === "1") return;
        e.preventDefault();
        pendingForm = form;
        if (confirmTitle) {
          confirmTitle.textContent = form.getAttribute("data-confirm-title") || "Confirm Action";
        }
        if (confirmMsg) {
          confirmMsg.textContent = form.getAttribute("data-confirm-message") || "Are you sure?";
        }
        if (confirmModal) {
          var submitter = e.submitter || form.querySelector('button[type="submit"]');
          openModal(confirmModal, submitter);
        }
      });
    });

    if (confirmExec) {
      confirmExec.addEventListener("click", function () {
        if (pendingForm) {
          var target = pendingForm;
          pendingForm = null;
          confirmExec.disabled = true;
          if (confirmModal) closeModal(confirmModal);
          target.dataset.confirmed = "1";
          target.submit();
        }
      });
    }

    // Prevent accidental double submissions on standard POST forms
    document.querySelectorAll("form").forEach(function (form) {
      if (form.hasAttribute("data-confirm-message") || form.id === "orgQuickJumpForm") return;
      form.addEventListener("submit", function (e) {
        if (e.defaultPrevented) return;
        var submitBtn = form.querySelector('button[type="submit"]');
        if (submitBtn && !submitBtn.disabled) {
          submitBtn.disabled = true;
          submitBtn.dataset.submitting = "1";
          submitBtn.setAttribute("aria-busy", "true");
          setTimeout(function () {
            if (document.contains(submitBtn)) {
              submitBtn.disabled = false;
              submitBtn.removeAttribute("aria-busy");
              delete submitBtn.dataset.submitting;
            }
          }, 8000);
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

        var markCopied = function () {
          btn.textContent = "Copied";
          btn.classList.add("is-copied");
          setTimeout(function () {
            btn.textContent = originalLabel;
            btn.classList.remove("is-copied");
          }, 1800);
        };

        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(text).then(markCopied).catch(function () {});
        } else {
          var tmp = document.createElement("textarea");
          tmp.value = text;
          tmp.className = "sr-only";
          document.body.appendChild(tmp);
          tmp.select();
          try {
            document.execCommand("copy");
            markCopied();
          } catch (_) {}
          tmp.remove();
        }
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
