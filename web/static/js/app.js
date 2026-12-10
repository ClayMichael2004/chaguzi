(function () {
  "use strict";

  function csrfToken() {
    var meta = document.querySelector('meta[name="csrf-token"]');
    return meta ? meta.getAttribute("content") : "";
  }

  // Expose helper for ballot-crypto / fetch calls
  window.chaguziCSRF = csrfToken;

  // Auto-dismiss flash toasts
  document.addEventListener("DOMContentLoaded", function () {
    document.querySelectorAll(".toast-item").forEach(function (toast) {
      var closeBtn = toast.querySelector(".toast-close");
      if (closeBtn) {
        closeBtn.addEventListener("click", function () {
          toast.remove();
        });
      }
      setTimeout(function () {
        toast.style.opacity = "0";
        setTimeout(function () {
          toast.remove();
        }, 250);
      }, 4500);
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

    // Modal openers / closers
    document.querySelectorAll("[data-modal-open]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var id = btn.getAttribute("data-modal-open");
        var modal = document.getElementById(id);
        if (modal) modal.classList.add("active");
      });
    });

    document.querySelectorAll("[data-modal-close]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var overlay = btn.closest(".modal-overlay");
        if (overlay) overlay.classList.remove("active");
      });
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
          confirmModal.classList.add("active");
        }
      });
    });

    if (confirmExec) {
      confirmExec.addEventListener("click", function () {
        if (pendingForm) {
          var target = pendingForm;
          pendingForm = null;
          if (confirmModal) confirmModal.classList.remove("active");
          target.dataset.confirmed = "1";
          target.submit();
        }
      });
    }

    // Category filter pills
    document.querySelectorAll("[data-filter-cat]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var cat = btn.getAttribute("data-filter-cat");
        document.querySelectorAll("[data-filter-cat]").forEach(function (b) {
          b.classList.remove("active");
        });
        btn.classList.add("active");
        document.querySelectorAll(".category-section").forEach(function (sec) {
          if (cat === "all" || sec.getAttribute("data-cat-slug") === cat) {
            sec.style.display = "block";
          } else {
            sec.style.display = "none";
          }
        });
      });
    });

    // Candidate live search
    var searchInput = document.getElementById("candidateSearchInput");
    if (searchInput) {
      searchInput.addEventListener("input", function () {
        var q = searchInput.value.toLowerCase().trim();
        document.querySelectorAll(".cand-item-card").forEach(function (card) {
          var name = (card.getAttribute("data-name") || "").toLowerCase();
          var pos = (card.getAttribute("data-position") || "").toLowerCase();
          card.style.display = name.indexOf(q) !== -1 || pos.indexOf(q) !== -1 ? "flex" : "none";
        });
      });
    }

    // Notice modal helper
    window.showNoticeModal = function (title, message) {
      var m = document.getElementById("noticeModal");
      var t = document.getElementById("noticeModalTitle");
      var b = document.getElementById("noticeModalMessage");
      if (t) t.textContent = title;
      if (b) b.textContent = message;
      if (m) m.classList.add("active");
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
        if (modal) modal.classList.add("active");
      });
    });

    // Progress bar widths from data-width attribute (no inline style injection)
    document.querySelectorAll(".progress-fill[data-width]").forEach(function (el) {
      var w = parseFloat(el.getAttribute("data-width") || "0");
      if (!isNaN(w)) {
        el.style.width = Math.min(100, Math.max(0, w)).toFixed(1) + "%";
      }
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
