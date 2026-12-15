(() => {
  const state = {
    activeTab: 'overview',
    selectedChatJID: null,
    selectedLogID: null,
    chatsCache: [],
    eventSource: null,
    authRequired: false,
  };

  function esc(str) {
    if (str === null || str === undefined) return '';
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function fmtTime(iso) {
    if (!iso) return '—';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return String(iso);
    return d.toLocaleString();
  }

  function fmtDuration(sec) {
    if (!sec || sec < 0) return '0s';
    const h = Math.floor(sec / 3600);
    const m = Math.floor((sec % 3600) / 60);
    const s = sec % 60;
    return [h ? h + 'h' : '', m ? m + 'm' : '', s + 's'].filter(Boolean).join(' ');
  }

  let toastTimer = null;
  function showToast(msg, kind = 'ok') {
    const el = document.getElementById('toast');
    if (!el) return;
    el.textContent = msg;
    el.className = 'toast ' + kind;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add('hidden'), 3500);
  }

  async function api(path, opts = {}) {
    const method = (opts.method || 'GET').toUpperCase();
    const headers = Object.assign({}, opts.headers || {});
    if (method !== 'GET' && method !== 'HEAD') {
      headers['X-Blady-UI'] = '1';
      if (opts.body && !headers['Content-Type']) {
        headers['Content-Type'] = 'application/json';
      }
    }
    const res = await fetch(path, Object.assign({}, opts, { headers }));
    if (res.status === 401) {
      showAuthOverlay();
      throw new Error('Unauthorized');
    }
    if (!res.ok) {
      let msg = res.statusText;
      try {
        const body = await res.json();
        if (body.error) msg = body.error;
      } catch (_) {}
      throw new Error(msg);
    }
    return res.json();
  }

  function showAuthOverlay() {
    document.getElementById('auth-overlay').classList.remove('hidden');
  }

  function hideAuthOverlay() {
    document.getElementById('auth-overlay').classList.add('hidden');
  }

  function switchTab(tab) {
    state.activeTab = tab;
    document.querySelectorAll('.nav-item').forEach(el => {
      el.classList.toggle('active', el.dataset.tab === tab);
    });
    document.querySelectorAll('.tab-panel').forEach(el => {
      el.classList.toggle('active', el.id === 'tab-' + tab);
    });
    loadCurrentTab();
  }

  async function loadCurrentTab() {
    try {
      switch (state.activeTab) {
        case 'overview': await loadOverview(); break;
        case 'chats': await loadChats(); break;
        case 'contacts': await loadContacts(); break;
        case 'tasks': await loadTasksAndBehaviors(); break;
        case 'safety': await loadSafety(); break;
        case 'prompts': await loadPromptsTab(); break;
        case 'media': await loadMedia(); break;
        case 'logs': await loadLLMLogs(); break;
        case 'config': await loadConfig(); break;
      }
    } catch (err) {
      if (err.message !== 'Unauthorized') {
        console.error('Load error:', err);
      }
    }
  }

  async function loadOverview() {
    const [status, activity] = await Promise.all([
      api('/api/status'),
      api('/api/activity?limit=50'),
    ]);

    const wa = status.whatsapp || {};
    const pillWA = document.getElementById('pill-wa');
    if (wa.connected && wa.logged_in) {
      pillWA.textContent = 'WA: Connected';
      pillWA.className = 'pill ok';
    } else if (wa.qr_available || wa.auth_state === 'qr_required') {
      pillWA.textContent = 'WA: Scan QR';
      pillWA.className = 'pill warn';
    } else if (['logged_out', 'auth_error', 'client_outdated', 'temp_banned', 'stream_replaced'].includes(wa.auth_state)) {
      pillWA.textContent = 'WA: ' + wa.auth_state;
      pillWA.className = 'pill err';
    } else if (wa.available) {
      pillWA.textContent = 'WA: Offline';
      pillWA.className = 'pill warn';
    } else {
      pillWA.textContent = 'WA: N/A';
      pillWA.className = 'pill muted';
    }

    const llm = status.llm || {};
    document.getElementById('sidebar-llm').textContent =
      `Brain: ${llm.provider || 'None'}${llm.model ? ' / ' + llm.model : ''}${llm.auth_dead ? ' [DEAD TOKEN]' : ''}`;

    const alerts = [];
    if (wa.qr_available) {
      alerts.push(`
        <div class="alert-banner warn qr-box">
          <img src="/api/whatsapp/qr.png?t=${Date.now()}" alt="WhatsApp QR Login">
          <div>
            <div class="strong">WhatsApp Login Required</div>
            <div class="small muted mt-sm">Scan this QR code in WhatsApp → Linked Devices → Link a Device.</div>
            ${wa.qr_expires_at ? `<div class="mono small muted mt-sm">Expires: ${esc(fmtTime(wa.qr_expires_at))}</div>` : ''}
          </div>
        </div>
      `);
    } else if (['logged_out', 'auth_error', 'client_outdated', 'temp_banned', 'stream_replaced'].includes(wa.auth_state)) {
      alerts.push(`
        <div class="alert-banner err">
          <div class="strong">WhatsApp Session Issue (${esc(wa.auth_state)})</div>
          <div class="small mt-sm">${esc(wa.last_error || 'WhatsApp authentication failed.')}</div>
        </div>
      `);
    }
    if (llm.auth_dead) {
      alerts.push(`
        <div class="alert-banner err">
          <div class="strong">Dead LLM API Token (${esc(llm.provider || 'LLM')})</div>
          <div class="small mt-sm">${esc(llm.last_error || 'Authentication failed (HTTP 401/403). Update your key via "Batata help" or config/batata.json.')}</div>
        </div>
      `);
    }
    const alertsEl = document.getElementById('overview-alerts');
    if (alertsEl) alertsEl.innerHTML = alerts.join('');

    const rt = status.runtime || {};
    document.getElementById('overview-uptime').textContent =
      `Uptime ${fmtDuration(rt.uptime_seconds)} · ${rt.go_version || ''} · ${rt.num_goroutine || 0} goroutines`;

    const c = status.counts || {};
    const h = status.history || {};
    const cards = [
      { label: 'WhatsApp', value: wa.connected ? 'Online' : 'Offline', sub: wa.self_jid || wa.browser_signature || 'Not logged in' },
      { label: 'LLM Brain', value: llm.provider || 'None', sub: `${llm.model || '—'} · logs ${llm.logging_enabled ? 'ON' : 'OFF'}` },
      { label: 'Batata State', value: status.batata?.state_name || 'idle', sub: status.batata?.config_exists ? 'Config loaded' : 'Setup pending' },
      { label: 'Worker Pool', value: `${rt.workers?.active || 0} / ${rt.workers?.capacity || 0}`, sub: `Active workflows: ${status.workflows?.count || 0}` },
      { label: 'Tasks', value: c.tasks_total || 0, sub: Object.entries(c.tasks_by_status || {}).map(([k, v]) => `${k}: ${v}`).join(' · ') || 'None' },
      { label: 'Active Behaviors', value: c.active_behaviors || 0, sub: `Withheld: ${c.withheld_actions || 0} · Buttons: ${c.button_contexts || 0}` },
      { label: 'History Messages', value: h.total_messages || 0, sub: `${h.total_chats || 0} chats · ${h.total_media || 0} media` },
    ];
    document.getElementById('overview-cards').innerHTML = cards.map(card => `
      <div class="stat-card">
        <div class="stat-label">${esc(card.label)}</div>
        <div class="stat-value">${esc(card.value)}</div>
        <div class="stat-sub">${esc(card.sub)}</div>
      </div>
    `).join('');

    const g = status.guard || {};
    const globalPct = g.global_limit ? Math.min(100, Math.round((g.global_used_in_window / g.global_limit) * 100)) : 0;
    const workflows = status.workflows?.conversations || [];
    document.getElementById('overview-guard').innerHTML = `
      <div class="small muted">Global Outbound Window (${g.global_used_in_window || 0} / ${g.global_limit || 0} per ${g.global_window_seconds || 0}s)</div>
      <div class="meter"><div class="meter-fill" style="width:${globalPct}%"></div></div>
      <div class="small muted mb-sm">Per-chat limit: ${g.per_chat_limit || 0}/${g.per_chat_window_seconds || 0}s · Max msg: ${g.max_message_length || 0}B · Redacted secrets: ${g.configured_secrets_count || 0}</div>
      <h3>Active Workflows (${workflows.length})</h3>
      ${workflows.length ? workflows.map(w => `<div class="mono small">${esc(w)}</div>`).join('') : '<div class="muted small">No active workflows</div>'}
    `;

    renderActivityList(activity.events || []);
  }

  function renderActivityList(events) {
    const el = document.getElementById('activity-feed');
    if (!events.length) {
      el.innerHTML = '<div class="muted small">No activity recorded yet.</div>';
      return;
    }
    el.innerHTML = events.map(e => `
      <div class="activity-row">
        <span class="pill info">${esc(e.type)}</span>
        <span class="muted mono small">${esc(fmtTime(e.timestamp))}</span>
        ${e.chat_jid ? `<span class="mono small muted">${esc(e.chat_jid)}</span>` : ''}
        <div>${esc(e.summary)}</div>
      </div>
    `).join('');
  }

  function prependActivity(evt) {
    const el = document.getElementById('activity-feed');
    if (!el) return;
    if (el.querySelector('.muted') && !el.querySelector('.activity-row')) {
      el.innerHTML = '';
    }
    const row = document.createElement('div');
    row.className = 'activity-row';
    row.innerHTML = `
      <span class="pill info">${esc(evt.type)}</span>
      <span class="muted mono small">${esc(fmtTime(evt.timestamp))}</span>
      ${evt.chat_jid ? `<span class="mono small muted">${esc(evt.chat_jid)}</span>` : ''}
      <div>${esc(evt.summary)}</div>
    `;
    el.prepend(row);
    while (el.children.length > 80) el.lastChild.remove();
  }

  async function loadChats() {
    const q = document.getElementById('chat-search').value.trim();
    const data = await api('/api/chats?limit=200&q=' + encodeURIComponent(q));
    state.chatsCache = data.chats || [];
    const listEl = document.getElementById('chat-list');
    if (!state.chatsCache.length) {
      listEl.innerHTML = '<div class="muted small">No chats found in history.db.</div>';
      return;
    }
    listEl.innerHTML = state.chatsCache.map(c => `
      <div class="chat-item ${state.selectedChatJID === c.chat_jid ? 'active' : ''}" data-jid="${esc(c.chat_jid)}">
        <div class="strong">${esc(c.display_name || c.chat_jid)}</div>
        ${c.display_name ? `<div class="mono small muted">${esc(c.chat_jid)}</div>` : ''}
        <div class="small muted">${esc((c.last_content || '').slice(0, 80))}</div>
        <div class="badges-row">
          <span class="pill">${c.message_count} msgs</span>
          ${c.media_count ? `<span class="pill">${c.media_count} media</span>` : ''}
          ${c.has_active_task ? `<span class="pill warn">Task #${c.active_task_id}</span>` : ''}
          ${(c.active_behaviors || []).map(b => `<span class="pill info">${esc(b)}</span>`).join('')}
          ${c.has_button_context ? `<span class="pill ok">Buttons</span>` : ''}
        </div>
      </div>
    `).join('');

    listEl.querySelectorAll('.chat-item').forEach(el => {
      el.addEventListener('click', () => selectChat(el.dataset.jid));
    });

    if (state.selectedChatJID) {
      await selectChat(state.selectedChatJID);
    }
  }

  async function selectChat(jid) {
    state.selectedChatJID = jid;
    document.querySelectorAll('.chat-item').forEach(el => {
      el.classList.toggle('active', el.dataset.jid === jid);
    });
    const data = await api(`/api/chats/${encodeURIComponent(jid)}/messages?limit=100`);
    const chatInfo = state.chatsCache.find(c => c.chat_jid === jid);
    document.getElementById('chat-title').textContent = chatInfo?.display_name || jid;
    document.getElementById('chat-jid-sub').textContent = jid;

    const previewBtn = document.getElementById('btn-chat-preview');
    previewBtn.classList.remove('hidden');
    previewBtn.onclick = () => {
      document.getElementById('preview-chat').value = jid;
      switchTab('prompts');
      renderPromptPreview();
    };

    const badges = [];
    if (data.active_task) badges.push(`<span class="pill warn">Task #${data.active_task.id}: ${esc(data.active_task.status)}</span>`);
    (data.active_behaviors || []).forEach(b => badges.push(`<span class="pill info">Behavior: ${esc(b.name)}</span>`));
    document.getElementById('chat-meta-badges').innerHTML = badges.join('');

    const btnBox = document.getElementById('chat-buttons-box');
    if (data.buttons) {
      btnBox.classList.remove('hidden');
      btnBox.innerHTML = `<strong>Active ${esc(data.buttons.kind)} options:</strong> ${esc(data.buttons.prompt_text)}<br>` +
        (data.buttons.options || []).map(o => `<code>${esc(o.id)}</code>: ${esc(o.display_text)}`).join(' · ');
    } else {
      btnBox.classList.add('hidden');
    }

    const rawMode = document.getElementById('toggle-llm-ctx').checked;
    const msgEl = document.getElementById('chat-messages');
    if (rawMode) {
      const ctx = data.llm_context || [];
      msgEl.innerHTML = `<pre class="code-block tall">${esc(ctx.join('\n') || '(No recent context)')}</pre>`;
    } else {
      const msgs = data.messages || [];
      msgEl.innerHTML = msgs.length ? msgs.map(m => `
        <div class="msg-bubble ${m.is_from_me ? 'me' : ''}">
          <div class="msg-meta">${esc(m.is_from_me ? 'Me' : m.sender_jid)} · ${esc(fmtTime(m.timestamp))}</div>
          <div>${esc(m.content)}</div>
        </div>
      `).join('') : '<div class="muted small">No messages.</div>';
      msgEl.scrollTop = msgEl.scrollHeight;
    }
  }

  async function loadContacts() {
    const q = document.getElementById('contact-search').value.trim();
    const type = document.getElementById('contact-type').value;
    const data = await api(`/api/contacts?q=${encodeURIComponent(q)}&type=${encodeURIComponent(type)}`);
    document.getElementById('contacts-count').textContent = `Showing ${data.filtered} of ${data.total} contacts/groups`;
    const tbody = document.getElementById('contacts-tbody');
    const list = data.contacts || [];
    tbody.innerHTML = list.length ? list.map(c => {
      const name = c.name || c.set_name || c.pub_name || c.business || '—';
      const details = [c.pub_name && c.pub_name !== name ? `Push: ${c.pub_name}` : '', c.business ? `Biz: ${c.business}` : '', c.topic ? `Topic: ${c.topic}` : ''].filter(Boolean).join(' · ');
      return `
        <tr>
          <td><span class="pill ${c.type === 'group' ? 'info' : ''}">${esc(c.type || 'contact')}</span></td>
          <td>${esc(name)}</td>
          <td class="mono small">${esc(c.num)}</td>
          <td class="small muted">${esc(details || '—')}</td>
          <td><button class="btn small" data-open-chat="${esc(c.num)}">History</button></td>
        </tr>
      `;
    }).join('') : '<tr><td colspan="5" class="muted">No contacts available (connect WhatsApp or adjust filter).</td></tr>';

    tbody.querySelectorAll('[data-open-chat]').forEach(btn => {
      btn.addEventListener('click', () => {
        state.selectedChatJID = btn.dataset.openChat;
        switchTab('chats');
      });
    });
  }

  async function loadTasksAndBehaviors() {
    const includeDeleted = document.getElementById('toggle-deleted-tasks').checked ? '1' : '0';
    const [tasksData, behavData] = await Promise.all([
      api(`/api/tasks?include_deleted=${includeDeleted}`),
      api('/api/behaviors'),
    ]);

    const allTasks = tasksData.tasks || [];
    const deleted = tasksData.deleted_tasks || [];
    const renderTask = (t, isDel) => {
      const actions = [];
      if (!isDel) {
        if (t.status === 'unconfirmed') actions.push(`<button class="btn small primary" data-task-act="confirm" data-task-id="${t.id}">Confirm</button>`);
        if (t.status === 'running' || t.status === 'pending') actions.push(`<button class="btn small" data-task-act="pause" data-task-id="${t.id}">Pause</button>`);
        if (t.status === 'paused') actions.push(`<button class="btn small primary" data-task-act="resume" data-task-id="${t.id}">Resume</button>`);
        actions.push(`<button class="btn small danger" data-task-act="delete" data-task-id="${t.id}">Delete</button>`);
      }
      return `
      <div class="item-box">
        <div class="card-header">
          <div><span class="mono strong">#${t.id}</span> <span class="pill ${isDel ? 'err' : t.status === 'running' ? 'ok' : 'warn'}">${esc(isDel ? 'deleted' : t.status)}</span></div>
          <div class="toolbar-inline">
            <span class="mono small muted">${esc(t.contact)}</span>
            ${actions.join('')}
          </div>
        </div>
        <div class="strong">${esc(t.objective)}</div>
        <div class="small muted mt-sm">Orders: ${esc(t.original_orders)}</div>
        ${t.schedule_datetime ? `<div class="small muted mono">Scheduled: ${esc(t.schedule_datetime)}</div>` : ''}
      </div>
    `;
    };
    const tasksContainer = document.getElementById('tasks-container');
    tasksContainer.innerHTML =
      (allTasks.length ? allTasks.map(t => renderTask(t, false)).join('') : '<div class="muted small">No tasks.</div>') +
      (deleted.length ? `<h3 class="mt-md">Deleted Archive (${deleted.length})</h3>` + deleted.map(t => renderTask(t, true)).join('') : '');

    tasksContainer.querySelectorAll('[data-task-act]').forEach(btn => {
      btn.addEventListener('click', async () => {
        const id = btn.dataset.taskId;
        const act = btn.dataset.taskAct;
        if (act === 'delete' && !confirm(`Delete task #${id}?`)) return;
        try {
          if (act === 'delete') {
            await api(`/api/tasks/${id}`, { method: 'DELETE' });
          } else {
            await api(`/api/tasks/${id}/${act}`, { method: 'POST' });
          }
          showToast(`Task #${id}: ${act} succeeded`);
          await loadTasksAndBehaviors();
        } catch (err) {
          showToast(err.message, 'err');
        }
      });
    });

    const activeB = behavData.active || [];
    const activeEl = document.getElementById('behaviors-active');
    activeEl.innerHTML = activeB.length ? activeB.map(b => `
      <div class="item-box">
        <div class="card-header">
          <span class="pill info">${esc(b.name)}</span>
          <div class="toolbar-inline">
            <span class="mono small muted">${esc(b.contact)}</span>
            <button class="btn small danger" data-beh-disable="${b.id}">Disable</button>
          </div>
        </div>
        <div class="small">${esc(b.comments || '—')}</div>
      </div>
    `).join('') : '<div class="muted small">No active behaviors.</div>';

    activeEl.querySelectorAll('[data-beh-disable]').forEach(btn => {
      btn.addEventListener('click', async () => {
        try {
          await api(`/api/behaviors/${btn.dataset.behDisable}`, { method: 'DELETE' });
          showToast('Behavior disabled');
          await loadTasksAndBehaviors();
        } catch (err) {
          showToast(err.message, 'err');
        }
      });
    });

    const templates = behavData.templates || [];
    const tplSelect = document.getElementById('beh-enable-name');
    if (tplSelect) {
      tplSelect.innerHTML = templates.map(t => `<option value="${esc(t.name)}">${esc(t.name)}</option>`).join('');
    }
    const tplContainer = document.getElementById('behaviors-templates');
    tplContainer.innerHTML = templates.length ? templates.map(t => `
      <details class="item-box">
        <summary>${esc(t.name)}.txt <button type="button" class="btn small" data-tpl-edit="${esc(t.name)}" style="margin-left:8px">Edit</button></summary>
        <pre class="code-block mt-sm">${esc(t.content)}</pre>
      </details>
    `).join('') : '<div class="muted small">No behavior templates found.</div>';

    tplContainer.querySelectorAll('[data-tpl-edit]').forEach(btn => {
      btn.addEventListener('click', (e) => {
        e.preventDefault();
        const tpl = templates.find(x => x.name === btn.dataset.tplEdit);
        if (!tpl) return;
        document.getElementById('tpl-edit-name').value = tpl.name;
        document.getElementById('tpl-edit-content').value = tpl.content;
        document.getElementById('behavior-template-form').classList.remove('hidden');
      });
    });
  }

  async function loadSafety() {
    const [safetyData, cfgData] = await Promise.all([
      api('/api/safety'),
      api('/api/config'),
    ]);

    const withheld = safetyData.withheld || [];
    document.getElementById('safety-withheld').innerHTML = withheld.length ? withheld.map(w => `
      <div class="item-box">
        <div class="card-header">
          <span class="pill err">#${w.id} ${esc(w.action_type)}</span>
          <span class="mono small muted">${esc(fmtTime(w.created_at))}</span>
        </div>
        <div class="mono small muted">${esc(w.target_chat_id || '—')}</div>
        <div class="small mt-sm">${esc(w.summary)}</div>
      </div>
    `).join('') : '<div class="muted small">No actions currently withheld.</div>';

    const g = safetyData.guard || {};
    const perChatEntries = Object.entries(g.per_chat_used_in_window || {});
    document.getElementById('safety-guard').innerHTML = `
      <table class="kv-table">
        <tr><td>Global window</td><td class="mono">${g.global_used_in_window || 0} / ${g.global_limit || 0} (${g.global_window_seconds || 0}s)</td></tr>
        <tr><td>Per-chat limit</td><td class="mono">${g.per_chat_limit || 0} / ${g.per_chat_window_seconds || 0}s</td></tr>
        <tr><td>Max message length</td><td class="mono">${g.max_message_length || 0} bytes</td></tr>
        <tr><td>Redacted secrets</td><td class="mono">${g.configured_secrets_count || 0}</td></tr>
      </table>
      ${perChatEntries.length ? `<h3 class="mt-sm">Per-Chat Window Usage</h3>` + perChatEntries.map(([k, v]) => `<div class="mono small">${esc(k)}: ${v}/${g.per_chat_limit}</div>`).join('') : ''}
    `;

    const renderModeCell = (m) => {
      if (!m || !m.allowed) return '<span class="pill muted">Denied</span>';
      return m.requires_watcher ? '<span class="pill warn">Allowed + Watcher</span>' : '<span class="pill ok">Allowed</span>';
    };
    const actions = cfgData.actions || [];
    document.getElementById('policy-tbody').innerHTML = actions.map(a => `
      <tr>
        <td class="mono strong">${esc(a.name)}</td>
        <td><span class="pill ${a.is_custom ? 'info' : ''}">${a.is_custom ? 'custom' : 'builtin'}</span></td>
        <td>${renderModeCell(a.modes?.command)}</td>
        <td>${renderModeCell(a.modes?.task)}</td>
        <td>${renderModeCell(a.modes?.behavior)}</td>
        <td class="small muted">${esc(a.description || '')}</td>
      </tr>
    `).join('');

    const rules = safetyData.watcher?.rules || [];
    document.getElementById('watcher-rules').innerHTML = rules.map(r => `
      <details class="item-box" open>
        <summary>${esc(r.name)}</summary>
        <pre class="code-block mt-sm">${esc(r.content)}</pre>
      </details>
    `).join('') || '<div class="muted small">No watcher rules found.</div>';
  }

  async function loadPromptsTab() {
    const [mem, files] = await Promise.all([
      api('/api/memories'),
      api('/api/prompts'),
    ]);
    document.getElementById('memories-meta').textContent =
      mem.exists ? `${mem.bytes}B · ${mem.lines} lines · ${fmtTime(mem.modified_at)}` : 'Not created yet';
    document.getElementById('memories-content').textContent = mem.content || '(empty)';

    const list = files.files || [];
    document.getElementById('prompt-files').innerHTML = list.map(f => `
      <details class="item-box">
        <summary><span class="pill">${esc(f.group)}</span> <span class="mono small">${esc(f.path)}</span></summary>
        <pre class="code-block mt-sm">${esc(f.content)}</pre>
      </details>
    `).join('') || '<div class="muted small">No template files found.</div>';

    if (!document.getElementById('preview-system').textContent) {
      await renderPromptPreview();
    }
  }

  async function renderPromptPreview() {
    const mode = document.getElementById('preview-mode').value;
    const chat = document.getElementById('preview-chat').value.trim();
    const taskId = document.getElementById('preview-task-id').value.trim();
    const msg = document.getElementById('preview-message').value;
    const qs = new URLSearchParams({ mode, chat_jid: chat, task_id: taskId, message: msg });
    const data = await api('/api/prompts/preview?' + qs.toString());
    document.getElementById('preview-stats').textContent =
      `System: ${data.system_chars} chars · User: ${data.user_chars} chars · ~${data.estimated_tokens} tokens · Context msgs: ${data.context_messages_count}`;
    document.getElementById('preview-system').textContent = data.system_prompt || '';
    document.getElementById('preview-user').textContent = data.user_prompt || '';
  }

  async function loadMedia() {
    const type = document.getElementById('media-type-filter').value;
    const chat = document.getElementById('media-chat-filter').value.trim();
    const data = await api(`/api/media?type=${encodeURIComponent(type)}&chat_jid=${encodeURIComponent(chat)}&limit=100`);
    const items = data.media || [];
    const grid = document.getElementById('media-grid');
    grid.innerHTML = items.length ? items.map(m => `
      <div class="card media-card">
        ${m.file_exists && m.media_type === 'image' ? `<img src="${esc(m.file_url)}" alt="media #${m.id}" loading="lazy">` : ''}
        ${m.file_exists && m.media_type === 'audio' ? `<audio controls preload="none" src="${esc(m.file_url)}"></audio>` : ''}
        <div class="card-header">
          <span class="pill info">#${m.id} ${esc(m.media_type)}</span>
          <span class="mono small muted">${m.file_exists ? m.file_size + 'B' : 'missing'}</span>
        </div>
        <div class="mono small muted">${esc(m.chat_jid)}</div>
        <div class="small muted">${esc(fmtTime(m.timestamp))}</div>
        ${m.transcript_exists ? `<div class="callout mt-sm"><strong>Transcript:</strong> ${esc(m.transcript_preview)}</div>` : ''}
        ${m.file_exists ? `<div class="mt-sm"><a class="btn small" href="${esc(m.file_url)}" target="_blank" rel="noopener">Open File</a></div>` : ''}
      </div>
    `).join('') : '<div class="muted small">No media items found.</div>';
  }

  async function loadLLMLogs() {
    const tag = document.getElementById('logs-tag-filter').value;
    const data = await api(`/api/logs/llm?limit=100&tag=${encodeURIComponent(tag)}`);
    const logs = data.logs || [];
    const listEl = document.getElementById('logs-list');
    listEl.innerHTML = logs.length ? logs.map(l => `
      <div class="log-item ${state.selectedLogID === l.id ? 'active' : ''}" data-log-id="${esc(l.id)}">
        <div class="mono small">${esc(l.timestamp || l.id)}</div>
        <div class="badges-row">
          <span class="pill info">${esc(l.engine || 'llm')}</span>
          ${l.tag ? `<span class="pill">${esc(l.tag)}</span>` : ''}
        </div>
      </div>
    `).join('') : '<div class="muted small">No LLM logs found.</div>';

    listEl.querySelectorAll('.log-item').forEach(el => {
      el.addEventListener('click', () => selectLLMLog(el.dataset.logId));
    });
  }

  async function selectLLMLog(id) {
    state.selectedLogID = id;
    document.querySelectorAll('.log-item').forEach(el => {
      el.classList.toggle('active', el.dataset.logId === id);
    });
    const data = await api(`/api/logs/llm/${encodeURIComponent(id)}`);
    document.getElementById('log-detail-header').textContent = `${data.id} (${data.engine} / ${data.tag || 'default'})`;
    document.getElementById('log-prompt').textContent = data.prompt || '(no prompt file)';
    document.getElementById('log-response').textContent = data.response || '(no response file)';
  }

  function updateProviderVisibility() {
    const p = document.getElementById('cfg-brain-provider')?.value || 'none';
    const openaiGroup = document.getElementById('cfg-openai-group');
    const cerebrasGroup = document.getElementById('cfg-cerebras-group');
    if (openaiGroup) openaiGroup.classList.toggle('hidden', p !== 'openai');
    if (cerebrasGroup) cerebrasGroup.classList.toggle('hidden', p !== 'cerebras');
  }

  async function loadConfig() {
    const data = await api('/api/config');
    const b = data.batata || {};
    const env = data.environment || {};

    const langSelect = document.getElementById('cfg-language');
    langSelect.innerHTML = (data.supported_languages || []).map(l =>
      `<option value="${l.id}">${esc(l.label)}</option>`
    ).join('');
    langSelect.value = String(b.language || 2);

    document.getElementById('cfg-brain-provider').value = b.brain_provider || 'none';
    document.getElementById('cfg-openai-base-url').value = b.openai_base_url || 'http://127.0.0.1:8080/v1';
    document.getElementById('cfg-openai-model').value = b.openai_model || '';
    document.getElementById('cfg-openai-key').value = '';
    document.getElementById('cfg-clear-openai-key').checked = false;
    document.getElementById('cfg-openai-reasoning').value = b.openai_reasoning_effort || '';
    document.getElementById('cfg-openai-temp').value = (b.openai_temperature !== null && b.openai_temperature !== undefined) ? b.openai_temperature : '';
    document.getElementById('cfg-openai-max-tokens').value = b.openai_max_tokens || 0;

    document.getElementById('cfg-cerebras-model').value = b.cerebras_model || '';
    document.getElementById('cfg-cerebras-key').value = '';
    document.getElementById('cfg-clear-cerebras-key').checked = false;
    document.getElementById('cfg-timeout').value = b.timeout_seconds || 180;
    document.getElementById('cfg-log-llm').checked = !!env.blady_log_llm;
    document.getElementById('cfg-transcription-server').value = b.transcription_server || '';
    document.getElementById('cfg-transcription-model').value = b.transcription_model || '';
    document.getElementById('cfg-transcription-key').value = '';
    document.getElementById('cfg-clear-transcription-key').checked = false;

    const oBadge = document.getElementById('cfg-openai-badge');
    oBadge.textContent = b.openai_api_key_configured ? 'key configured' : 'no key';
    oBadge.className = 'pill ' + (b.openai_api_key_configured ? 'ok' : 'muted');

    const presetsEl = document.getElementById('openai-preset-buttons');
    const presets = data.openai_presets || [];
    presetsEl.innerHTML = presets.map(p =>
      `<button type="button" class="btn small" data-preset-id="${esc(p.id)}">${esc(p.label)}</button>`
    ).join('');
    presetsEl.querySelectorAll('[data-preset-id]').forEach(btn => {
      btn.addEventListener('click', () => {
        const p = presets.find(x => x.id === btn.dataset.presetId);
        if (!p) return;
        document.getElementById('cfg-brain-provider').value = 'openai';
        document.getElementById('cfg-openai-base-url').value = p.base_url;
        if (p.model) document.getElementById('cfg-openai-model').value = p.model;
        document.getElementById('cfg-openai-reasoning').value = p.reasoning_effort || '';
        updateProviderVisibility();
        showToast(`Preset applied: ${p.label}`);
      });
    });

    updateProviderVisibility();

    const cBadge = document.getElementById('cfg-cerebras-badge');
    cBadge.textContent = b.cerebras_key_configured ? `key: ${b.cerebras_key_source}` : 'no key';
    cBadge.className = 'pill ' + (b.cerebras_key_configured ? 'ok' : 'warn');

    const tBadge = document.getElementById('cfg-transcription-badge');
    tBadge.textContent = b.transcription_key_configured ? 'key configured' : 'no key';
    tBadge.className = 'pill ' + (b.transcription_key_configured ? 'ok' : 'muted');

    const cList = document.getElementById('cerebras-models-list');
    if (cList && !cList.children.length) {
      cList.innerHTML = (data.cerebras_preset_models || []).map(m => `<option value="${esc(m)}">`).join('');
    }

    const renderKV = (obj) => `<table class="kv-table">` +
      Object.entries(obj || {}).map(([k, v]) => `<tr><td>${esc(k)}</td><td class="mono">${esc(typeof v === 'object' ? JSON.stringify(v) : v)}</td></tr>`).join('') +
      `</table>`;
    document.getElementById('config-env').innerHTML = renderKV(env);

    const custom = (data.actions || []).filter(a => a.is_custom);
    document.getElementById('config-custom-actions').innerHTML = custom.length ? custom.map(a => `
      <div class="item-box">
        <div class="strong mono">${esc(a.name)} <span class="pill info">${esc(a.custom?.method)}</span></div>
        <div class="mono small muted">${esc(a.custom?.url)}</div>
        <div class="small muted mt-sm">Modes: ${esc((a.custom?.allowed_modes || []).join(', '))} · Response to LLM: ${a.custom?.response_to_llm ? 'yes' : 'no'} · Allow private: ${a.custom?.allow_private_networks ? 'yes' : 'no'}</div>
      </div>
    `).join('') : '<div class="muted small">No custom HTTP actions configured.</div>';
  }

  function connectSSE() {
    if (state.eventSource) state.eventSource.close();
    const pill = document.getElementById('pill-sse');
    const es = new EventSource('/api/events');
    state.eventSource = es;

    es.addEventListener('connected', () => {
      pill.textContent = 'SSE: Live';
      pill.className = 'pill ok';
    });
    es.addEventListener('activity', (e) => {
      try {
        const evt = JSON.parse(e.data);
        prependActivity(evt);
        if (['whatsapp.qr', 'whatsapp.connected', 'whatsapp.logged_out', 'whatsapp.auth_error', 'whatsapp.paired', 'llm.auth_error', 'llm.reinit'].includes(evt.type)) {
          if (state.activeTab === 'overview') loadOverview();
        }
      } catch (_) {}
    });
    es.onerror = () => {
      pill.textContent = 'SSE: Reconnecting';
      pill.className = 'pill warn';
    };
  }

  async function init() {
    document.querySelectorAll('.nav-item').forEach(btn => {
      btn.addEventListener('click', () => switchTab(btn.dataset.tab));
    });
    document.getElementById('btn-refresh').addEventListener('click', loadCurrentTab);
    document.getElementById('chat-search').addEventListener('input', loadChats);
    document.getElementById('toggle-llm-ctx').addEventListener('change', () => {
      if (state.selectedChatJID) selectChat(state.selectedChatJID);
    });
    document.getElementById('contact-search').addEventListener('input', loadContacts);
    document.getElementById('contact-type').addEventListener('change', loadContacts);
    document.getElementById('toggle-deleted-tasks').addEventListener('change', loadTasksAndBehaviors);
    document.getElementById('btn-render-prompt').addEventListener('click', renderPromptPreview);
    document.getElementById('media-type-filter').addEventListener('change', loadMedia);
    document.getElementById('media-chat-filter').addEventListener('input', loadMedia);
    document.getElementById('logs-tag-filter').addEventListener('change', loadLLMLogs);

    // Config save & live LLM test
    document.getElementById('cfg-brain-provider').addEventListener('change', updateProviderVisibility);

    document.getElementById('config-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      try {
        const tempRaw = document.getElementById('cfg-openai-temp').value.trim();
        const payload = {
          brain_provider: document.getElementById('cfg-brain-provider').value,
          language: parseInt(document.getElementById('cfg-language').value, 10),
          openai_base_url: document.getElementById('cfg-openai-base-url').value,
          openai_model: document.getElementById('cfg-openai-model').value,
          openai_api_key: document.getElementById('cfg-openai-key').value,
          clear_openai_api_key: document.getElementById('cfg-clear-openai-key').checked,
          openai_reasoning_effort: document.getElementById('cfg-openai-reasoning').value,
          openai_max_tokens: parseInt(document.getElementById('cfg-openai-max-tokens').value, 10) || 0,
          cerebras_model: document.getElementById('cfg-cerebras-model').value,
          cerebras_key: document.getElementById('cfg-cerebras-key').value,
          clear_cerebras_key: document.getElementById('cfg-clear-cerebras-key').checked,
          timeout_seconds: parseInt(document.getElementById('cfg-timeout').value, 10),
          blady_log_llm: document.getElementById('cfg-log-llm').checked,
          transcription_server: document.getElementById('cfg-transcription-server').value,
          transcription_model: document.getElementById('cfg-transcription-model').value,
          transcription_server_key: document.getElementById('cfg-transcription-key').value,
          clear_transcription_key: document.getElementById('cfg-clear-transcription-key').checked,
        };
        if (tempRaw === '') {
          payload.clear_openai_temperature = true;
        } else {
          payload.openai_temperature = parseFloat(tempRaw);
        }
        await api('/api/config', {
          method: 'PUT',
          body: JSON.stringify(payload),
        });
        showToast('Configuration saved and applied live');
        await loadConfig();
      } catch (err) {
        showToast(err.message, 'err');
      }
    });

    document.getElementById('btn-test-llm').addEventListener('click', async () => {
      const box = document.getElementById('llm-test-result');
      box.classList.remove('hidden');
      box.textContent = 'Testing connection...';
      try {
        const res = await api('/api/config/test-llm', {
          method: 'POST',
          body: JSON.stringify({
            brain_provider: document.getElementById('cfg-brain-provider').value,
            openai_base_url: document.getElementById('cfg-openai-base-url').value,
            openai_api_key: document.getElementById('cfg-openai-key').value,
            openai_model: document.getElementById('cfg-openai-model').value,
            cerebras_key: document.getElementById('cfg-cerebras-key').value,
            cerebras_model: document.getElementById('cfg-cerebras-model').value,
          }),
        });
        if (res.ok) {
          const models = res.models || [];
          box.innerHTML = `<span class="pill ok">OK</span> Connected to <strong>${esc(res.provider)}</strong> (${models.length} models found)`;
          if (res.provider === 'openai') {
            document.getElementById('openai-models-list').innerHTML = models.map(m => `<option value="${esc(m)}">`).join('');
            const modelInput = document.getElementById('cfg-openai-model');
            if (models.length === 1 && !modelInput.value.trim()) {
              modelInput.value = models[0];
            }
          } else if (res.provider === 'cerebras' && models.length) {
            document.getElementById('cerebras-models-list').innerHTML = models.map(m => `<option value="${esc(m)}">`).join('');
          }
        } else {
          box.innerHTML = `<span class="pill err">${res.auth_dead ? 'DEAD TOKEN' : 'ERROR'}</span> ${esc(res.error || 'Connection failed')}`;
        }
      } catch (err) {
        box.innerHTML = `<span class="pill err">ERROR</span> ${esc(err.message)}`;
      }
    });

    // Memories edit/save
    document.getElementById('btn-edit-memories').addEventListener('click', () => {
      document.getElementById('memories-textarea').value = document.getElementById('memories-content').textContent === '(empty)' ? '' : document.getElementById('memories-content').textContent;
      document.getElementById('memories-content').classList.add('hidden');
      document.getElementById('memories-editor').classList.remove('hidden');
    });
    document.getElementById('btn-cancel-memories').addEventListener('click', () => {
      document.getElementById('memories-editor').classList.add('hidden');
      document.getElementById('memories-content').classList.remove('hidden');
    });
    document.getElementById('btn-save-memories').addEventListener('click', async () => {
      try {
        await api('/api/memories', {
          method: 'PUT',
          body: JSON.stringify({ content: document.getElementById('memories-textarea').value }),
        });
        document.getElementById('memories-editor').classList.add('hidden');
        document.getElementById('memories-content').classList.remove('hidden');
        showToast('Memories saved');
        await loadPromptsTab();
      } catch (err) {
        showToast(err.message, 'err');
      }
    });

    // Tasks & Behaviors forms
    document.getElementById('btn-toggle-new-task').addEventListener('click', () => {
      document.getElementById('new-task-form').classList.toggle('hidden');
    });
    document.getElementById('btn-cancel-new-task').addEventListener('click', () => {
      document.getElementById('new-task-form').classList.add('hidden');
    });
    document.getElementById('new-task-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      try {
        await api('/api/tasks', {
          method: 'POST',
          body: JSON.stringify({
            contact: document.getElementById('task-new-contact').value,
            objective: document.getElementById('task-new-objective').value,
            original_orders: document.getElementById('task-new-orders').value,
            schedule_datetime: document.getElementById('task-new-schedule').value,
          }),
        });
        e.target.reset();
        e.target.classList.add('hidden');
        showToast('Task created');
        await loadTasksAndBehaviors();
      } catch (err) {
        showToast(err.message, 'err');
      }
    });

    document.getElementById('btn-toggle-enable-behavior').addEventListener('click', () => {
      document.getElementById('enable-behavior-form').classList.toggle('hidden');
    });
    document.getElementById('btn-cancel-enable-behavior').addEventListener('click', () => {
      document.getElementById('enable-behavior-form').classList.add('hidden');
    });
    document.getElementById('enable-behavior-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      try {
        await api('/api/behaviors', {
          method: 'POST',
          body: JSON.stringify({
            contact: document.getElementById('beh-enable-contact').value,
            name: document.getElementById('beh-enable-name').value,
            comments: document.getElementById('beh-enable-comments').value,
          }),
        });
        e.target.reset();
        e.target.classList.add('hidden');
        showToast('Behavior enabled');
        await loadTasksAndBehaviors();
      } catch (err) {
        showToast(err.message, 'err');
      }
    });

    document.getElementById('btn-toggle-new-template').addEventListener('click', () => {
      document.getElementById('tpl-edit-name').value = '';
      document.getElementById('tpl-edit-content').value = '';
      document.getElementById('behavior-template-form').classList.toggle('hidden');
    });
    document.getElementById('btn-cancel-template').addEventListener('click', () => {
      document.getElementById('behavior-template-form').classList.add('hidden');
    });
    document.getElementById('behavior-template-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      const name = document.getElementById('tpl-edit-name').value.trim();
      try {
        await api(`/api/behaviors/templates/${encodeURIComponent(name)}`, {
          method: 'PUT',
          body: JSON.stringify({ content: document.getElementById('tpl-edit-content').value }),
        });
        e.target.classList.add('hidden');
        showToast(`Template ${name}.txt saved`);
        await loadTasksAndBehaviors();
      } catch (err) {
        showToast(err.message, 'err');
      }
    });

    document.getElementById('auth-form').addEventListener('submit', async (e) => {
      e.preventDefault();
      const token = document.getElementById('auth-token-input').value;
      const errEl = document.getElementById('auth-error');
      errEl.classList.add('hidden');
      try {
        await fetch('/api/auth', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ token }),
        }).then(r => { if (!r.ok) throw new Error('Invalid token'); });
        hideAuthOverlay();
        document.getElementById('btn-logout').classList.remove('hidden');
        connectSSE();
        await loadCurrentTab();
      } catch (err) {
        errEl.textContent = err.message;
        errEl.classList.remove('hidden');
      }
    });

    document.getElementById('btn-logout').addEventListener('click', async () => {
      await fetch('/api/auth/logout', { method: 'POST' });
      if (state.eventSource) state.eventSource.close();
      showAuthOverlay();
    });

    const authStatus = await fetch('/api/auth/status').then(r => r.json());
    state.authRequired = !!authStatus.auth_required;
    if (state.authRequired && !authStatus.authenticated) {
      showAuthOverlay();
      return;
    }
    if (state.authRequired) {
      document.getElementById('btn-logout').classList.remove('hidden');
    }
    connectSSE();
    await loadCurrentTab();
  }

  init();
})();
