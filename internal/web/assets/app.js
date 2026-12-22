(() => {
  // 1. Accessible tabbed workspace with hash/session persistence & find-in-page reveal.
  const tablist = document.querySelector('[focusgroup~="tablist"]');
  if (tablist) {
    const tabs = Array.from(tablist.querySelectorAll('button[role="tab"]'));
    const panels = Array.from(document.querySelectorAll('[role="tabpanel"]'));

    const activateTab = (tab, { focus = false, updateHash = true } = {}) => {
      if (!tab) return;
      const targetID = tab.dataset.panel;
      for (const t of tabs) {
        const active = t === tab;
        t.setAttribute("aria-selected", active ? "true" : "false");
        t.toggleAttribute("focusgroupstart", active);
        t.tabIndex = active ? 0 : -1;
      }
      for (const p of panels) {
        const active = p.id === targetID;
        if (active) {
          p.hidden = false;
          p.removeAttribute("hidden");
        } else {
          p.hidden = "until-found";
        }
      }
      try {
        sessionStorage.setItem("mimate_active_tab", targetID);
      } catch {
        // ignore storage errors
      }
      if (updateHash && targetID) {
        history.replaceState(null, "", `#${targetID}`);
      }
      if (focus) {
        tab.focus();
      }
      tab.scrollIntoView({ block: "nearest", inline: "nearest" });
      if (targetID === "tab-logs" && typeof window.__mimateFetchLogs === "function") {
        window.__mimateFetchLogs();
      }
    };

    const forcePanel = document.body.dataset.defaultTab;
    const hashTab = location.hash ? location.hash.slice(1) : "";
    let storedTab = "";
    try {
      storedTab = sessionStorage.getItem("mimate_active_tab") || "";
    } catch {
      storedTab = "";
    }

    const pickByPanel = (panelID) =>
      panelID ? tabs.find((t) => t.dataset.panel === panelID) : null;

    const initialTab =
      pickByPanel(forcePanel) ||
      pickByPanel(hashTab) ||
      pickByPanel(storedTab) ||
      tabs[0];

    if (initialTab) {
      activateTab(initialTab, { updateHash: false });
    }

    for (const tab of tabs) {
      tab.addEventListener("click", () => activateTab(tab));
      tab.addEventListener("keydown", (event) => {
        if (Object.hasOwn(HTMLElement.prototype, "focusGroup")) return;
        const idx = tabs.indexOf(tab);
        let next = -1;
        if (event.key === "ArrowRight") next = (idx + 1) % tabs.length;
        else if (event.key === "ArrowLeft")
          next = (idx - 1 + tabs.length) % tabs.length;
        else if (event.key === "Home") next = 0;
        else if (event.key === "End") next = tabs.length - 1;
        if (next >= 0) {
          event.preventDefault();
          activateTab(tabs[next], { focus: true });
        }
      });
    }

    for (const panel of panels) {
      panel.addEventListener("beforematch", () => {
        const owner = tabs.find((t) => t.dataset.panel === panel.id);
        if (owner) activateTab(owner);
      });
    }
  }

  // 2. Tri-state color scheme control (System / Light / Dark) inside Settings.
  const themeRadios = document.querySelectorAll('input[name="ui_theme"]');
  const systemStateHint = document.getElementById("system-theme-label");
  if (themeRadios.length > 0) {
    const mqDark = window.matchMedia("(prefers-color-scheme: dark)");
    const updateSystemHint = () => {
      if (!systemStateHint) return;
      systemStateHint.textContent = mqDark.matches
        ? "跟随系统（当前：深色）"
        : "跟随系统（当前：浅色）";
    };
    updateSystemHint();
    mqDark.addEventListener("change", updateSystemHint);

    let current = "system";
    try {
      const saved = localStorage.getItem("color-scheme");
      if (saved === "light" || saved === "dark") current = saved;
    } catch {
      current = "system";
    }

    for (const radio of themeRadios) {
      radio.checked = radio.value === current;
      radio.addEventListener("change", () => {
        if (!radio.checked) return;
        const meta = document.querySelector('meta[name="color-scheme"]');
        try {
          if (radio.value === "light" || radio.value === "dark") {
            localStorage.setItem("color-scheme", radio.value);
            if (meta) meta.content = radio.value;
          } else {
            localStorage.removeItem("color-scheme");
            if (meta) meta.content = "light dark";
          }
        } catch {
          if (meta) {
            meta.content =
              radio.value === "light" || radio.value === "dark"
                ? radio.value
                : "light dark";
          }
        }
      });
    }
  }

  // 3. Accessible password visibility toggle.
  for (const btn of document.querySelectorAll("[data-toggle-password]")) {
    btn.addEventListener("click", () => {
      const input = document.getElementById(btn.dataset.togglePassword);
      if (!input) return;
      const show = input.type === "password";
      input.type = show ? "text" : "password";
      btn.setAttribute("aria-pressed", show ? "true" : "false");
      btn.textContent = show ? "隐藏" : "显示";
    });
  }

  // 4. Delayed validation ARIA sync + polite live announcer.
  const announcer = document.createElement("div");
  announcer.setAttribute("aria-live", "polite");
  announcer.className = "visually-hidden";
  document.body.append(announcer);

  let announceTimer;
  const linkError = (el, shown) => {
    const errorId = el.dataset.error;
    if (!errorId) return;
    const ids = (el.getAttribute("aria-describedby") || "")
      .split(/\s+/)
      .filter((id) => id && id !== errorId);
    if (shown) ids.push(errorId);
    if (ids.length) el.setAttribute("aria-describedby", ids.join(" "));
    else el.removeAttribute("aria-describedby");
  };

  const dirty = new WeakMap();
  const supportsUserInvalid = CSS.supports("selector(:user-invalid)");
  const syncAria = (el, announce = false) => {
    if (!el || !el.matches || !el.matches("input, select, textarea")) return;
    const isInvalid = supportsUserInvalid
      ? el.matches(":user-invalid")
      : Boolean(dirty.get(el)?.blurred && !el.validity.valid);
    if (!supportsUserInvalid && dirty.get(el)?.blurred) {
      el.classList.toggle("user-invalid-fallback", !el.validity.valid);
    }
    el.setAttribute("aria-invalid", isInvalid ? "true" : "false");
    linkError(el, isInvalid);
    if (isInvalid && announce && el.dataset.error) {
      const errNode = document.getElementById(el.dataset.error);
      if (errNode) {
        clearTimeout(announceTimer);
        announcer.textContent = "";
        announceTimer = setTimeout(() => {
          announcer.textContent = errNode.textContent.trim();
        }, 400);
      }
    }
  };

  for (const el of document.querySelectorAll("input, select, textarea")) {
    syncAria(el);
  }
  document.addEventListener(
    "blur",
    (e) => {
      const el = e.target;
      if (el && el.matches && el.matches("input, select, textarea")) {
        const st = dirty.get(el) || { interacted: false, blurred: false };
        st.blurred = true;
        dirty.set(el, st);
        syncAria(el, true);
      }
    },
    true
  );
  document.addEventListener("input", (e) => {
    const el = e.target;
    if (el && el.matches && el.matches("input, select, textarea")) {
      const st = dirty.get(el) || { interacted: false, blurred: false };
      st.interacted = true;
      dirty.set(el, st);
      syncAria(el);
    }
  });
  document.addEventListener(
    "invalid",
    (e) => {
      const el = e.target;
      dirty.set(el, { interacted: true, blurred: true });
      syncAria(el);
    },
    true
  );

  // 5. Progressive WebOTP enhancement for SMS verification code input.
  const otpInput = document.getElementById("sms-otp-input");
  const otpForm = document.getElementById("sms-otp-form");
  if (otpInput && otpForm && "OTPCredential" in window) {
    const ac = new AbortController();
    otpForm.addEventListener("submit", () => ac.abort());
    window.addEventListener("pagehide", () => ac.abort());
    navigator.credentials
      .get({ otp: { transport: ["sms"] }, signal: ac.signal })
      .then((otp) => {
        if (otp && otp.code) {
          otpInput.value = otp.code;
          otpForm.requestSubmit();
        }
      })
      .catch(() => {
        // Ignore AbortError or unsupported origin dismissal.
      });
  }

  // 6. Native <dialog> confirmation for destructive actions + light-dismiss fallback.
  const confirmDialog = document.getElementById("confirm-dialog");
  const confirmDesc = document.getElementById("confirm-message");
  let pendingForm = null;

  if (confirmDialog && typeof confirmDialog.showModal === "function") {
    if (!("closedBy" in HTMLDialogElement.prototype)) {
      const isOutside = (e, dialog) => {
        const r = dialog.getBoundingClientRect();
        return (
          e.clientX < r.left ||
          e.clientX > r.right ||
          e.clientY < r.top ||
          e.clientY > r.bottom
        );
      };
      let pressedOutside = false;
      confirmDialog.addEventListener("pointerdown", (e) => {
        pressedOutside = isOutside(e, confirmDialog);
      });
      confirmDialog.addEventListener("pointerup", (e) => {
        if (pressedOutside && isOutside(e, confirmDialog)) {
          confirmDialog.close("cancel");
        }
      });
    }

    confirmDialog.addEventListener("close", () => {
      const val = confirmDialog.returnValue;
      confirmDialog.returnValue = "";
      if (val === "confirm" && pendingForm) {
        const formToSubmit = pendingForm;
        pendingForm = null;
        formToSubmit.dataset.confirmed = "true";
        formToSubmit.requestSubmit();
      } else {
        pendingForm = null;
      }
    });

    for (const form of document.querySelectorAll("form[data-confirm]")) {
      form.addEventListener("submit", (e) => {
        if (form.dataset.confirmed === "true") {
          return;
        }
        e.preventDefault();
        pendingForm = form;
        if (confirmDesc) {
          confirmDesc.textContent =
            form.dataset.confirm || "确定要执行此删除操作吗？";
        }
        confirmDialog.showModal();
      });
    }
  }

  // 7. Prevent accidental double POST submission once form passes native validation.
  document.addEventListener("submit", (e) => {
    const form = e.target;
    if (!(form instanceof HTMLFormElement)) return;
    if (form.method.toLowerCase() === "dialog") return;
    if (e.defaultPrevented) return;
    const submitBtn = form.querySelector('button[type="submit"]');
    if (submitBtn && !submitBtn.disabled) {
      setTimeout(() => {
        submitBtn.disabled = true;
      }, 0);
    }
  });

  // 8. Poll active Xiaomi official QR login status without exposing secrets.
  const qrStatusEl = document.getElementById("qr-poll-status");
  if (qrStatusEl && qrStatusEl.dataset.qrId) {
    const qrID = qrStatusEl.dataset.qrId;
    let stopped = false;
    const poll = async () => {
      if (stopped) return;
      try {
        const res = await fetch(
          `/admin/accounts/qr-status?id=${encodeURIComponent(qrID)}`,
          { credentials: "same-origin" }
        );
        if (!res.ok) return;
        const data = await res.json();
        if (data.status === "completed") {
          stopped = true;
          const count = data.vehicles_added ?? 0;
          const msg = `扫码绑定成功，已发现 ${count} 辆车（后台正在回补历史数据）`;
          location.href = `/?msg=${encodeURIComponent(msg)}#tab-accounts`;
          return;
        }
        if (data.status === "failed" || data.status === "expired") {
          stopped = true;
          qrStatusEl.textContent = data.message || "二维码已失效，请重新生成";
          return;
        }
      } catch {
        // transient network error; retry next tick
      }
      if (!stopped) setTimeout(poll, 2000);
    };
    setTimeout(poll, 2000);
  }

  // 9. Live sanitized log viewer using safe DOM APIs (no innerHTML).
  const logPanel = document.getElementById("tab-logs");
  const logList = document.getElementById("log-list");
  const logFilter = document.getElementById("log-level-filter");
  const logAuto = document.getElementById("log-auto-refresh");
  const logRefreshBtn = document.getElementById("log-refresh-btn");
  if (logPanel && logList) {
    let inflight = false;
    const renderEmpty = (text) => {
      logList.replaceChildren();
      const empty = document.createElement("div");
      empty.className = "log-empty";
      empty.textContent = text;
      logList.append(empty);
    };
    const renderEntries = (entries) => {
      if (!Array.isArray(entries) || entries.length === 0) {
        renderEmpty("暂无符合筛选条件的日志记录。");
        return;
      }
      const frag = document.createDocumentFragment();
      for (const e of entries) {
        const row = document.createElement("div");
        row.className = "log-row";

        const timeEl = document.createElement("span");
        timeEl.className = "log-time num";
        timeEl.textContent = e.time || "";

        const lvl = String(e.level || "INFO").toUpperCase();
        const lvlEl = document.createElement("span");
        lvlEl.className = `log-lvl log-lvl-${lvl.toLowerCase()}`;
        lvlEl.textContent = lvl;

        const modEl = document.createElement("span");
        modEl.className = "log-mod";
        modEl.textContent = `[${e.module || "app"}]`;

        const msgEl = document.createElement("span");
        msgEl.className = "log-msg";
        msgEl.textContent = e.msg || "";

        row.append(timeEl, lvlEl, modEl, msgEl);

        if (e.attrs && typeof e.attrs === "object") {
          const keys = Object.keys(e.attrs).sort();
          if (keys.length > 0) {
            const attrsEl = document.createElement("span");
            attrsEl.className = "log-attrs";
            attrsEl.textContent = keys.map((k) => `${k}=${e.attrs[k]}`).join(" ");
            row.append(attrsEl);
          }
        }
        frag.append(row);
      }
      logList.replaceChildren(frag);
    };
    const fetchLogs = async () => {
      if (inflight) return;
      inflight = true;
      const lvl = logFilter ? logFilter.value : "all";
      try {
        const res = await fetch(
          `/admin/logs?level=${encodeURIComponent(lvl)}&limit=200`,
          { credentials: "same-origin" }
        );
        if (!res.ok) {
          renderEmpty(`加载日志失败（HTTP ${res.status}）`);
          return;
        }
        const data = await res.json();
        renderEntries(data.entries);
      } catch {
        renderEmpty("网络错误，无法加载运行日志。");
      } finally {
        inflight = false;
      }
    };
    window.__mimateFetchLogs = fetchLogs;
    if (logRefreshBtn) {
      logRefreshBtn.addEventListener("click", () => fetchLogs());
    }
    if (logFilter) {
      logFilter.addEventListener("change", () => fetchLogs());
    }
    if (!logPanel.hidden) {
      fetchLogs();
    }
    setInterval(() => {
      if (!logPanel.hidden && logAuto && logAuto.checked) {
        fetchLogs();
      }
    }, 3000);
  }
})();
