// ============================================================================
// Renology Notification Centre, Live Web Toasts & Chrome App Web Push Module
// Pure Vanilla JS — Zero External Dependencies
// ============================================================================
window.RenologyNotifications = (function () {
  'use strict';

  const isLocalKiosk = (window.location.hostname === 'localhost' || window.location.hostname === '127.0.0.1');
  const POLL_INTERVAL_MS = 15000;
  const TOAST_AUTO_HIDE_MS = {
    critical: 14000,
    warning: 10000,
    recovery: 8000,
    info: 7000
  };

  let swRegistration = null;
  let currentPushSub = null;
  let vapidPublicKey = null;
  let subscribedDevices = [];
  let storageBackend = 'sqlite';
  let notifications = [];
  let alertConfig = null;
  let activeFilter = 'all';
  let pollTimer = null;
  let isAsleep = false;
  let initializedFeed = false;
  const seenIDs = new Set();

  // DOM Elements
  const elAlertsBtn = document.getElementById('alertsBtn');
  const elAlertsUnreadBadge = document.getElementById('alertsUnreadBadge');
  const elAlertsPushDot = document.getElementById('alertsPushDot');
  const elAlertsModal = document.getElementById('alertsModal');
  const elAlertsCloseBtn = document.getElementById('alertsCloseBtn');
  const elAlertsMarkAllBtn = document.getElementById('alertsMarkAllBtn');
  const elTogglePushBtn = document.getElementById('togglePushBtn');
  const elTestPushBtn = document.getElementById('testPushBtn');
  const elSendDailySummaryBtn = document.getElementById('sendDailySummaryBtn');
  const elSchedSunrise = document.getElementById('schedSunrise');
  const elSchedSunset = document.getElementById('schedSunset');
  const elSchedSummary = document.getElementById('schedSummary');
  const elPushStatusMsg = document.getElementById('pushStatusMsg');
  const elPushBackendPill = document.getElementById('pushBackendPill');
  const elPushDeviceList = document.getElementById('pushDeviceList');
  const elFeed = document.getElementById('notificationsFeed');
  const elToastStack = document.getElementById('toastStack');
  const elFilterBtns = document.querySelectorAll('.notif-filter-btn');

  // Threshold Settings Elements
  const elCfgEnabled = document.getElementById('cfgAlertsEnabled');
  const elCfgWarnSoc = document.getElementById('cfgLowBattWarn');
  const elCfgCritSoc = document.getElementById('cfgLowBattCrit');
  const elCfgWarnV = document.getElementById('cfgLowBattWarnV');
  const elCfgCritV = document.getElementById('cfgLowBattCritV');
  const elCfgFreezeWarn = document.getElementById('cfgFreezeWarn');
  const elCfgFreezeCrit = document.getElementById('cfgFreezeCrit');
  const elCfgLinkMin = document.getElementById('cfgLinkStaleMin');
  const elCfgCamMin = document.getElementById('cfgCamOfflineMin');
  const elCfgRecovery = document.getElementById('cfgNotifyRecovery');
  const elCfgSunup = document.getElementById('cfgSunupEnabled');
  const elCfgSundown = document.getElementById('cfgSundownEnabled');
  const elCfgDailySummary = document.getElementById('cfgDailySummaryEnabled');
  const elCfgDailySummaryHour = document.getElementById('cfgDailySummaryHour');
  const elCfgSaveBtn = document.getElementById('cfgSaveBtn');
  const elCfgSaveStatus = document.getElementById('cfgSaveStatus');

  function escapeHTML(str) {
    return String(str || '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function urlBase64ToUint8Array(base64String) {
    const padding = '='.repeat((4 - (base64String.length % 4)) % 4);
    const base64 = (base64String + padding).replace(/-/g, '+').replace(/_/g, '/');
    const raw = window.atob(base64);
    const out = new Uint8Array(raw.length);
    for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
    return out;
  }

  function formatTorontoTime(iso) {
    if (!iso) return '';
    try {
      const d = new Date(iso);
      return d.toLocaleString('en-CA', {
        timeZone: 'America/Toronto',
        month: 'short',
        day: 'numeric',
        hour: 'numeric',
        minute: '2-digit',
        hour12: true
      });
    } catch (_) {
      return iso;
    }
  }

  function formatRelative(iso) {
    if (!iso) return '';
    const diffSec = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
    if (diffSec < 60) return 'just now';
    const mins = Math.floor(diffSec / 60);
    if (mins < 60) return `${mins}m ago`;
    const hrs = Math.floor(mins / 60);
    if (hrs < 24) return `${hrs}h ago`;
    const days = Math.floor(hrs / 24);
    return `${days}d ago`;
  }

  function isPushSupported() {
    return ('serviceWorker' in navigator) && ('PushManager' in window) && ('Notification' in window) && window.isSecureContext;
  }

  async function endpointSubscriptionID(endpoint) {
    if (!endpoint || !window.crypto || !window.crypto.subtle) return '';
    try {
      const bytes = new TextEncoder().encode(String(endpoint).trim());
      const digest = await window.crypto.subtle.digest('SHA-256', bytes);
      const arr = Array.from(new Uint8Array(digest).slice(0, 16));
      return arr.map((b) => b.toString(16).padStart(2, '0')).join('');
    } catch (_) {
      return '';
    }
  }

  async function isLocalSubRegisteredOnServer() {
    if (!currentPushSub) return false;
    const localID = await endpointSubscriptionID(currentPushSub.endpoint);
    if (!localID) return true; // fallback when SubtleCrypto unavailable
    return subscribedDevices.some((d) => d.id === localID);
  }

  async function resubscribeFreshPush() {
    if (!swRegistration) {
      swRegistration = await navigator.serviceWorker.register('/sw.js', { scope: '/' });
    }
    await navigator.serviceWorker.ready;
    if (currentPushSub) {
      try { await currentPushSub.unsubscribe(); } catch (_) {}
      currentPushSub = null;
    }
    if (!vapidPublicKey) {
      const r = await fetch('/api/notifications/push/vapid-public-key');
      if (r.ok) {
        const d = await r.json();
        vapidPublicKey = d.public_key || null;
      }
    }
    if (!vapidPublicKey || Notification.permission !== 'granted') {
      return false;
    }
    const sub = await swRegistration.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: urlBase64ToUint8Array(vapidPublicKey)
    });
    const subJSON = sub.toJSON();
    const resp = await fetch('/api/notifications/push/subscribe', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        endpoint: subJSON.endpoint,
        keys: subJSON.keys
      })
    });
    if (!resp.ok) {
      try { await sub.unsubscribe(); } catch (_) {}
      return false;
    }
    currentPushSub = sub;
    const keyResp = await fetch('/api/notifications/push/vapid-public-key');
    if (keyResp.ok) {
      const d = await keyResp.json();
      subscribedDevices = d.devices || [];
    }
    return true;
  }

  async function initPushSupport() {
    try {
      if ('serviceWorker' in navigator && !isLocalKiosk) {
        swRegistration = await navigator.serviceWorker.register('/sw.js', { scope: '/' });
        swRegistration.update().catch(() => {});
        if ('PushManager' in window && swRegistration) {
          currentPushSub = await swRegistration.pushManager.getSubscription();
        }
      }
      const resp = await fetch('/api/notifications/push/vapid-public-key');
      if (resp.ok) {
        const data = await resp.json();
        vapidPublicKey = data.public_key || null;
        subscribedDevices = data.devices || [];
        storageBackend = data.storage_backend || storageBackend;
      }
      // If this browser holds a stale local PushSubscription that the server
      // pruned (e.g. after HTTP 410 Gone), clear and transparently refresh it.
      if (currentPushSub && !(await isLocalSubRegisteredOnServer())) {
        const refreshed = await resubscribeFreshPush().catch(() => false);
        if (!refreshed) {
          currentPushSub = null;
        }
      }
    } catch (_) {}
    updatePushUI();
  }

  function updatePushUI(statusHTML) {
    const supported = isPushSupported();
    const isSub = !!currentPushSub;

    if (elAlertsPushDot) {
      elAlertsPushDot.style.display = isSub ? 'inline-block' : 'none';
    }
    if (elAlertsBtn) {
      elAlertsBtn.classList.toggle('push-active', isSub);
    }
    if (elPushBackendPill) {
      const labelMap = { firestore: 'Cloud Firestore', sqlite: 'Local SQLite', memory: 'In-Memory' };
      elPushBackendPill.textContent = labelMap[storageBackend] || storageBackend;
    }
    if (elTogglePushBtn) {
      if (isLocalKiosk) {
        elTogglePushBtn.disabled = true;
        elTogglePushBtn.textContent = 'Web Toasts Active (Kiosk)';
      } else if (!supported) {
        elTogglePushBtn.disabled = true;
        elTogglePushBtn.textContent = 'Push Unsupported Here';
      } else {
        elTogglePushBtn.disabled = false;
        elTogglePushBtn.classList.toggle('primary-action', !isSub);
        elTogglePushBtn.textContent = isSub ? 'Disable Push on This Device' : 'Enable Phone / Chrome Push';
      }
    }
    if (elTestPushBtn) {
      elTestPushBtn.disabled = false;
      elTestPushBtn.textContent = isSub ? 'Send Test Push & Toast' : 'Send Test Web Alert';
    }
    if (elPushStatusMsg) {
      if (statusHTML) {
        elPushStatusMsg.innerHTML = statusHTML;
      } else if (isLocalKiosk) {
        elPushStatusMsg.innerHTML = 'Local kiosk mode: live alerts appear directly on screen. Enable phone push from <strong>solar.sfle.ca</strong> on your phone Chrome App.';
      } else if (!supported) {
        elPushStatusMsg.textContent = 'Web Push requires HTTPS and a supported browser. On iPhone/iPad, add Renology to your Home Screen via Safari first.';
      } else if (Notification.permission === 'denied') {
        elPushStatusMsg.innerHTML = '<span class="notif-err">Notifications are blocked in Chrome site settings. Allow notifications for this site and reload.</span>';
      } else if (isSub) {
        elPushStatusMsg.innerHTML = '<span class="notif-ok">✓ Chrome push active on this device</span> — phone alerts will arrive even when the app is closed.';
      } else {
        elPushStatusMsg.textContent = 'Enable push on this device to receive instant Android / Chrome App alerts for low battery, freeze guard, faults, and link loss.';
      }
    }
    if (elPushDeviceList) {
      if (!subscribedDevices.length) {
        elPushDeviceList.innerHTML = '<li class="push-device-empty">No phones or browsers subscribed yet.</li>';
      } else {
        elPushDeviceList.innerHTML = subscribedDevices.map((d) =>
          `<li><span>📱 ${escapeHTML(d.device_label || 'Browser')}</span><span class="push-device-time">Updated ${escapeHTML(formatRelative(d.updated_at))}</span></li>`
        ).join('');
      }
    }
  }

  async function togglePushSubscription() {
    if (!elTogglePushBtn) return;
    elTogglePushBtn.disabled = true;
    try {
      if (!swRegistration) {
        swRegistration = await navigator.serviceWorker.register('/sw.js', { scope: '/' });
      }
      await navigator.serviceWorker.ready;

      if (currentPushSub) {
        const endpoint = currentPushSub.endpoint;
        await currentPushSub.unsubscribe();
        await fetch('/api/notifications/push/unsubscribe', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ endpoint })
        });
        currentPushSub = null;
        await initPushSupport();
        updatePushUI('Push notifications disabled on this device.');
        return;
      }

      const perm = await Notification.requestPermission();
      if (perm !== 'granted') {
        updatePushUI(`<span class="notif-err">Notification permission was ${escapeHTML(perm)}.</span>`);
        return;
      }

      if (!vapidPublicKey) {
        const r = await fetch('/api/notifications/push/vapid-public-key');
        const d = await r.json();
        vapidPublicKey = d.public_key;
      }
      if (!vapidPublicKey) {
        throw new Error('Server VAPID public key unavailable');
      }

      const sub = await swRegistration.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: urlBase64ToUint8Array(vapidPublicKey)
      });
      const subJSON = sub.toJSON();
      const resp = await fetch('/api/notifications/push/subscribe', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          endpoint: subJSON.endpoint,
          keys: subJSON.keys
        })
      });
      if (!resp.ok) {
        const errData = await resp.json().catch(() => ({}));
        throw new Error(errData.error || `HTTP ${resp.status}`);
      }
      currentPushSub = sub;
      await initPushSupport();
      updatePushUI('<span class="notif-ok">✓ Subscribed!</span> Tap <strong>Send Test Push &amp; Toast</strong> to confirm notifications arrive on your phone.');
    } catch (err) {
      updatePushUI(`<span class="notif-err">Push setup failed: ${escapeHTML(err.message)}</span>`);
    } finally {
      elTogglePushBtn.disabled = false;
    }
  }

  async function postTargetedAlert(url, label) {
    const attemptSend = async () => {
      const body = { broadcast: true };
      if (currentPushSub) body.endpoint = currentPushSub.endpoint;
      const resp = await fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body)
      });
      const data = await resp.json().catch(() => ({}));
      return { resp, data };
    };

    // Ensure any stale local subscription is refreshed before posting.
    if (currentPushSub && !(await isLocalSubRegisteredOnServer())) {
      const ok = await resubscribeFreshPush().catch(() => false);
      if (!ok) currentPushSub = null;
    }

    let { resp, data } = await attemptSend();

    // Auto-recover once if server pruned this endpoint between page load and click.
    if (!resp.ok && resp.status === 400 && /not registered/i.test(data.error || '') && currentPushSub) {
      const ok = await resubscribeFreshPush().catch(() => false);
      if (!ok) currentPushSub = null;
      ({ resp, data } = await attemptSend());
    }

    if (!resp.ok) {
      throw new Error(data.error || `HTTP ${resp.status}`);
    }

    if (data.notification) {
      seenIDs.add(data.notification.id);
      showToast(data.notification);
    }

    await initPushSupport();
    await fetchNotifications({ silentToasts: true });
    if (data.push && data.push.total > 0) {
      const prunedNote = data.push.removed > 0 ? ` (${data.push.removed} expired removed)` : '';
      updatePushUI(`<span class="notif-ok">✓ ${escapeHTML(label)} sent</span> to ${data.push.sent}/${data.push.total} device(s)${prunedNote} + web toast displayed.`);
    } else {
      updatePushUI(`<span class="notif-ok">✓ ${escapeHTML(label)} shown in web centre.</span> Enable Chrome push above to send to your devices too.`);
    }
  }

  async function sendTestAlert() {
    if (!elTestPushBtn) return;
    elTestPushBtn.disabled = true;
    try {
      await postTargetedAlert('/api/notifications/push/test', 'Test alert');
    } catch (err) {
      updatePushUI(`<span class="notif-err">Test alert failed: ${escapeHTML(err.message)}</span>`);
    } finally {
      elTestPushBtn.disabled = false;
    }
  }

  async function sendDailySummaryNow() {
    if (!elSendDailySummaryBtn) return;
    elSendDailySummaryBtn.disabled = true;
    try {
      await postTargetedAlert('/api/notifications/daily-summary', 'Daily stats summary');
    } catch (err) {
      updatePushUI(`<span class="notif-err">Daily summary failed: ${escapeHTML(err.message)}</span>`);
    } finally {
      elSendDailySummaryBtn.disabled = false;
    }
  }

  function renderSolarSchedule(sched) {
    if (!sched) return;
    if (elSchedSunrise) {
      elSchedSunrise.textContent = (sched.sunrise_time || '--:--') + (sched.sunup_sent_today ? ' ✓' : '');
    }
    if (elSchedSunset) {
      elSchedSunset.textContent = (sched.sunset_time || '--:--') + (sched.sundown_sent_today ? ' ✓' : '');
    }
    if (elSchedSummary) {
      elSchedSummary.textContent = (sched.summary_time || '9:00 PM') + (sched.summary_sent_today ? ' ✓' : '');
    }
  }

  function showToast(n) {
    if (!elToastStack || !n) return;
    const sev = n.severity || 'info';
    const slotTag = String(n.tag || n.rule_key || n.category || 'renology-alert');
    // Replace any already-visible toast for the same topic so toasts never stack up.
    Array.from(elToastStack.children).forEach((existing) => {
      if (existing.getAttribute('data-slot-tag') === slotTag) {
        elToastStack.removeChild(existing);
      }
    });
    const toast = document.createElement('div');
    toast.className = `renology-toast severity-${sev}`;
    toast.setAttribute('data-slot-tag', slotTag);
    toast.setAttribute('role', sev === 'critical' ? 'alert' : 'status');
    toast.innerHTML = `
      <div class="toast-body-wrap">
        <div class="toast-title">${escapeHTML(n.title || 'Renology Alert')}</div>
        <div class="toast-msg">${escapeHTML(n.body || '')}</div>
        <div class="toast-meta">${escapeHTML(formatTorontoTime(n.timestamp))} · Click to inspect</div>
      </div>
      <button class="toast-close" title="Dismiss" aria-label="Dismiss notification">✕</button>
    `;

    const dismiss = () => {
      if (!toast.parentNode) return;
      toast.classList.add('closing');
      setTimeout(() => { if (toast.parentNode) toast.parentNode.removeChild(toast); }, 220);
    };

    toast.querySelector('.toast-close').addEventListener('click', (e) => {
      e.stopPropagation();
      dismiss();
    });
    toast.addEventListener('click', () => {
      dismiss();
      openModal();
    });

    // Keep on-screen stack concise (max 2 concurrent toasts)
    while (elToastStack.children.length >= 2) {
      elToastStack.removeChild(elToastStack.firstChild);
    }
    elToastStack.appendChild(toast);

    const ttl = TOAST_AUTO_HIDE_MS[sev] || 8000;
    setTimeout(dismiss, ttl);
  }

  function clearPushTray() {
    try {
      const target = (swRegistration && swRegistration.active) || (navigator.serviceWorker && navigator.serviceWorker.controller);
      if (target) {
        target.postMessage({ type: 'RENOLOGY_CLEAR_PUSH_TRAY' });
      }
    } catch (_) {}
  }

  function renderUnreadBadge(unread) {
    if (!elAlertsUnreadBadge) return;
    if (unread > 0) {
      elAlertsUnreadBadge.textContent = unread > 99 ? '99+' : String(unread);
      elAlertsUnreadBadge.style.display = 'inline-flex';
      if (elAlertsBtn) elAlertsBtn.classList.add('has-unread');
    } else {
      elAlertsUnreadBadge.style.display = 'none';
      if (elAlertsBtn) elAlertsBtn.classList.remove('has-unread');
    }
  }

  function populateConfigForm(cfg) {
    if (!cfg) return;
    alertConfig = cfg;
    if (elCfgEnabled) elCfgEnabled.checked = !!cfg.enabled;
    if (elCfgWarnSoc) elCfgWarnSoc.value = cfg.low_battery_warn_pct ?? 30;
    if (elCfgCritSoc) elCfgCritSoc.value = cfg.low_battery_crit_pct ?? 20;
    if (elCfgWarnV) elCfgWarnV.value = cfg.low_battery_warn_v ?? 12.8;
    if (elCfgCritV) elCfgCritV.value = cfg.low_battery_crit_v ?? 12.4;
    if (elCfgFreezeWarn) elCfgFreezeWarn.value = cfg.freeze_warn_temp_c ?? 2;
    if (elCfgFreezeCrit) elCfgFreezeCrit.value = cfg.freeze_crit_temp_c ?? 0;
    if (elCfgLinkMin) elCfgLinkMin.value = Math.max(1, Math.round((cfg.link_stale_seconds ?? 180) / 60));
    if (elCfgCamMin) elCfgCamMin.value = Math.max(2, Math.round((cfg.camera_offline_seconds ?? 300) / 60));
    if (elCfgRecovery) elCfgRecovery.checked = !!cfg.notify_recovery;
    if (elCfgSunup) elCfgSunup.checked = cfg.sunup_enabled !== false;
    if (elCfgSundown) elCfgSundown.checked = cfg.sundown_enabled !== false;
    if (elCfgDailySummary) elCfgDailySummary.checked = cfg.daily_summary_enabled !== false;
    if (elCfgDailySummaryHour) elCfgDailySummaryHour.value = cfg.daily_summary_hour ?? 21;
  }

  async function saveAlertConfig() {
    if (!elCfgSaveBtn) return;
    elCfgSaveBtn.disabled = true;
    if (elCfgSaveStatus) elCfgSaveStatus.textContent = 'Saving…';
    try {
      const payload = {
        enabled: elCfgEnabled ? elCfgEnabled.checked : true,
        low_battery_warn_pct: Number(elCfgWarnSoc?.value || 30),
        low_battery_crit_pct: Number(elCfgCritSoc?.value || 20),
        low_battery_warn_v: Number(elCfgWarnV?.value || 12.8),
        low_battery_crit_v: Number(elCfgCritV?.value || 12.4),
        freeze_warn_temp_c: Number(elCfgFreezeWarn?.value || 2),
        freeze_crit_temp_c: Number(elCfgFreezeCrit?.value || 0),
        link_stale_seconds: Math.max(60, Number(elCfgLinkMin?.value || 3) * 60),
        camera_offline_seconds: Math.max(90, Number(elCfgCamMin?.value || 5) * 60),
        notify_recovery: elCfgRecovery ? elCfgRecovery.checked : true,
        sunup_enabled: elCfgSunup ? elCfgSunup.checked : true,
        sundown_enabled: elCfgSundown ? elCfgSundown.checked : true,
        daily_summary_enabled: elCfgDailySummary ? elCfgDailySummary.checked : true,
        daily_summary_hour: Number(elCfgDailySummaryHour?.value || 21)
      };
      const resp = await fetch('/api/notifications/config', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      populateConfigForm(data);
      await fetchNotifications({ silentToasts: true });
      if (elCfgSaveStatus) {
        elCfgSaveStatus.innerHTML = '<span class="notif-ok">✓ Thresholds &amp; schedule saved</span>';
      }
    } catch (err) {
      if (elCfgSaveStatus) {
        elCfgSaveStatus.innerHTML = `<span class="notif-err">Save failed: ${escapeHTML(err.message)}</span>`;
      }
    } finally {
      elCfgSaveBtn.disabled = false;
    }
  }

  function renderFeed() {
    if (!elFeed) return;
    const filtered = notifications.filter((n) => {
      if (activeFilter === 'all') return true;
      if (activeFilter === 'unread') return !n.acknowledged;
      if (activeFilter === 'critical') return n.severity === 'critical';
      return n.category === activeFilter;
    });

    if (!filtered.length) {
      elFeed.innerHTML = '<div class="notif-empty">No recent alerts matching this filter. Only the latest alert per topic from the last 24 hours is shown — older alerts clear automatically.</div>';
      return;
    }

    elFeed.innerHTML = filtered.map((n) => {
      const unreadCls = n.acknowledged ? '' : ' unread';
      const sev = escapeHTML(n.severity || 'info');
      const pushMeta = n.push_total > 0 ? `<span class="notif-push-pill">📱 Push ${n.push_sent}/${n.push_total}</span>` : '';
      const ackBtn = n.acknowledged
        ? '<span class="notif-ack-tag">Read</span>'
        : `<button class="notif-ack-btn" data-ack-id="${escapeHTML(n.id)}">Mark Read</button>`;
      return `
        <article class="notif-item severity-${sev}${unreadCls}" data-id="${escapeHTML(n.id)}">
          <div class="notif-item-head">
            <strong class="notif-item-title">${escapeHTML(n.title)}</strong>
            <span class="notif-sev-badge severity-${sev}">${sev.toUpperCase()}</span>
          </div>
          <p class="notif-item-body">${escapeHTML(n.body)}</p>
          <div class="notif-item-foot">
            <span class="notif-item-time" title="${escapeHTML(formatTorontoTime(n.timestamp))}">${escapeHTML(formatTorontoTime(n.timestamp))} (${escapeHTML(formatRelative(n.timestamp))})</span>
            <div class="notif-item-actions">
              ${pushMeta}
              ${ackBtn}
            </div>
          </div>
        </article>
      `;
    }).join('');

    elFeed.querySelectorAll('.notif-ack-btn').forEach((btn) => {
      btn.addEventListener('click', (e) => {
        e.stopPropagation();
        const id = btn.getAttribute('data-ack-id');
        if (id) acknowledgeOne(id);
      });
    });
  }

  async function acknowledgeOne(id) {
    try {
      const resp = await fetch('/api/notifications/ack', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id })
      });
      if (resp.ok) {
        const data = await resp.json();
        notifications = notifications.map((n) => (n.id === id ? Object.assign({}, n, { acknowledged: true }) : n));
        renderUnreadBadge(data.unread_count || 0);
        renderFeed();
      }
    } catch (_) {}
  }

  async function acknowledgeAll() {
    clearPushTray();
    try {
      const resp = await fetch('/api/notifications/ack', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ all: true })
      });
      if (resp.ok) {
        notifications = notifications.map((n) => Object.assign({}, n, { acknowledged: true }));
        renderUnreadBadge(0);
        renderFeed();
      }
    } catch (_) {}
  }

  async function fetchNotifications(opts) {
    if (isAsleep) return;
    const silent = opts && opts.silentToasts;
    try {
      const resp = await fetch('/api/notifications?limit=10');
      if (!resp.ok) return;
      const data = await resp.json();
      const incoming = data.notifications || [];
      storageBackend = data.storage_backend || storageBackend;
      if (data.config && !alertConfig) {
        populateConfigForm(data.config);
      }
      if (data.solar_schedule) {
        renderSolarSchedule(data.solar_schedule);
      }

      if (!initializedFeed) {
        incoming.forEach((n) => seenIDs.add(n.id));
        initializedFeed = true;
      } else if (!silent) {
        // Toast only the latest unread notification(s) arriving since initial load.
        const fresh = incoming.filter((n) => !seenIDs.has(n.id));
        fresh.forEach((n) => seenIDs.add(n.id));
        fresh.slice(0, 2).reverse().forEach((n) => {
          if (!n.acknowledged) showToast(n);
        });
      } else {
        incoming.forEach((n) => seenIDs.add(n.id));
      }

      notifications = incoming;
      renderUnreadBadge(data.unread_count || 0);
      if (elAlertsModal && elAlertsModal.style.display === 'flex') {
        renderFeed();
      }
    } catch (_) {}
  }

  function openModal() {
    if (!elAlertsModal) return;
    elAlertsModal.style.display = 'flex';
    clearPushTray();
    initPushSupport();
    fetchNotifications({ silentToasts: true }).then(() => {
      if (alertConfig) populateConfigForm(alertConfig);
      renderFeed();
    });
  }

  function closeModal() {
    if (!elAlertsModal) return;
    elAlertsModal.style.display = 'none';
    if (notifications.some((n) => !n.acknowledged)) {
      acknowledgeAll();
    }
  }

  function setAsleep(asleep) {
    isAsleep = !!asleep;
    if (isAsleep) {
      if (pollTimer) { clearInterval(pollTimer); pollTimer = null; }
    } else {
      if (!pollTimer) pollTimer = setInterval(() => fetchNotifications(), POLL_INTERVAL_MS);
      fetchNotifications();
    }
  }

  // Event wiring
  if (elAlertsBtn) elAlertsBtn.addEventListener('click', openModal);
  if (elAlertsCloseBtn) elAlertsCloseBtn.addEventListener('click', closeModal);
  if (elAlertsMarkAllBtn) elAlertsMarkAllBtn.addEventListener('click', acknowledgeAll);
  if (elTogglePushBtn) elTogglePushBtn.addEventListener('click', togglePushSubscription);
  if (elTestPushBtn) elTestPushBtn.addEventListener('click', sendTestAlert);
  if (elSendDailySummaryBtn) elSendDailySummaryBtn.addEventListener('click', sendDailySummaryNow);
  if (elCfgSaveBtn) elCfgSaveBtn.addEventListener('click', saveAlertConfig);

  if (elAlertsModal) {
    elAlertsModal.addEventListener('click', (e) => {
      if (e.target === elAlertsModal) closeModal();
    });
  }

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && elAlertsModal && elAlertsModal.style.display === 'flex') {
      closeModal();
    }
  });

  elFilterBtns.forEach((btn) => {
    btn.addEventListener('click', () => {
      elFilterBtns.forEach((b) => b.classList.remove('active'));
      btn.classList.add('active');
      activeFilter = btn.getAttribute('data-filter') || 'all';
      renderFeed();
    });
  });

  // Receive instant push & click messages forwarded by /sw.js
  if ('serviceWorker' in navigator) {
    navigator.serviceWorker.addEventListener('message', (event) => {
      const msg = event.data;
      if (!msg || typeof msg !== 'object') return;
      if (msg.type === 'RENOLOGY_PUSH' && msg.payload) {
        const p = msg.payload;
        if (p.id && !seenIDs.has(p.id)) {
          seenIDs.add(p.id);
          showToast(p);
        }
        fetchNotifications({ silentToasts: true });
      } else if (msg.type === 'RENOLOGY_OPEN_ALERTS') {
        openModal();
      }
    });
  }

  document.addEventListener('visibilitychange', () => {
    if (!document.hidden && !isAsleep) {
      fetchNotifications();
    }
  });

  // Initial boot
  initPushSupport();
  fetchNotifications({ silentToasts: true });
  pollTimer = setInterval(() => {
    if (!document.hidden && !isAsleep) {
      fetchNotifications();
    }
  }, POLL_INTERVAL_MS);

  // Auto-open Alerts modal when launched from a Chrome phone push notification (?alerts=1)
  try {
    const params = new URLSearchParams(window.location.search);
    if (params.get('alerts') === '1') {
      openModal();
      params.delete('alerts');
      const cleanURL = window.location.pathname + (params.toString() ? '?' + params.toString() : '') + window.location.hash;
      window.history.replaceState({}, '', cleanURL);
    }
  } catch (_) {}

  return {
    openModal,
    closeModal,
    setAsleep,
    refresh: () => fetchNotifications()
  };
})();
