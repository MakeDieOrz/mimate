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
      if (targetID === "tab-energy" && typeof window.__mimateRenderMap === "function") {
        window.__mimateRenderMap();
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

  // 6. Native <dialog> helper with top-layer exit animation fallback.
  let supportsDisplayTransition;
  const canTransitionDisplay = () => {
    if (supportsDisplayTransition !== undefined) return supportsDisplayTransition;
    if (!window.CSS?.supports?.("transition-behavior", "allow-discrete") || !document.body) {
      return false;
    }
    const probe = document.createElement("div");
    probe.style.cssText = "transition: display 1s allow-discrete !important; display: block;";
    document.body.appendChild(probe);
    getComputedStyle(probe).display;
    probe.style.display = "none";
    supportsDisplayTransition = getComputedStyle(probe).display === "block";
    probe.remove();
    return supportsDisplayTransition;
  };
  const supportsTopLayerExit = () =>
    Boolean(window.CSS?.supports?.("overlay", "auto") && canTransitionDisplay());

  const closeTopLayer = async (dialog, returnVal) => {
    if (!dialog || !dialog.open) return;
    if (!supportsTopLayerExit()) {
      dialog.setAttribute("data-closing", "");
      const anims = dialog.getAnimations ? dialog.getAnimations({ subtree: true }) : [];
      if (anims.length > 0) {
        await Promise.race([
          Promise.allSettled(anims.map((a) => a.finished)),
          new Promise((r) => setTimeout(r, 400)),
        ]);
      }
      if (!dialog.hasAttribute("data-closing")) return;
      dialog.removeAttribute("data-closing");
    }
    dialog.close(returnVal);
  };

  for (const dlg of document.querySelectorAll("dialog")) {
    dlg.addEventListener("cancel", (e) => {
      if (dlg.getAttribute("closedby") === "none") {
        e.preventDefault();
        return;
      }
      e.preventDefault();
      closeTopLayer(dlg, "cancel");
    });
  }

  for (const btn of document.querySelectorAll("[data-close-modal]")) {
    btn.addEventListener("click", () => {
      const dlg = document.getElementById(btn.dataset.closeModal);
      if (dlg) closeTopLayer(dlg, "cancel");
    });
  }

  // Native <dialog> confirmation for destructive actions + light-dismiss fallback.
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
          closeTopLayer(confirmDialog, "cancel");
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
          confirmDesc.textContent = form.dataset.confirm || "确定继续吗？";
        }
        confirmDialog.showModal();
      });
    }
  }

  // Quiet-hours native <input type="time"> wiring inside Settings.
  const quietHidden = document.getElementById("cfg-quiet-hidden");
  const quietStart = document.getElementById("cfg-quiet-start");
  const quietEnd = document.getElementById("cfg-quiet-end");
  const quietClear = document.getElementById("cfg-quiet-clear");
  if (quietHidden && quietStart && quietEnd) {
    const parts = (quietHidden.value || "").split("-");
    if (parts.length === 2) {
      quietStart.value = parts[0].trim();
      quietEnd.value = parts[1].trim();
    }
    const syncQuiet = () => {
      quietHidden.value =
        quietStart.value && quietEnd.value ? `${quietStart.value}-${quietEnd.value}` : "";
    };
    quietStart.addEventListener("change", syncQuiet);
    quietEnd.addEventListener("change", syncQuiet);
    if (quietClear) {
      quietClear.addEventListener("click", () => {
        quietStart.value = "";
        quietEnd.value = "";
        quietHidden.value = "";
      });
    }
  }

  // Vehicle edit modal controller.
  const vehModal = document.getElementById("vehicle-modal");
  const vehForm = document.getElementById("vehicle-form");
  const vehName = document.getElementById("veh-name");
  const vehCap = document.getElementById("veh-cap");
  const vehEnabled = document.getElementById("veh-enabled");
  if (vehModal && vehForm) {
    for (const btn of document.querySelectorAll("[data-edit-vehicle]")) {
      btn.addEventListener("click", () => {
        let data = {};
        try {
          data = JSON.parse(btn.dataset.editVehicle || "{}");
        } catch {
          return;
        }
        vehForm.action = `/admin/vehicles/${data.id}/settings`;
        if (vehName) vehName.value = data.display_name || "";
        if (vehCap) vehCap.value = data.battery_capacity_kwh ? Number(data.battery_capacity_kwh).toFixed(1) : "";
        if (vehEnabled) vehEnabled.checked = data.enabled !== false;
        vehModal.showModal();
      });
    }
  }

  // Tariff plan create/edit modal controller (time pickers + visual weekday pills + templates).
  const tfModal = document.getElementById("tariff-modal");
  const tfForm = document.getElementById("tariff-form");
  const tfTitle = document.getElementById("tariff-modal-title");
  const tfPayload = document.getElementById("tariff-payload");
  const tfID = document.getElementById("tf-id");
  const tfName = document.getElementById("tf-name");
  const tfCur = document.getElementById("tf-cur");
  const tfDesc = document.getElementById("tf-desc");
  const tfBaseKWh = document.getElementById("tf-base-kwh");
  const tfPeriodsList = document.getElementById("tf-periods-list");
  const tfTiersList = document.getElementById("tf-tiers-list");
  const tfTiersDetails = document.getElementById("tf-tiers-details");

  const minToHHMM = (min) => {
    const m = Math.max(0, Math.min(1440, parseInt(min, 10) || 0));
    if (m === 1440) return "00:00";
    const h = String(Math.floor(m / 60)).padStart(2, "0");
    const mm = String(m % 60).padStart(2, "0");
    return `${h}:${mm}`;
  };

  if (tfModal && tfForm && tfPeriodsList && tfTiersList) {
    const dayLabels = ["一", "二", "三", "四", "五", "六", "日"];
    const makePeriodRow = (p = {}) => {
      const row = document.createElement("div");
      row.className = "editor-row";

      const top = document.createElement("div");
      top.className = "editor-row-grid";

      const lblWrap = document.createElement("label");
      lblWrap.className = "mini-field";
      const lblText = document.createElement("span");
      lblText.textContent = "标签";
      const lblInput = document.createElement("input");
      lblInput.type = "text";
      lblInput.setAttribute("list", "tariff-label-list");
      lblInput.dataset.field = "label";
      lblInput.placeholder = "谷/平/峰";
      lblInput.value = p.label || "";
      lblInput.required = true;
      lblWrap.append(lblText, lblInput);

      const startWrap = document.createElement("label");
      startWrap.className = "mini-field";
      const startText = document.createElement("span");
      startText.textContent = "开始";
      const startInput = document.createElement("input");
      startInput.type = "time";
      startInput.dataset.field = "start_time";
      startInput.value = p.start_time || (typeof p.StartMinute === "number" ? minToHHMM(p.StartMinute) : "00:00");
      startInput.required = true;
      startWrap.append(startText, startInput);

      const endWrap = document.createElement("label");
      endWrap.className = "mini-field";
      const endText = document.createElement("span");
      endText.textContent = "结束";
      const endInput = document.createElement("input");
      endInput.type = "time";
      endInput.dataset.field = "end_time";
      endInput.value = p.end_time || (typeof p.EndMinute === "number" ? minToHHMM(p.EndMinute) : "07:00");
      endInput.required = true;
      endWrap.append(endText, endInput);

      const priceWrap = document.createElement("label");
      priceWrap.className = "mini-field";
      const priceText = document.createElement("span");
      priceText.textContent = "单价(¥/kWh)";
      const priceInput = document.createElement("input");
      priceInput.type = "number";
      priceInput.step = "0.0001";
      priceInput.min = "0";
      priceInput.inputMode = "decimal";
      priceInput.dataset.field = "price_per_kwh";
      priceInput.value = typeof p.PricePerKWh === "number" ? String(p.PricePerKWh) : (p.price_per_kwh !== undefined ? String(p.price_per_kwh) : "0.30");
      priceInput.required = true;
      priceWrap.append(priceText, priceInput);

      const rmBtn = document.createElement("button");
      rmBtn.type = "button";
      rmBtn.className = "btn-icon btn-icon-danger";
      rmBtn.setAttribute("aria-label", "删除时段");
      rmBtn.textContent = "×";
      rmBtn.addEventListener("click", () => row.remove());

      top.append(lblWrap, startWrap, endWrap, priceWrap, rmBtn);

      const dayRow = document.createElement("div");
      dayRow.className = "day-row";
      const pills = document.createElement("div");
      pills.className = "day-pills";
      const mask = p.DayMask > 0 ? p.DayMask : (p.day_mask > 0 ? p.day_mask : 127);
      const boxes = [];
      for (let i = 0; i < 7; i++) {
        const bit = 1 << i;
        const l = document.createElement("label");
        l.className = "day-pill";
        const cb = document.createElement("input");
        cb.type = "checkbox";
        cb.value = String(bit);
        cb.checked = (mask & bit) !== 0;
        const s = document.createElement("span");
        s.textContent = dayLabels[i];
        l.append(cb, s);
        pills.append(l);
        boxes.push(cb);
      }
      const setMask = (m) => {
        boxes.forEach((cb, i) => {
          cb.checked = (m & (1 << i)) !== 0;
        });
      };
      const quick = document.createElement("div");
      quick.className = "day-quick";
      for (const [label, m] of [["每天", 127], ["工作日", 31], ["周末", 96]]) {
        const qb = document.createElement("button");
        qb.type = "button";
        qb.className = "link-btn";
        qb.textContent = label;
        qb.addEventListener("click", () => setMask(m));
        quick.append(qb);
      }
      dayRow.append(pills, quick);
      row.append(top, dayRow);
      return row;
    };

    const makeTierRow = (t = {}, idxFallback = 1) => {
      const row = document.createElement("div");
      row.className = "editor-row editor-row-grid-tier";

      const lblWrap = document.createElement("label");
      lblWrap.className = "mini-field";
      const lt = document.createElement("span");
      lt.textContent = "档位";
      const li = document.createElement("input");
      li.type = "text";
      li.dataset.field = "label";
      li.placeholder = `第${idxFallback}档`;
      li.value = t.Label || t.label || `第${idxFallback}档`;
      li.required = true;
      lblWrap.append(lt, li);

      const minWrap = document.createElement("label");
      minWrap.className = "mini-field";
      const mint = document.createElement("span");
      mint.textContent = "起(kWh)";
      const mini = document.createElement("input");
      mini.type = "number";
      mini.step = "1";
      mini.min = "0";
      mini.dataset.field = "min_kwh";
      mini.value = String(t.MinKWh ?? t.min_kwh ?? 0);
      mini.required = true;
      minWrap.append(mint, mini);

      const maxWrap = document.createElement("label");
      maxWrap.className = "mini-field";
      const maxt = document.createElement("span");
      maxt.textContent = "止(空为不限)";
      const maxi = document.createElement("input");
      maxi.type = "number";
      maxi.step = "1";
      maxi.min = "1";
      maxi.dataset.field = "max_kwh";
      maxi.value = t.MaxKWh != null ? String(t.MaxKWh) : (t.max_kwh != null ? String(t.max_kwh) : "");
      maxWrap.append(maxt, maxi);

      const modeWrap = document.createElement("label");
      modeWrap.className = "mini-field";
      const modet = document.createElement("span");
      modet.textContent = "模式";
      const modei = document.createElement("select");
      modei.dataset.field = "price_mode";
      for (const [val, txt] of [["surcharge", "叠加加价"], ["override", "固定单价"]]) {
        const opt = document.createElement("option");
        opt.value = val;
        opt.textContent = txt;
        modei.append(opt);
      }
      modei.value = t.PriceMode || t.price_mode || "surcharge";
      modeWrap.append(modet, modei);

      const rateWrap = document.createElement("label");
      rateWrap.className = "mini-field";
      const ratet = document.createElement("span");
      ratet.textContent = "金额(¥/kWh)";
      const ratei = document.createElement("input");
      ratei.type = "number";
      ratei.step = "0.0001";
      ratei.dataset.field = "rate";
      ratei.value = String(t.Rate ?? t.rate ?? 0);
      ratei.required = true;
      rateWrap.append(ratet, ratei);

      const rmBtn = document.createElement("button");
      rmBtn.type = "button";
      rmBtn.className = "btn-icon btn-icon-danger";
      rmBtn.setAttribute("aria-label", "删除档位");
      rmBtn.textContent = "×";
      rmBtn.addEventListener("click", () => row.remove());

      row.append(lblWrap, minWrap, maxWrap, modeWrap, rateWrap, rmBtn);
      return row;
    };

    const openTariffModal = (plan = null) => {
      tfPeriodsList.replaceChildren();
      tfTiersList.replaceChildren();
      if (plan) {
        if (tfTitle) tfTitle.textContent = "编辑电价方案";
        if (tfID) tfID.value = String(plan.ID || plan.id || 0);
        if (tfName) tfName.value = plan.Name || plan.name || "";
        if (tfCur) tfCur.value = plan.Currency || plan.currency || "CNY";
        if (tfDesc) tfDesc.value = plan.Description || plan.description || "";
        if (tfBaseKWh) tfBaseKWh.value = String(plan.AnnualTierBaseKWh ?? plan.annual_tier_base_kwh ?? 0);
        for (const p of plan.Periods || plan.periods || []) {
          tfPeriodsList.append(makePeriodRow(p));
        }
        const tiers = plan.AnnualTiers || plan.annual_tiers || [];
        for (let i = 0; i < tiers.length; i++) {
          tfTiersList.append(makeTierRow(tiers[i], tiers[i].TierIndex || i + 1));
        }
        if (tfTiersDetails) tfTiersDetails.open = tiers.length > 0;
      } else {
        if (tfTitle) tfTitle.textContent = "新建电价方案";
        if (tfID) tfID.value = "";
        if (tfName) tfName.value = "";
        if (tfCur) tfCur.value = "CNY";
        if (tfDesc) tfDesc.value = "";
        if (tfBaseKWh) tfBaseKWh.value = "0";
        tfPeriodsList.append(makePeriodRow({ label: "谷", start_time: "00:00", end_time: "07:00", price_per_kwh: 0.30, day_mask: 127 }));
        tfPeriodsList.append(makePeriodRow({ label: "峰", start_time: "07:00", end_time: "23:00", price_per_kwh: 0.60, day_mask: 127 }));
        tfPeriodsList.append(makePeriodRow({ label: "谷", start_time: "23:00", end_time: "00:00", price_per_kwh: 0.30, day_mask: 127 }));
        if (tfTiersDetails) tfTiersDetails.open = false;
      }
      tfModal.showModal();
    };

    const newTariffBtn = document.getElementById("open-tariff-new");
    if (newTariffBtn) newTariffBtn.addEventListener("click", () => openTariffModal(null));
    for (const btn of document.querySelectorAll("[data-edit-tariff]")) {
      btn.addEventListener("click", () => {
        try {
          openTariffModal(JSON.parse(btn.dataset.editTariff || "{}"));
        } catch {
          // ignore malformed payload
        }
      });
    }
    const addPeriodBtn = document.getElementById("tf-add-period");
    if (addPeriodBtn) {
      addPeriodBtn.addEventListener("click", () => {
        tfPeriodsList.append(makePeriodRow({ label: "平", start_time: "08:00", end_time: "18:00", price_per_kwh: 0.50, day_mask: 127 }));
      });
    }
    const presetTOU = document.getElementById("tf-preset-tou");
    if (presetTOU) {
      presetTOU.addEventListener("click", () => {
        tfPeriodsList.replaceChildren(
          makePeriodRow({ label: "谷", start_time: "00:00", end_time: "07:00", price_per_kwh: 0.30, day_mask: 127 }),
          makePeriodRow({ label: "峰", start_time: "07:00", end_time: "23:00", price_per_kwh: 0.60, day_mask: 127 }),
          makePeriodRow({ label: "谷", start_time: "23:00", end_time: "00:00", price_per_kwh: 0.30, day_mask: 127 })
        );
      });
    }
    const presetFlat = document.getElementById("tf-preset-flat");
    if (presetFlat) {
      presetFlat.addEventListener("click", () => {
        tfPeriodsList.replaceChildren(
          makePeriodRow({ label: "平", start_time: "00:00", end_time: "00:00", price_per_kwh: 0.50, day_mask: 127 })
        );
      });
    }
    const addTierBtn = document.getElementById("tf-add-tier");
    if (addTierBtn) {
      addTierBtn.addEventListener("click", () => {
        const idx = tfTiersList.children.length + 1;
        tfTiersList.append(makeTierRow({ label: `第${idx}档`, min_kwh: 0, price_mode: "surcharge", rate: 0 }, idx));
      });
    }

    tfForm.addEventListener("submit", () => {
      const periods = Array.from(tfPeriodsList.children).map((row) => {
        let mask = 0;
        for (const cb of row.querySelectorAll('.day-pills input[type="checkbox"]')) {
          if (cb.checked) mask |= parseInt(cb.value, 10) || 0;
        }
        return {
          label: row.querySelector('[data-field="label"]')?.value.trim() || "",
          start_time: row.querySelector('[data-field="start_time"]')?.value || "00:00",
          end_time: row.querySelector('[data-field="end_time"]')?.value || "00:00",
          price_per_kwh: parseFloat(row.querySelector('[data-field="price_per_kwh"]')?.value || "0") || 0,
          day_mask: mask > 0 ? mask : 127,
        };
      });
      const annualTiers = Array.from(tfTiersList.children).map((row, idx) => {
        const rawMax = row.querySelector('[data-field="max_kwh"]')?.value.trim() || "";
        return {
          tier_index: idx + 1,
          label: row.querySelector('[data-field="label"]')?.value.trim() || `第${idx + 1}档`,
          min_kwh: parseFloat(row.querySelector('[data-field="min_kwh"]')?.value || "0") || 0,
          max_kwh: rawMax === "" ? null : parseFloat(rawMax),
          price_mode: row.querySelector('[data-field="price_mode"]')?.value || "surcharge",
          rate: parseFloat(row.querySelector('[data-field="rate"]')?.value || "0") || 0,
        };
      });
      if (tfPayload) {
        tfPayload.value = JSON.stringify({
          id: parseInt(tfID?.value || "0", 10) || 0,
          name: tfName?.value.trim() || "",
          currency: tfCur?.value.trim() || "CNY",
          description: tfDesc?.value.trim() || "",
          annual_tier_base_kwh: parseFloat(tfBaseKWh?.value || "0") || 0,
          periods,
          annual_tiers: annualTiers,
        });
      }
    });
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

  // 10. Interactive OSM slippy-tile Geofence Map Picker (zero external JS, strict CSP).
  const mapEl = document.getElementById("geofence-map");
  if (mapEl) {
    const tilesLayer = mapEl.querySelector(".map-tiles");
    const canvas = mapEl.querySelector(".map-overlay");
    const latInput = document.getElementById("geo-lat");
    const lonInput = document.getElementById("geo-lon");
    const radInput = document.getElementById("geo-rad");
    const radSlider = document.getElementById("geo-rad-slider");
    const nameInput = document.getElementById("geo-name");
    const zoomInBtn = document.getElementById("map-zoom-in");
    const zoomOutBtn = document.getElementById("map-zoom-out");
    const locateBtn = document.getElementById("map-locate-car");
    const zoomLabel = document.getElementById("map-zoom-label");

    let cfg = {
      defaultLat: 39.9042,
      defaultLon: 116.4074,
      hasVehicle: false,
      vehicleLat: 39.9042,
      vehicleLon: 116.4074,
      geofences: [],
    };
    try {
      const parsed = JSON.parse(mapEl.dataset.mapInit || "{}");
      cfg = { ...cfg, ...parsed };
    } catch {
      // keep defaults
    }

    if (locateBtn && !cfg.hasVehicle) {
      locateBtn.disabled = true;
    }

    let centerLat = cfg.defaultLat;
    let centerLon = cfg.defaultLon;
    let zoom = cfg.hasVehicle ? 15 : 13;
    let selectedLat = Number.isFinite(parseFloat(latInput?.value)) ? parseFloat(latInput.value) : null;
    let selectedLon = Number.isFinite(parseFloat(lonInput?.value)) ? parseFloat(lonInput.value) : null;
    let discoveredStations = [];

    const tileCache = new Map();

    const latLonToWorld = (lat, lon, z) => {
      const clampedLat = Math.max(-85.0511, Math.min(85.0511, lat));
      const sinLat = Math.sin((clampedLat * Math.PI) / 180);
      const scale = 256 * Math.pow(2, z);
      const x = ((lon + 180) / 360) * scale;
      const y = (0.5 - Math.log((1 + sinLat) / (1 - sinLat)) / (4 * Math.PI)) * scale;
      return { x, y };
    };

    const worldToLatLon = (wx, wy, z) => {
      const scale = 256 * Math.pow(2, z);
      const lon = (wx / scale) * 360 - 180;
      const n = Math.PI - (2 * Math.PI * wy) / scale;
      const lat = (180 / Math.PI) * Math.atan(0.5 * (Math.exp(n) - Math.exp(-n)));
      return { lat, lon };
    };

    const metersToPx = (meters, lat, z) => {
      const metersPerPx = (156543.03392 * Math.cos((lat * Math.PI) / 180)) / Math.pow(2, z);
      return metersPerPx > 0 ? meters / metersPerPx : 0;
    };

    const drawOverlay = (w, h, cWorld) => {
      if (!canvas) return;
      const dpr = window.devicePixelRatio || 1;
      if (canvas.width !== Math.round(w * dpr) || canvas.height !== Math.round(h * dpr)) {
        canvas.width = Math.round(w * dpr);
        canvas.height = Math.round(h * dpr);
      }
      const ctx = canvas.getContext("2d");
      if (!ctx) return;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, w, h);

      // Existing geofences (blue)
      for (const f of cfg.geofences || []) {
        const pt = latLonToWorld(f.lat, f.lon, zoom);
        const px = pt.x - cWorld.x + w / 2;
        const py = pt.y - cWorld.y + h / 2;
        const r = Math.max(4, metersToPx(f.radius || 150, f.lat, zoom));
        ctx.beginPath();
        ctx.arc(px, py, r, 0, Math.PI * 2);
        ctx.fillStyle = "rgba(37, 99, 235, 0.16)";
        ctx.fill();
        ctx.lineWidth = 2;
        ctx.strokeStyle = "rgba(37, 99, 235, 0.85)";
        ctx.stroke();

        ctx.font = "600 12px system-ui, sans-serif";
        ctx.fillStyle = "#1d4ed8";
        ctx.fillText(String(f.name || ""), px + 6, py - 6);
      }

      // Latest vehicle dot (green)
      if (cfg.hasVehicle) {
        const vpt = latLonToWorld(cfg.vehicleLat, cfg.vehicleLon, zoom);
        const vx = vpt.x - cWorld.x + w / 2;
        const vy = vpt.y - cWorld.y + h / 2;
        ctx.beginPath();
        ctx.arc(vx, vy, 7, 0, Math.PI * 2);
        ctx.fillStyle = "#16a34a";
        ctx.fill();
        ctx.lineWidth = 2;
        ctx.strokeStyle = "#ffffff";
        ctx.stroke();
      }

      // Discovered public charging stations (purple = supercharger, teal = regular)
      for (const st of discoveredStations) {
        const spt = latLonToWorld(st.wgs84_lat, st.wgs84_lon, zoom);
        const sx = spt.x - cWorld.x + w / 2;
        const sy = spt.y - cWorld.y + h / 2;
        ctx.beginPath();
        ctx.arc(sx, sy, st.is_supercharger ? 7 : 5.5, 0, Math.PI * 2);
        ctx.fillStyle = st.is_supercharger ? "#9333ea" : "#0d9488";
        ctx.fill();
        ctx.lineWidth = 2;
        ctx.strokeStyle = "#ffffff";
        ctx.stroke();
      }

      // Selected geofence preview (orange/brand)
      if (selectedLat !== null && selectedLon !== null) {
        const spt = latLonToWorld(selectedLat, selectedLon, zoom);
        const sx = spt.x - cWorld.x + w / 2;
        const sy = spt.y - cWorld.y + h / 2;
        const radM = Math.max(10, parseFloat(radInput?.value) || 150);
        const r = Math.max(6, metersToPx(radM, selectedLat, zoom));
        ctx.beginPath();
        ctx.arc(sx, sy, r, 0, Math.PI * 2);
        ctx.fillStyle = "rgba(234, 88, 12, 0.22)";
        ctx.fill();
        ctx.lineWidth = 2;
        ctx.strokeStyle = "#ea580c";
        ctx.stroke();

        ctx.beginPath();
        ctx.arc(sx, sy, 5, 0, Math.PI * 2);
        ctx.fillStyle = "#ea580c";
        ctx.fill();
        ctx.lineWidth = 2;
        ctx.strokeStyle = "#ffffff";
        ctx.stroke();
      }
    };

    const renderMap = () => {
      const rect = mapEl.getBoundingClientRect();
      const w = rect.width;
      const h = rect.height;
      if (w < 10 || h < 10) return;

      const cWorld = latLonToWorld(centerLat, centerLon, zoom);
      const maxTile = Math.pow(2, zoom);
      const minTX = Math.floor((cWorld.x - w / 2) / 256);
      const maxTX = Math.floor((cWorld.x + w / 2) / 256);
      const minTY = Math.max(0, Math.floor((cWorld.y - h / 2) / 256));
      const maxTY = Math.min(maxTile - 1, Math.floor((cWorld.y + h / 2) / 256));

      if (tilesLayer) {
        const active = new Set();
        for (let tx = minTX; tx <= maxTX; tx++) {
          const wrappedX = ((tx % maxTile) + maxTile) % maxTile;
          for (let ty = minTY; ty <= maxTY; ty++) {
            const key = `${zoom}/${tx}/${ty}`;
            active.add(key);
            let img = tileCache.get(key);
            if (!img) {
              img = document.createElement("img");
              img.className = "map-tile";
              img.alt = "";
              img.draggable = false;
              img.decoding = "async";
              img.src = `/admin/map-tiles/${zoom}/${wrappedX}/${ty}.png`;
              tileCache.set(key, img);
              tilesLayer.append(img);
            }
            const left = Math.round(tx * 256 - (cWorld.x - w / 2));
            const top = Math.round(ty * 256 - (cWorld.y - h / 2));
            img.style.transform = `translate(${left}px, ${top}px)`;
          }
        }
        for (const [key, img] of tileCache.entries()) {
          if (!active.has(key)) {
            img.remove();
            tileCache.delete(key);
          }
        }
      }
      if (zoomLabel) {
        zoomLabel.textContent = `缩放 Z${zoom} · 点击地图选中心点 · 拖动平移 · 滑块调整半径`;
      }
      drawOverlay(w, h, cWorld);
    };

    window.__mimateRenderMap = renderMap;

    const setSelection = (lat, lon, pan = false, nextZoom = null) => {
      selectedLat = Math.max(-85, Math.min(85, lat));
      selectedLon = Math.max(-180, Math.min(180, lon));
      if (latInput) latInput.value = selectedLat.toFixed(6);
      if (lonInput) lonInput.value = selectedLon.toFixed(6);
      if (pan) {
        centerLat = selectedLat;
        centerLon = selectedLon;
      }
      if (nextZoom !== null) {
        zoom = Math.max(5, Math.min(18, nextZoom));
      }
      renderMap();
    };

    let dragging = false;
    let moved = false;
    let startX = 0;
    let startY = 0;
    let startWorld = null;

    mapEl.addEventListener("pointerdown", (e) => {
      if (e.button !== 0 && e.pointerType === "mouse") return;
      dragging = true;
      moved = false;
      startX = e.clientX;
      startY = e.clientY;
      startWorld = latLonToWorld(centerLat, centerLon, zoom);
      mapEl.setPointerCapture(e.pointerId);
    });
    mapEl.addEventListener("pointermove", (e) => {
      if (!dragging || !startWorld) return;
      const dx = e.clientX - startX;
      const dy = e.clientY - startY;
      if (Math.hypot(dx, dy) > 5) moved = true;
      if (moved) {
        const next = worldToLatLon(startWorld.x - dx, startWorld.y - dy, zoom);
        centerLat = Math.max(-85, Math.min(85, next.lat));
        centerLon = Math.max(-180, Math.min(180, next.lon));
        renderMap();
      }
    });
    mapEl.addEventListener("pointerup", (e) => {
      if (!dragging) return;
      dragging = false;
      if (!moved) {
        const rect = mapEl.getBoundingClientRect();
        const cWorld = latLonToWorld(centerLat, centerLon, zoom);
        const wx = cWorld.x + (e.clientX - rect.left - rect.width / 2);
        const wy = cWorld.y + (e.clientY - rect.top - rect.height / 2);
        const ll = worldToLatLon(wx, wy, zoom);
        setSelection(ll.lat, ll.lon, false);
      }
    });
    mapEl.addEventListener(
      "wheel",
      (e) => {
        e.preventDefault();
        const delta = e.deltaY < 0 ? 1 : -1;
        const nextZ = Math.max(5, Math.min(18, zoom + delta));
        if (nextZ !== zoom) {
          zoom = nextZ;
          renderMap();
        }
      },
      { passive: false }
    );

    if (zoomInBtn) {
      zoomInBtn.addEventListener("click", () => {
        zoom = Math.min(18, zoom + 1);
        renderMap();
      });
    }
    if (zoomOutBtn) {
      zoomOutBtn.addEventListener("click", () => {
        zoom = Math.max(5, zoom - 1);
        renderMap();
      });
    }
    if (locateBtn) {
      locateBtn.addEventListener("click", () => {
        if (!cfg.hasVehicle) return;
        setSelection(cfg.vehicleLat, cfg.vehicleLon, true, 16);
      });
    }
    if (radSlider && radInput) {
      radSlider.addEventListener("input", () => {
        radInput.value = radSlider.value;
        renderMap();
      });
      radInput.addEventListener("input", () => {
        const v = Math.max(50, Math.min(1000, parseInt(radInput.value, 10) || 150));
        radSlider.value = String(v);
        renderMap();
      });
    }
    const syncFromInputs = () => {
      const la = parseFloat(latInput?.value || "");
      const lo = parseFloat(lonInput?.value || "");
      if (Number.isFinite(la) && Number.isFinite(lo)) {
        selectedLat = la;
        selectedLon = lo;
        centerLat = la;
        centerLon = lo;
        renderMap();
      }
    };
    if (latInput) latInput.addEventListener("change", syncFromInputs);
    if (lonInput) lonInput.addEventListener("change", syncFromInputs);

    window.addEventListener("resize", () => {
      if (geofenceModal?.open) renderMap();
    });

    const geofenceModal = document.getElementById("geofence-modal");
    const geoModalTitle = document.getElementById("geo-modal-title");
    const geoIDInput = document.getElementById("geo-id");
    const geoPlanSelect = document.getElementById("geo-plan");

    const openGeofenceModal = (fence = null, triggerNearby = false) => {
      if (!geofenceModal) return;
      if (fence) {
        if (geoModalTitle) geoModalTitle.textContent = "编辑围栏";
        if (geoIDInput) geoIDInput.value = String(fence.ID || fence.id || "");
        if (nameInput) nameInput.value = fence.Name || fence.name || "";
        const radVal = Math.round(fence.RadiusMeters || fence.radius_meters || 150);
        if (radInput) radInput.value = String(radVal);
        if (radSlider) radSlider.value = String(Math.max(50, Math.min(1000, radVal)));
        if (geoPlanSelect) geoPlanSelect.value = fence.TariffPlanID ? String(fence.TariffPlanID) : "";
        const la = Number(fence.CenterLat ?? fence.center_lat);
        const lo = Number(fence.CenterLon ?? fence.center_lon);
        if (Number.isFinite(la) && Number.isFinite(lo)) {
          selectedLat = la;
          selectedLon = lo;
          centerLat = la;
          centerLon = lo;
          zoom = 16;
          if (latInput) latInput.value = la.toFixed(6);
          if (lonInput) lonInput.value = lo.toFixed(6);
        }
      } else {
        if (geoModalTitle) geoModalTitle.textContent = "新建围栏";
        if (geoIDInput) geoIDInput.value = "";
        if (nameInput) nameInput.value = "";
        if (radInput) radInput.value = "150";
        if (radSlider) radSlider.value = "150";
        if (geoPlanSelect) geoPlanSelect.value = "";
        if (cfg.hasVehicle) {
          selectedLat = cfg.vehicleLat;
          selectedLon = cfg.vehicleLon;
          centerLat = cfg.vehicleLat;
          centerLon = cfg.vehicleLon;
          zoom = 15;
          if (latInput) latInput.value = cfg.vehicleLat.toFixed(6);
          if (lonInput) lonInput.value = cfg.vehicleLon.toFixed(6);
        } else {
          selectedLat = null;
          selectedLon = null;
          if (latInput) latInput.value = "";
          if (lonInput) lonInput.value = "";
        }
      }
      geofenceModal.showModal();
      requestAnimationFrame(() => {
        renderMap();
        if (triggerNearby && findStationsBtn) findStationsBtn.click();
      });
    };

    const newFenceBtn = document.getElementById("open-geofence-new");
    if (newFenceBtn) newFenceBtn.addEventListener("click", () => openGeofenceModal(null, false));
    const nearbyFenceBtn = document.getElementById("open-geofence-stations");
    if (nearbyFenceBtn) nearbyFenceBtn.addEventListener("click", () => openGeofenceModal(null, true));
    for (const btn of document.querySelectorAll("[data-edit-geofence]")) {
      btn.addEventListener("click", () => {
        try {
          openGeofenceModal(JSON.parse(btn.dataset.editGeofence || "{}"), false);
        } catch {
          // ignore malformed payload
        }
      });
    }

    // Quick-create geofence from any charging record that has WGS-84 coordinates.
    for (const btn of document.querySelectorAll("[data-pick-geofence]")) {
      btn.addEventListener("click", () => {
        const la = parseFloat(btn.dataset.lat || "");
        const lo = parseFloat(btn.dataset.lon || "");
        if (!Number.isFinite(la) || !Number.isFinite(lo)) return;
        openGeofenceModal({
          ID: "",
          Name: btn.dataset.name || "",
          CenterLat: la,
          CenterLon: lo,
          RadiusMeters: 150,
          TariffPlanID: null,
        }, false);
      });
    }

    // Nearby Xiaomi supercharger / public charging station discovery & auto TOU preset.
    const findStationsBtn = document.getElementById("map-find-stations");
    const keywordInput = document.getElementById("map-station-keyword");
    const stationsPanel = document.getElementById("nearby-stations-panel");
    const stationsTitle = document.getElementById("nearby-stations-title");
    const stationsList = document.getElementById("nearby-stations-list");
    const stationsCloseBtn = document.getElementById("nearby-stations-close");
    const csrfToken = mapEl.dataset.csrf || "";

    if (stationsCloseBtn && stationsPanel) {
      stationsCloseBtn.addEventListener("click", () => {
        stationsPanel.hidden = true;
      });
    }

    const renderStationPriceDetail = (box, detail) => {
      box.replaceChildren();
      if (detail.park_fee) {
        const pf = document.createElement("p");
        pf.className = "muted";
        pf.textContent = `停车说明：${detail.park_fee}`;
        box.append(pf);
      }
      if (detail.plug_and_charge) {
        const pnc = document.createElement("p");
        pnc.className = "muted";
        pnc.textContent = `即插即充：${detail.plug_and_charge}`;
        box.append(pnc);
      }
      const periods = detail.price_periods || [];
      if (!periods.length) {
        const empty = document.createElement("p");
        empty.className = "muted";
        empty.textContent = "该站暂未返回分时段电价。";
        box.append(empty);
        return;
      }
      const tbl = document.createElement("table");
      tbl.className = "station-price-table";
      const thead = document.createElement("thead");
      const htr = document.createElement("tr");
      for (const h of ["时段", "峰谷", "电费", "服务费", "合计(¥/kWh)"]) {
        const th = document.createElement("th");
        th.textContent = h;
        htr.append(th);
      }
      thead.append(htr);
      tbl.append(thead);
      const tbody = document.createElement("tbody");
      for (const p of periods) {
        const tr = document.createElement("tr");
        const cells = [
          `${p.start_time}-${p.end_time}`,
          p.label,
          Number(p.electricity_fee || 0).toFixed(4),
          Number(p.service_fee || 0).toFixed(4),
          Number(p.total_price || 0).toFixed(4),
        ];
        for (const c of cells) {
          const td = document.createElement("td");
          td.textContent = c;
          tr.append(td);
        }
        tbody.append(tr);
      }
      tbl.append(tbody);
      box.append(tbl);
    };

    if (findStationsBtn && stationsPanel && stationsList) {
      findStationsBtn.addEventListener("click", async () => {
        const qLat = selectedLat !== null ? selectedLat : centerLat;
        const qLon = selectedLon !== null ? selectedLon : centerLon;
        const kw = (keywordInput?.value || "").trim();
        const origText = findStationsBtn.textContent;
        findStationsBtn.disabled = true;
        findStationsBtn.textContent = "搜索中…";
        stationsPanel.hidden = false;
        stationsList.replaceChildren();
        try {
          const params = new URLSearchParams({ lat: qLat.toFixed(6), lon: qLon.toFixed(6) });
          if (kw) params.set("keyword", kw);
          const resp = await fetch(`/admin/stations/nearby?${params.toString()}`, { credentials: "same-origin" });
          const data = await resp.json().catch(() => ({}));
          if (!resp.ok) {
            throw new Error(data.error || `HTTP ${resp.status}`);
          }
          const list = data.stations || [];
          discoveredStations = list;
          renderMap();
          if (stationsTitle) {
            const superCnt = list.filter((s) => s.is_supercharger).length;
            stationsTitle.textContent = `附近充电站（共 ${list.length} 座，其中超充 ${superCnt} 座）`;
          }
          if (!list.length) {
            const empty = document.createElement("p");
            empty.className = "muted";
            empty.textContent = "当前范围未找到匹配充电站，可尝试拖动地图或更换关键词。";
            stationsList.append(empty);
            return;
          }
          for (const st of list) {
            const card = document.createElement("div");
            card.className = st.is_supercharger ? "station-card is-supercharger" : "station-card";

            const titleRow = document.createElement("div");
            titleRow.className = "station-title-row";
            if (st.is_supercharger) {
              const badge = document.createElement("span");
              badge.className = "badge badge-super";
              badge.textContent = "超充";
              titleRow.append(badge);
            }
            const nameSpan = document.createElement("span");
            nameSpan.textContent = st.station_name || st.station_id;
            titleRow.append(nameSpan);
            card.append(titleRow);

            const meta = document.createElement("div");
            meta.className = "station-meta";
            const metaParts = [];
            if (st.operator) metaParts.push(st.operator);
            if (st.super_max_power > 0) metaParts.push(`超充 ${Math.round(st.super_max_power)}kW (${st.super_free}/${st.super_total})`);
            else if (st.fast_max_power > 0) metaParts.push(`快充 ${Math.round(st.fast_max_power)}kW (${st.fast_free}/${st.fast_total})`);
            if (st.distance_m > 0) metaParts.push(st.distance_m >= 1000 ? `${(st.distance_m / 1000).toFixed(1)}km` : `${st.distance_m}m`);
            if (st.total_fee > 0) metaParts.push(`参考 ¥${Number(st.total_fee).toFixed(2)}/kWh`);
            for (const mp of metaParts) {
              const sp = document.createElement("span");
              sp.textContent = mp;
              meta.append(sp);
            }
            card.append(meta);

            if (st.address) {
              const addr = document.createElement("div");
              addr.className = "muted";
              addr.textContent = st.address;
              card.append(addr);
            }

            const actions = document.createElement("div");
            actions.className = "station-actions";

            const detailBox = document.createElement("div");
            detailBox.className = "station-detail-box";
            detailBox.hidden = true;

            const previewBtn = document.createElement("button");
            previewBtn.type = "button";
            previewBtn.className = "btn btn-sm";
            previewBtn.textContent = "预览峰谷电价";
            previewBtn.addEventListener("click", async () => {
              if (!detailBox.hidden) {
                detailBox.hidden = true;
                return;
              }
              previewBtn.disabled = true;
              try {
                const dr = await fetch(`/admin/stations/${encodeURIComponent(st.station_id)}/detail`, { credentials: "same-origin" });
                const dd = await dr.json().catch(() => ({}));
                if (!dr.ok) throw new Error(dd.error || `HTTP ${dr.status}`);
                renderStationPriceDetail(detailBox, dd);
                detailBox.hidden = false;
              } catch (err) {
                detailBox.textContent = `获取电价失败：${err.message}`;
                detailBox.hidden = false;
              } finally {
                previewBtn.disabled = false;
              }
            });
            actions.append(previewBtn);

            const createForm = document.createElement("form");
            createForm.method = "POST";
            createForm.action = "/admin/geofences/from-station";
            const addHidden = (k, v) => {
              const inp = document.createElement("input");
              inp.type = "hidden";
              inp.name = k;
              inp.value = v;
              createForm.append(inp);
            };
            addHidden("csrf_token", csrfToken);
            addHidden("station_id", st.station_id);
            addHidden("name", st.station_name || st.station_id);
            addHidden("radius_meters", String(Math.max(50, parseInt(radInput?.value, 10) || 150)));
            addHidden("import_tariff", "true");
            const createBtn = document.createElement("button");
            createBtn.type = "submit";
            createBtn.className = "btn btn-sm btn-primary";
            createBtn.textContent = "一键建围栏+设电价";
            createForm.append(createBtn);
            actions.append(createForm);

            const pickBtn = document.createElement("button");
            pickBtn.type = "button";
            pickBtn.className = "btn btn-sm";
            pickBtn.textContent = "选点填入";
            pickBtn.addEventListener("click", () => {
              if (nameInput) nameInput.value = st.station_name || st.station_id;
              setSelection(st.wgs84_lat, st.wgs84_lon, true, 16);
              mapEl.scrollIntoView({ behavior: "smooth", block: "center" });
            });
            actions.append(pickBtn);

            card.append(actions);
            card.append(detailBox);
            stationsList.append(card);
          }
        } catch (err) {
          const msg = document.createElement("p");
          msg.className = "muted";
          msg.textContent = `查询失败：${err.message}`;
          stationsList.append(msg);
        } finally {
          findStationsBtn.disabled = false;
          findStationsBtn.textContent = origText;
        }
      });
    }
  }

  // Copy-to-clipboard buttons for Markdown reports & HA Lovelace YAML.
  for (const btn of document.querySelectorAll("[data-copy-target]")) {
    btn.addEventListener("click", async () => {
      const targetId = btn.dataset.copyTarget;
      const el = targetId ? document.getElementById(targetId) : null;
      if (!el) return;
      const text = "value" in el ? el.value : el.textContent || "";
      const orig = btn.textContent;
      try {
        await navigator.clipboard.writeText(text);
        btn.textContent = "已复制 ✓";
      } catch (_) {
        if ("select" in el) el.select();
        btn.textContent = "请按 Ctrl/Cmd+C";
      }
      setTimeout(() => {
        btn.textContent = orig;
      }, 1800);
    });
  }

  // On-demand memory-only parking photo preview (lazy loaded only on click) + lightbox modal.
  const photoGrid = document.getElementById("parking-photo-grid");
  const photoStatus = document.getElementById("parking-photo-status");
  const photoLightbox = document.getElementById("photo-lightbox");
  const photoLightboxImg = document.getElementById("photo-lightbox-img");
  const photoLightboxTitle = document.getElementById("photo-lightbox-title");
  const photoLightboxCounter = document.getElementById("photo-lightbox-counter");
  const photoLightboxPrev = document.getElementById("photo-lightbox-prev");
  const photoLightboxNext = document.getElementById("photo-lightbox-next");
  let galleryItems = [];
  let galleryIndex = 0;

  const renderLightboxItem = (idx) => {
    if (!galleryItems.length || !photoLightboxImg) return;
    galleryIndex = ((idx % galleryItems.length) + galleryItems.length) % galleryItems.length;
    const cur = galleryItems[galleryIndex];
    photoLightboxImg.src = cur.src;
    photoLightboxImg.alt = cur.label;
    if (photoLightboxTitle) {
      photoLightboxTitle.textContent = cur.timeText ? `${cur.label} · ${cur.timeText}` : cur.label;
    }
    if (photoLightboxCounter) {
      photoLightboxCounter.textContent = `${galleryIndex + 1} / ${galleryItems.length}`;
    }
    const multi = galleryItems.length > 1;
    if (photoLightboxPrev) photoLightboxPrev.hidden = !multi;
    if (photoLightboxNext) photoLightboxNext.hidden = !multi;
  };

  const openPhotoLightbox = (idx) => {
    if (!photoLightbox || typeof photoLightbox.showModal !== "function" || !galleryItems.length) return;
    renderLightboxItem(idx);
    photoLightbox.showModal();
  };

  if (photoLightbox) {
    if (photoLightboxPrev) {
      photoLightboxPrev.addEventListener("click", () => renderLightboxItem(galleryIndex - 1));
    }
    if (photoLightboxNext) {
      photoLightboxNext.addEventListener("click", () => renderLightboxItem(galleryIndex + 1));
    }
    document.addEventListener("keydown", (e) => {
      if (!photoLightbox.open || galleryItems.length <= 1) return;
      if (e.key === "ArrowLeft") {
        e.preventDefault();
        renderLightboxItem(galleryIndex - 1);
      } else if (e.key === "ArrowRight") {
        e.preventDefault();
        renderLightboxItem(galleryIndex + 1);
      }
    });
    if (!("closedBy" in HTMLDialogElement.prototype)) {
      const isOutside = (e, dialog) => {
        const r = dialog.getBoundingClientRect();
        return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
      };
      let pressedOutside = false;
      photoLightbox.addEventListener("pointerdown", (e) => {
        pressedOutside = isOutside(e, photoLightbox);
      });
      photoLightbox.addEventListener("pointerup", (e) => {
        if (pressedOutside && isOutside(e, photoLightbox)) {
          closeTopLayer(photoLightbox, "cancel");
        }
        pressedOutside = false;
      });
    }
  }

  for (const btn of document.querySelectorAll("[data-load-photos]")) {
    btn.addEventListener("click", async () => {
      const vid = btn.dataset.loadPhotos;
      if (!vid || !photoGrid || !photoStatus) return;
      photoStatus.textContent = "正在从小米云端按需拉取环视图元数据…";
      photoGrid.textContent = "";
      photoGrid.classList.remove("has-overhead");
      galleryItems = [];
      try {
        const res = await fetch(`/admin/vehicles/${encodeURIComponent(vid)}/parking-photos`, {
          credentials: "same-origin",
        });
        if (!res.ok) {
          photoStatus.textContent = `加载失败（HTTP ${res.status}）`;
          return;
        }
        const rawItems = await res.json();
        if (!Array.isArray(rawItems) || rawItems.length === 0) {
          photoStatus.textContent = "当前暂无云端缓存的泊车环视图。";
          return;
        }
        const labelMap = {
          OVERHEAD: "俯视图",
          FRONT: "前视",
          REAR: "后视",
          BACK: "后视",
          LEFT: "左视",
          RIGHT: "右视",
        };
        const orderMap = {
          OVERHEAD: 0,
          FRONT: 1,
          REAR: 2,
          BACK: 2,
          LEFT: 3,
          RIGHT: 4,
        };
        const items = rawItems.slice().sort((a, b) => {
          const oa = orderMap[a.picture_type] ?? 5;
          const ob = orderMap[b.picture_type] ?? 5;
          return oa - ob;
        });
        const hasOverhead = items.some((it) => it.picture_type === "OVERHEAD");
        photoGrid.classList.toggle("has-overhead", hasOverhead);

        const stamp = Date.now();
        items.forEach((it, idx) => {
          const label = labelMap[it.picture_type] || it.picture_type;
          const timeText = it.captured_at ? new Date(it.captured_at).toLocaleString("zh-CN") : "";
          const src = `/admin/vehicles/${encodeURIComponent(vid)}/parking-photos/${encodeURIComponent(it.picture_type)}?t=${stamp}`;
          galleryItems.push({ label, timeText, src });

          const fig = document.createElement("figure");
          fig.className = "photo-card";
          fig.dataset.photoRole = it.picture_type === "OVERHEAD" ? "overhead" : "side";

          const trigger = document.createElement("button");
          trigger.type = "button";
          trigger.className = "photo-trigger";
          trigger.setAttribute("aria-label", `放大查看${label}`);
          trigger.addEventListener("click", () => openPhotoLightbox(idx));

          const media = document.createElement("span");
          media.className = "photo-media";

          const img = document.createElement("img");
          img.alt = label;
          img.loading = "lazy";
          img.src = src;

          const zoomHint = document.createElement("span");
          zoomHint.className = "photo-zoom-hint";
          zoomHint.setAttribute("aria-hidden", "true");
          zoomHint.textContent = "放大";

          media.appendChild(img);
          media.appendChild(zoomHint);

          const cap = document.createElement("figcaption");
          const labelEl = document.createElement("span");
          labelEl.className = "photo-label";
          labelEl.textContent = label;
          cap.appendChild(labelEl);
          if (timeText) {
            const timeEl = document.createElement("span");
            timeEl.className = "photo-time num";
            timeEl.textContent = timeText;
            cap.appendChild(timeEl);
          }

          trigger.appendChild(media);
          trigger.appendChild(cap);
          fig.appendChild(trigger);
          photoGrid.appendChild(fig);
        });
        photoStatus.textContent = `已加载 ${items.length} 张环视图，点击任意图片可放大预览（内存临时解密，关闭页面即释放）。`;
      } catch (_) {
        photoStatus.textContent = "加载泊车环视图失败，请稍后重试。";
      }
    });
  }
})();
