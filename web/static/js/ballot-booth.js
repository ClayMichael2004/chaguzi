(function () {
  "use strict";

  document.addEventListener("DOMContentLoaded", function () {
    var booth = document.getElementById("ballotBooth");
    if (!booth) return;

    var orgSlug = booth.getAttribute("data-org-slug");
    var electionSlug = booth.getAttribute("data-election-slug");
    var electionID = booth.getAttribute("data-election-id");
    var electionPub = booth.getAttribute("data-election-pub");
    var storageKey = "chaguzi_pending_ballot_" + electionID;
    var draftKey = "chaguzi_draft_selections_" + electionID;
    var networkBanner = document.getElementById("networkStatusBanner");

    var selections = {}; // positionID -> { candidateID, candidateName, abstain }
    var sections = Array.prototype.slice.call(document.querySelectorAll(".ballot-position-section"));
    var reviewBtn = document.getElementById("openReviewBtn");
    var statusLabel = document.getElementById("ballotProgressText");
    var hintLabel = document.getElementById("ballotHintText");
    var progressFill = document.getElementById("ballotMiniFill");
    var reviewModal = document.getElementById("reviewBallotModal");
    var reviewList = document.getElementById("reviewSummaryList");
    var reviewBackBtn = document.getElementById("reviewBackBtn");
    var finalSubmitBtn = document.getElementById("confirmCastBallotBtn");
    var castStatusBox = document.getElementById("castStatusBanner");
    var castStepsBox = document.getElementById("castProgressSteps");

    function showReviewModal(trigger) {
      if (!reviewModal) return;
      if (window.chaguziOpenModal) {
        window.chaguziOpenModal(reviewModal, trigger);
      } else {
        reviewModal.classList.add("active");
      }
    }

    function setCastStep(stepKey, state) {
      if (!castStepsBox) return;
      castStepsBox.classList.remove("hidden");
      var el = castStepsBox.querySelector('[data-cast-step="' + stepKey + '"]');
      if (!el) return;
      el.classList.remove("is-active", "is-done", "is-error");
      if (state) el.classList.add("is-" + state);
    }

    function resetCastSteps() {
      if (!castStepsBox) return;
      castStepsBox.classList.add("hidden");
      castStepsBox.querySelectorAll(".cast-step").forEach(function (el) {
        el.classList.remove("is-active", "is-done", "is-error");
      });
    }

    function setModalLocked(locked) {
      if (reviewModal) {
        if (locked) reviewModal.setAttribute("data-modal-locked", "1");
        else reviewModal.removeAttribute("data-modal-locked");
      }
      if (reviewBackBtn) reviewBackBtn.disabled = locked;
    }

    function showStatus(msg, isDanger) {
      if (!castStatusBox) return;
      castStatusBox.classList.remove("hidden", "info", "danger", "success");
      castStatusBox.classList.add(isDanger ? "danger" : "info");
      castStatusBox.textContent = msg;
    }

    function updateProgress() {
      var done = 0;
      sections.forEach(function (sec) {
        if (selections[sec.getAttribute("data-position-id")]) {
          done++;
        }
      });
      if (statusLabel) {
        statusLabel.textContent = done + " of " + sections.length + " positions selected";
      }
      if (hintLabel) {
        hintLabel.textContent = done === sections.length
          ? "All positions selected — ready to cast"
          : "Select all positions to review";
      }
      if (progressFill) {
        var pct = sections.length > 0 ? Math.round((done * 100) / sections.length) : 0;
        progressFill.style.width = pct + "%";
      }
      if (reviewBtn) {
        reviewBtn.disabled = done !== sections.length;
      }
    }

    function updateNetworkBanner() {
      if (!networkBanner) return;
      if (typeof navigator !== "undefined" && navigator.onLine === false) {
        networkBanner.textContent = "You appear to be offline. Your selections are saved on this device — reconnect to cast your vote.";
        networkBanner.classList.remove("hidden");
      } else {
        networkBanner.classList.add("hidden");
        networkBanner.textContent = "";
      }
    }
    window.addEventListener("offline", updateNetworkBanner);
    window.addEventListener("online", updateNetworkBanner);
    updateNetworkBanner();

    function saveDraftSelections() {
      try {
        sessionStorage.setItem(draftKey, JSON.stringify(selections));
      } catch (_) {}
    }

    function restoreDraftSelections() {
      try {
        var raw = sessionStorage.getItem(draftKey);
        if (!raw) return;
        var saved = JSON.parse(raw);
        if (!saved || typeof saved !== "object") return;
        sections.forEach(function (sec) {
          var posID = sec.getAttribute("data-position-id");
          var sel = saved[posID];
          if (!sel) return;
          if (sel.abstain) {
            selections[posID] = { candidateID: "", candidateName: "Abstain", abstain: true };
            refreshSectionUI(posID, "", true);
          } else if (sel.candidateID) {
            var btn = sec.querySelector('[data-select-cand][data-cand-id="' + sel.candidateID + '"]');
            if (btn) {
              var candName = btn.getAttribute("data-cand-name") || sel.candidateName || "Selected Candidate";
              selections[posID] = { candidateID: sel.candidateID, candidateName: candName, abstain: false };
              refreshSectionUI(posID, sel.candidateID, false);
            }
          }
        });
      } catch (_) {}
    }

    function delay(ms) {
      return new Promise(function (resolve) {
        setTimeout(resolve, ms);
      });
    }

    // Slow-network resilient fetch with timeout and automatic retries for idempotent calls.
    async function fetchJSONWithRetry(url, options, maxAttempts, onRetry) {
      var attempts = maxAttempts || 3;
      var backoffs = [1200, 2500, 4000];
      var lastErr = null;
      for (var attempt = 1; attempt <= attempts; attempt++) {
        var controller = typeof AbortController !== "undefined" ? new AbortController() : null;
        var timer = controller ? setTimeout(function () { controller.abort(); }, 20000) : null;
        try {
          var reqOpts = Object.assign({}, options);
          if (controller) reqOpts.signal = controller.signal;
          var res = await fetch(url, reqOpts);
          if (timer) clearTimeout(timer);
          if ((res.status === 502 || res.status === 503 || res.status === 504 || res.status === 429) && attempt < attempts) {
            if (onRetry) onRetry(attempt + 1, attempts);
            await delay(backoffs[attempt - 1] || 2500);
            continue;
          }
          var data = {};
          try {
            data = await res.json();
          } catch (_) {
            if (attempt < attempts) {
              if (onRetry) onRetry(attempt + 1, attempts);
              await delay(backoffs[attempt - 1] || 2500);
              continue;
            }
            throw new Error("Received an incomplete response. Please try again.");
          }
          return { res: res, data: data };
        } catch (err) {
          if (timer) clearTimeout(timer);
          lastErr = err;
          var isTimeout = err && err.name === "AbortError";
          if (attempt < attempts) {
            if (onRetry) onRetry(attempt + 1, attempts, isTimeout);
            await delay(backoffs[attempt - 1] || 2500);
            continue;
          }
          if (isTimeout) {
            throw new Error("Connection timed out on a slow network. Your ballot is safely queued — tap Retry Cast Ballot.");
          }
          throw new Error((err && err.message) || "Network interrupted. Your ballot is safely queued — tap Retry Cast Ballot.");
        }
      }
      throw lastErr || new Error("Network error. Please retry.");
    }

    document.querySelectorAll("[data-select-cand]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var posID = btn.getAttribute("data-pos-id");
        var candID = btn.getAttribute("data-cand-id");
        var candName = btn.getAttribute("data-cand-name");

        selections[posID] = { candidateID: candID, candidateName: candName, abstain: false };
        saveDraftSelections();
        refreshSectionUI(posID, candID, false);
        updateProgress();
      });
    });

    document.querySelectorAll("[data-select-abstain]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var posID = btn.getAttribute("data-pos-id");
        selections[posID] = { candidateID: "", candidateName: "Abstain", abstain: true };
        saveDraftSelections();
        refreshSectionUI(posID, "", true);
        updateProgress();
      });
    });

    function refreshSectionUI(posID, candID, isAbstain) {
      var sec = document.querySelector('.ballot-position-section[data-position-id="' + posID + '"]');
      if (!sec) return;
      sec.querySelectorAll(".candidate-card").forEach(function (card) {
        var cardCand = card.getAttribute("data-cand-id");
        var btn = card.querySelector("[data-select-cand]");
        if (!isAbstain && cardCand === candID) {
          card.classList.add("selected");
          if (btn) {
            btn.classList.add("selected");
            btn.textContent = "Selected";
          }
        } else {
          card.classList.remove("selected");
          if (btn) {
            btn.classList.remove("selected");
            btn.textContent = "Select Candidate";
          }
        }
      });
      var abstainRow = sec.querySelector(".abstain-row");
      var abstainBtn = sec.querySelector("[data-select-abstain]");
      if (abstainRow && abstainBtn) {
        if (isAbstain) {
          abstainRow.classList.add("selected");
          abstainBtn.textContent = "Abstaining";
        } else {
          abstainRow.classList.remove("selected");
          abstainBtn.textContent = "Abstain";
        }
      }
      var statusPill = sec.querySelector(".section-status");
      if (statusPill) {
        statusPill.classList.add("is-selected");
        statusPill.textContent = isAbstain ? "Abstaining" : "Selected";
      }
      var navChip = document.querySelector('.ballot-nav-chip[data-nav-pos="' + posID + '"]');
      if (navChip) {
        navChip.classList.add("is-done");
      }
    }

    if (reviewBtn) {
      reviewBtn.addEventListener("click", function () {
        if (!reviewList) return;
        reviewList.textContent = "";
        sections.forEach(function (sec) {
          var posID = sec.getAttribute("data-position-id");
          var posTitle = sec.getAttribute("data-position-title");
          var sel = selections[posID];
          var row = document.createElement("div");
          row.className = "review-row";
          var left = document.createElement("span");
          left.className = "review-row-label";
          left.textContent = posTitle;
          var right = document.createElement("strong");
          right.className = "review-row-value";
          right.textContent = sel ? sel.candidateName : "None";
          row.appendChild(left);
          row.appendChild(right);
          reviewList.appendChild(row);
        });
        resetCastSteps();
        if (castStatusBox) castStatusBox.classList.add("hidden");
        showReviewModal(reviewBtn);
      });
    }

    function renderResumeSkeleton() {
      if (!reviewList) return;
      reviewList.textContent = "";
      for (var i = 0; i < Math.max(1, sections.length); i++) {
        var bar = document.createElement("div");
        bar.className = "skeleton skeleton-row";
        reviewList.appendChild(bar);
      }
    }

    function serializePending(items) {
      return JSON.stringify(items.map(function (it) {
        return {
          position_id: it.positionID,
          modulus_b64: it.modulusB64,
          token_b64: it.tokenB64,
          blinded_msg_b64: it.blindedMsgB64,
          inv_dec: it.inv.toString(),
          k_len: it.kLen,
          n_dec: it.n.toString(),
          sealed_b64: it.sealedB64
        };
      }));
    }

    function loadPending() {
      try {
        var raw = sessionStorage.getItem(storageKey);
        if (!raw) return null;
        return JSON.parse(raw);
      } catch (e) {
        return null;
      }
    }

    async function submitBundle(pending) {
      var csrf = window.chaguziCSRF ? window.chaguziCSRF() : "";
      var issueURL = "/o/" + orgSlug + "/e/" + electionSlug + "/ballot/issue-tokens";
      var castURL = "/o/" + orgSlug + "/e/" + electionSlug + "/ballot/cast";

      setCastStep("sign", "active");
      showStatus("Confirming your anonymous voting pass...", false);

      var issueResult = await fetchJSONWithRetry(issueURL, {
        method: "POST",
        credentials: "same-origin",
        headers: {
          "Content-Type": "application/json",
          "X-CSRF-Token": csrf
        },
        body: JSON.stringify({
          items: pending.map(function (it) {
            return { position_id: it.position_id, blinded_msg: it.blinded_msg_b64 };
          })
        })
      }, 3, function (nextAttempt, total) {
        showStatus("Slow connection detected — retrying safely (attempt " + nextAttempt + " of " + total + ")...", false);
      });
      var issueRes = issueResult.res;
      var issueData = issueResult.data;
      if (!issueRes.ok || !issueData.signatures) {
        setCastStep("sign", "error");
        throw new Error(issueData.error || "Unable to issue anonymous ballot tokens");
      }
      setCastStep("sign", "done");

      setCastStep("cast", "active");
      showStatus("Sealing your vote into the ballot box...", false);

      var sigByPos = {};
      issueData.signatures.forEach(function (s) {
        sigByPos[s.position_id] = s.blind_signature;
      });

      var castItems = pending.map(function (it) {
        var blindSigB64 = sigByPos[it.position_id];
        var unblindedSig = window.ChaguziCrypto.finalizeBlindSignature(
          { inv: BigInt(it.inv_dec), kLen: it.k_len, n: BigInt(it.n_dec) },
          blindSigB64
        );
        return {
          position_id: it.position_id,
          token: it.token_b64,
          signature: unblindedSig,
          sealed_ballot: it.sealed_b64
        };
      });

      // Zero-PII anonymous cast: omit credentials/cookies intentionally (idempotent on exact retry)
      var castResult = await fetchJSONWithRetry(castURL, {
        method: "POST",
        credentials: "omit",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ items: castItems })
      }, 3, function (nextAttempt, total) {
        showStatus("Slow connection detected — retrying safely (attempt " + nextAttempt + " of " + total + ")...", false);
      });
      var castRes = castResult.res;
      var castData = castResult.data;
      if (!castRes.ok || !castData.receipt_hash) {
        setCastStep("cast", "error");
        throw new Error(castData.error || "Failed to record sealed ballot");
      }
      setCastStep("cast", "done");
      showStatus("Vote recorded! Sending confirmation receipt...", false);
      try {
        var confirmURL = "/o/" + orgSlug + "/e/" + electionSlug + "/ballot/confirm-participation";
        var confCtrl = typeof AbortController !== "undefined" ? new AbortController() : null;
        var confTimer = confCtrl ? setTimeout(function () { confCtrl.abort(); }, 3000) : null;
        await fetch(confirmURL, {
          method: "POST",
          credentials: "same-origin",
          headers: {
            "Content-Type": "application/json",
            "X-CSRF-Token": csrf
          },
          body: JSON.stringify({ receipt_hash: castData.receipt_hash }),
          signal: confCtrl ? confCtrl.signal : undefined
        }).catch(function () {});
        if (confTimer) clearTimeout(confTimer);
      } catch (_) {}
      try {
        sessionStorage.removeItem(storageKey);
        sessionStorage.removeItem(draftKey);
      } catch (_) {}
      window.location.href = "/o/" + orgSlug + "/e/" + electionSlug + "/receipt?hash=" + encodeURIComponent(castData.receipt_hash);
    }

    // Resume crash-safe pending ballot if user refreshed mid-cast
    var existingPending = loadPending();
    if (existingPending && existingPending.length > 0 && castStatusBox) {
      renderResumeSkeleton();
      setModalLocked(true);
      showReviewModal();
      setCastStep("encrypt", "done");
      showStatus("Resuming interrupted ballot submission...", false);
      if (finalSubmitBtn && window.chaguziSetButtonLoading) {
        window.chaguziSetButtonLoading(finalSubmitBtn, "Resuming cast...");
      }
      submitBundle(existingPending).catch(function (err) {
        setModalLocked(false);
        showStatus(err.message || "Failed to resume ballot submission. Retry.", true);
        if (finalSubmitBtn) {
          if (window.chaguziClearButtonLoading) window.chaguziClearButtonLoading(finalSubmitBtn);
          finalSubmitBtn.disabled = false;
          finalSubmitBtn.textContent = "Retry Cast Ballot";
        }
      });
    }

    if (finalSubmitBtn) {
      finalSubmitBtn.addEventListener("click", async function () {
        setModalLocked(true);
        if (window.chaguziSetButtonLoading) {
          window.chaguziSetButtonLoading(finalSubmitBtn, "Sealing ballot...");
        } else {
          finalSubmitBtn.disabled = true;
          finalSubmitBtn.textContent = "Sealing ballot...";
        }
        resetCastSteps();
        setCastStep("encrypt", "active");
        showStatus("Securing your choices on your device...", false);

        try {
          var pending = loadPending();
          if (!pending) {
            var built = [];
            for (var i = 0; i < sections.length; i++) {
              var sec = sections[i];
              var posID = sec.getAttribute("data-position-id");
              var modulusB64 = sec.getAttribute("data-rsa-modulus");
              var sel = selections[posID];
              var tokenBytes = window.ChaguziCrypto.randomTokenBytes();
              var blind = await window.ChaguziCrypto.blindToken(modulusB64, tokenBytes);
              var sealedB64 = await window.ChaguziCrypto.sealBallot(
                electionPub,
                electionID,
                posID,
                {
                  position_id: posID,
                  candidate_id: sel.abstain ? "" : sel.candidateID,
                  abstain: Boolean(sel.abstain)
                }
              );
              built.push({
                positionID: posID,
                modulusB64: modulusB64,
                tokenB64: window.ChaguziCrypto.bytesToB64url(tokenBytes),
                blindedMsgB64: blind.blindedMsgB64,
                inv: blind.inv,
                kLen: blind.kLen,
                n: blind.n,
                sealedB64: sealedB64
              });
            }
            sessionStorage.setItem(storageKey, serializePending(built));
            pending = loadPending();
          }
          setCastStep("encrypt", "done");
          await submitBundle(pending);
        } catch (err) {
          setModalLocked(false);
          showStatus(err.message || "Ballot submission failed. Please retry.", true);
          if (window.chaguziClearButtonLoading) window.chaguziClearButtonLoading(finalSubmitBtn);
          finalSubmitBtn.disabled = false;
          finalSubmitBtn.textContent = "Retry Cast Ballot";
        }
      });
    }

    restoreDraftSelections();
    updateProgress();
  });
})();
