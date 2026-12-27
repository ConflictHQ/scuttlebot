(() => {
  'use strict';

  const basePrefix = (() => {
    const p = window.location.pathname;
    const idx = p.indexOf('/ui/');
    return idx > 0 ? p.slice(0, idx) : '';
  })();
  const apiURL = (path) => basePrefix + path;

  let token = localStorage.getItem('scuttlebot_token') || '';
  let activeRoom = '#general';
  let channels = [];
  let ws = null;
  let lastSeq = 0;

  const $ = (id) => document.getElementById(id);
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  function toast(msg) {
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(toast._t);
    toast._t = setTimeout(() => el.classList.add('hidden'), 3200);
  }

  async function api(method, path, body, extraHeaders = {}) {
    const headers = { 'Accept': 'application/json', ...extraHeaders };
    if (token) headers['Authorization'] = 'Bearer ' + token;
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const res = await fetch(apiURL(path), {
      method,
      headers,
      cache: 'no-store',
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    if (res.status === 401) {
      showLogin();
      throw new Error('Unauthorized');
    }
    const text = await res.text();
    let data = {};
    try { data = text ? JSON.parse(text) : {}; } catch { data = { raw: text }; }
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  function showLogin(prefillToken = '') {
    $('login-overlay').classList.remove('hidden');
    if (prefillToken) $('input-token').value = prefillToken;
  }
  function hideLogin() {
    $('login-overlay').classList.add('hidden');
    $('login-error').classList.add('hidden');
  }

  async function tryDevToken() {
    try {
      const res = await fetch(apiURL('/dev-token'), { cache: 'no-store' });
      if (!res.ok) return false;
      const d = await res.json();
      if (d.no_auth && d.token) {
        token = d.token;
        localStorage.setItem('scuttlebot_token', token);
        return true;
      }
      if (d.token) {
        showLogin(d.token);
      }
    } catch {}
    return false;
  }

  function connectStream() {
    if (ws) { try { ws.close(); } catch {} ws = null; }
    if (!token) return;
    // Note: browser WebSocket API cannot set custom Authorization headers directly,
    // so we poll /v1/sync?since= on a lightweight 4s interval as a universal browser fallback
    // while native mobile/CLI clients use /v1/stream with Authorization headers.
    clearInterval(connectStream._poll);
    connectStream._poll = setInterval(async () => {
      try {
        const res = await api('GET', `/v1/sync?since=${lastSeq}&limit=50`);
        if (res.events && res.events.length > 0) {
          lastSeq = res.next_cursor || lastSeq;
          refreshAll(false);
        }
      } catch {}
    }, 4000);
  }

  async function loadStatusAndInbox() {
    const [status, inbox] = await Promise.all([
      api('GET', '/v1/status'),
      api('GET', '/v1/inbox'),
    ]);
    $('health-dot').classList.add('ok');
    $('status-badge').textContent = `online · ${status.uptime || 'up'}`;
    $('kpi-agents').textContent = status.agents ?? 0;

    const gates = inbox.pending_gates || [];
    const questions = inbox.open_questions || [];
    const blockers = inbox.open_blockers || [];
    const tasks = inbox.active_tasks || [];
    const sessions = inbox.ahp_sessions || [];
    if (inbox.latest_seq && inbox.latest_seq > lastSeq) lastSeq = inbox.latest_seq;

    $('kpi-gates').textContent = gates.length;
    $('kpi-questions').textContent = questions.length;
    $('kpi-blockers').textContent = blockers.length;
    $('kpi-tasks').textContent = tasks.length;
    $('kpi-ahp').textContent = sessions.length;
    $('badge-inbox').textContent = gates.length + questions.length + blockers.length;

    $('inbox-questions').innerHTML = questions.length ? questions.map((q) => `
      <div class="card-item">
        <div class="card-top">
          <span class="card-title">${esc(q.nick)} · ${esc(q.channel)}</span>
          <span class="tag ${q.urgency === 'critical' ? 'blocked' : 'open'}">${esc(q.urgency)}</span>
        </div>
        <div class="card-meta">${esc(q.prompt)}</div>
        ${(q.options || []).length ? `<div class="row-gap">${q.options.map((opt) => `<button class="btn small primary" data-answer-q="${esc(q.id)}" data-answer-val="${esc(opt)}">${esc(opt)}</button>`).join('')}</div>` : ''}
        <div class="row-gap">
          <input class="input-sm flex1" type="text" placeholder="Custom reply…" data-q-input="${esc(q.id)}" />
          <button class="btn small success" data-answer-custom="${esc(q.id)}">Answer</button>
        </div>
      </div>
    `).join('') : '<div class="empty">No open agent questions.</div>';

    $('inbox-gates').innerHTML = gates.length ? gates.map((g) => `
      <div class="card-item">
        <div class="card-top">
          <span class="card-title">${esc(g.tool_name || 'Tool Approval')} · ${esc(g.channel || g.session_id)}</span>
          <span class="tag blocked">pending</span>
        </div>
        <div class="card-meta">${esc(g.summary || g.tool_call_id)}</div>
        <div class="row-gap">
          <button class="btn small success" data-gate-decide="${esc(g.id)}" data-approved="true">Approve</button>
          <button class="btn small danger" data-gate-decide="${esc(g.id)}" data-approved="false">Deny</button>
        </div>
      </div>
    `).join('') : '<div class="empty">No pending approval gates.</div>';

    $('inbox-blockers').innerHTML = blockers.length ? blockers.map((b) => `
      <div class="card-item">
        <div class="card-top">
          <span class="card-title">${esc(b.channel)} · ${esc(b.nick)}</span>
          <button class="btn small success" data-resolve-blocker="${esc(b.id)}" data-channel="${esc(b.channel)}">Resolve</button>
        </div>
        <div class="card-meta">${esc(b.summary)}</div>
      </div>
    `).join('') : '<div class="empty">No open blockers.</div>';

    $('inbox-tasks').innerHTML = tasks.length ? tasks.map((t) => `
      <div class="card-item">
        <div class="card-top">
          <span class="card-title">${esc(t.title)}</span>
          <span class="tag ${esc(t.status)}">${esc(t.status)}</span>
        </div>
        <div class="card-meta">${esc(t.channel)} · owner: ${esc(t.owner_nick || 'unassigned')} · id: ${esc(t.id)}</div>
      </div>
    `).join('') : '<div class="empty">No active tasks across rooms.</div>';
  }

  async function loadRooms() {
    const data = await api('GET', '/v1/channels');
    channels = (data.channels || []).map((c) => (typeof c === 'string' ? c : c.name)).filter(Boolean);
    if (!channels.includes(activeRoom) && channels.length > 0) activeRoom = channels[0];
    $('rooms-list').innerHTML = channels.map((ch) => `
      <button class="room-item ${ch === activeRoom ? 'active' : ''}" data-select-room="${esc(ch)}">${esc(ch)}</button>
    `).join('') || '<div class="empty">No rooms yet.</div>';
    if (activeRoom) await loadActiveRoom();
  }

  async function loadActiveRoom() {
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    $('active-room-title').textContent = activeRoom;
    const [msgData, briefing] = await Promise.all([
      api('GET', `/v1/channels/${slug}/messages`),
      api('GET', `/v1/channels/${slug}/briefing?messages=20`),
    ]);
    const msgKind = (txt) => {
      if (txt.startsWith('[APPROVAL GATE') || txt.startsWith('[BLOCKER')) return 'kind-alert';
      if (txt.startsWith('[QUESTION')) return 'kind-question';
      if (txt.startsWith('[TASK') || txt.startsWith('[HANDOFF')) return 'kind-task';
      if (txt.startsWith('[SUBAGENT')) return 'kind-subagent';
      return '';
    };
    const msgs = msgData.messages || [];
    $('room-messages').innerHTML = msgs.length ? msgs.map((m) => `
      <div class="msg-row ${msgKind(m.text || '')}">
        <div><span class="msg-nick">${esc(m.nick)}</span><span class="msg-time">${esc((m.at || '').slice(11, 19))}</span></div>
        <div class="msg-text">${esc(m.text)}</div>
      </div>
    `).join('') : '<div class="empty">No messages in this room yet.</div>';
    $('room-messages').scrollTop = $('room-messages').scrollHeight;

    const tasks = briefing.active_tasks || [];
    $('room-tasks').innerHTML = tasks.length ? tasks.map((t) => `
      <div class="card-item">
        <div class="card-top">
          <span class="card-title">${esc(t.title)}</span>
          <span class="tag ${esc(t.status)}">${esc(t.status)}</span>
        </div>
        <div class="row-gap">
          <button class="btn small success" data-task-done="${esc(t.id)}">Done</button>
          <span class="card-meta">${esc(t.owner_nick || 'open')}</span>
        </div>
      </div>
    `).join('') : '<div class="empty">No active tasks.</div>';

    const arts = briefing.recent_artifacts || [];
    const hnds = briefing.recent_handoffs || [];
    const items = [
      ...hnds.map((h) => `<div class="card-item"><div class="card-title">Handoff → @${esc(h.to)}</div><div class="card-meta">${esc(h.summary)}</div></div>`),
      ...arts.map((a) => `<div class="card-item"><div class="card-title">[${esc(a.kind)}] ${esc(a.title)}</div><div class="card-meta">${esc(a.ref_url || (a.content || '').slice(0, 120))}</div></div>`),
    ];
    $('room-artifacts').innerHTML = items.length ? items.join('') : '<div class="empty">No artifacts or handoffs yet.</div>';
  }

  async function loadFleet() {
    const [hostsData, sessData, agentsData, subData] = await Promise.all([
      api('GET', '/v1/ahp/hosts').catch(() => ({ hosts: [] })),
      api('GET', '/v1/ahp/sessions').catch(() => ({ sessions: [] })),
      api('GET', '/v1/agents').catch(() => ({ agents: [] })),
      api('GET', '/v1/subagents').catch(() => ({ subagents: [] })),
    ]);
    const subs = subData.subagents || [];
    const grouped = {};
    subs.forEach((r) => {
      (grouped[r.parent_session] = grouped[r.parent_session] || []).push(r);
    });
    const parents = Object.keys(grouped);
    $('fleet-subagents-list').innerHTML = parents.length ? parents.map((p) => `
      <div class="card-item">
        <div class="card-title">${esc(p)} <span class="badge">${grouped[p].length} subagent(s)</span></div>
        ${grouped[p].map((c) => `
          <div class="card-meta" style="padding-left:12px">
            ↳ <strong>${esc(c.subagent_name)}</strong> [${esc(c.role)}]
            <span class="tag ${c.status === 'completed' ? 'done' : (c.status === 'failed' ? 'blocked' : 'claimed')}">${esc(c.status)}</span>
            ${esc(c.channel)} ${c.summary ? '— ' + esc(c.summary) : ''}
          </div>
        `).join('')}
      </div>
    `).join('') : '<div class="empty">No subagent runs reported yet.</div>';
    const hosts = hostsData.hosts || [];
    $('ahp-hosts-list').innerHTML = hosts.length ? hosts.map((h) => `
      <div class="card-item">
        <div class="card-top">
          <span class="card-title">${esc(h.name || h.id)} <span class="badge">AHP ${esc(h.protocol_version)}</span></span>
          <div class="row-gap">
            <button class="btn small" data-host-refresh="${esc(h.id)}">Refresh</button>
            <button class="btn small danger" data-host-detach="${esc(h.id)}">Detach</button>
          </div>
        </div>
        <div class="card-meta">${esc(h.url)} · ${h.session_count || 0} session(s)</div>
      </div>
    `).join('') : '<div class="empty">No AHP hosts attached.</div>';

    const sessions = sessData.sessions || [];
    $('ahp-sessions-list').innerHTML = sessions.length ? sessions.map((s) => `
      <div class="card-item">
        <div class="card-top">
          <span class="card-title">${esc(s.title || s.nick)}</span>
          <span class="tag ${s.subscribed ? 'done' : 'open'}">${s.subscribed ? esc(s.channel) : 'unbound'}</span>
        </div>
        <div class="card-meta">nick: ${esc(s.nick)} · id: ${esc(s.id)}</div>
        <div class="row-gap">
          <input class="input-sm flex1" type="text" placeholder="Steer instruction…" data-steer-input="${esc(s.id)}" />
          <button class="btn small primary" data-steer-send="${esc(s.id)}">Steer</button>
          <button class="btn small danger" data-session-cancel="${esc(s.id)}">Cancel</button>
        </div>
      </div>
    `).join('') : '<div class="empty">No AHP sessions attached yet.</div>';

    const agents = agentsData.agents || [];
    $('fleet-agents-list').innerHTML = agents.slice(0, 60).map((a) => `
      <div class="card-item">
        <div class="card-top">
          <span class="card-title">${esc(a.nick)}</span>
          <span class="tag ${a.online ? 'done' : ''}">${a.online ? 'online' : (a.revoked ? 'revoked' : 'offline')}</span>
        </div>
        <div class="card-meta">${esc(a.type || 'worker')} · ${(a.channels || []).map(esc).join(', ')}</div>
      </div>
    `).join('') || '<div class="empty">No registered agents.</div>';
  }

  async function refreshAll(showToast = false) {
    try {
      await Promise.all([loadStatusAndInbox(), loadRooms(), loadFleet()]);
      if (showToast) toast('Synced');
    } catch (e) {
      if (e.message !== 'Unauthorized') toast('Sync error: ' + e.message);
    }
  }

  // Navigation
  document.querySelectorAll('.nav-btn[data-view]').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('.nav-btn[data-view]').forEach((b) => b.classList.remove('active'));
      document.querySelectorAll('.view').forEach((v) => v.classList.remove('active'));
      btn.classList.add('active');
      $('view-' + btn.dataset.view).classList.add('active');
    });
  });

  // Login tabs & submit
  let loginMode = 'token';
  $('login-tab-token').addEventListener('click', () => {
    loginMode = 'token';
    $('login-tab-token').classList.add('active');
    $('login-tab-user').classList.remove('active');
    $('login-token-fields').classList.remove('hidden');
    $('login-user-fields').classList.add('hidden');
  });
  $('login-tab-user').addEventListener('click', () => {
    loginMode = 'user';
    $('login-tab-user').classList.add('active');
    $('login-tab-token').classList.remove('active');
    $('login-user-fields').classList.remove('hidden');
    $('login-token-fields').classList.add('hidden');
  });

  $('login-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    $('login-error').classList.add('hidden');
    try {
      if (loginMode === 'token') {
        token = $('input-token').value.trim();
        if (!token) throw new Error('Token required');
        await api('GET', '/v1/status');
      } else {
        const res = await fetch(apiURL('/login'), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ username: $('input-user').value.trim(), password: $('input-pass').value }),
        });
        const data = await res.json();
        if (!res.ok || !data.token) throw new Error(data.error || 'Login failed');
        token = data.token;
      }
      localStorage.setItem('scuttlebot_token', token);
      hideLogin();
      connectStream();
      await refreshAll();
    } catch (err) {
      $('login-error').textContent = err.message;
      $('login-error').classList.remove('hidden');
    }
  });

  $('btn-refresh').addEventListener('click', () => refreshAll(true));
  $('btn-pair-mobile').addEventListener('click', async () => {
    try {
      const res = await api('POST', '/v1/pair', { name: 'mobile-' + new Date().toISOString().slice(0, 10), public_url: window.location.origin + basePrefix });
      $('pair-deeplink').value = res.deep_link || '';
      $('pair-overlay').classList.remove('hidden');
    } catch (err) { toast('Pair failed: ' + err.message); }
  });
  $('btn-pair-close').addEventListener('click', () => $('pair-overlay').classList.add('hidden'));
  $('btn-pair-copy').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText($('pair-deeplink').value);
      toast('Deep link copied');
    } catch { toast('Select and copy the link above'); }
  });
  $('room-join-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const raw = $('room-join-input').value.trim().replace(/^#/, '');
    if (!raw) return;
    try {
      await api('POST', `/v1/channels/${encodeURIComponent(raw)}/join`);
      activeRoom = '#' + raw.toLowerCase();
      $('room-join-input').value = '';
      toast('Joined ' + activeRoom);
      await loadRooms();
    } catch (err) { toast(err.message); }
  });
  $('btn-logout').addEventListener('click', () => {
    token = '';
    localStorage.removeItem('scuttlebot_token');
    showLogin();
  });

  // Room send, task create, AI briefing, FTS5 search
  $('room-send-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const text = $('room-send-input').value.trim();
    if (!text) return;
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    try {
      await api('POST', `/v1/channels/${slug}/messages`, { text });
      $('room-send-input').value = '';
      await loadActiveRoom();
    } catch (err) { toast(err.message); }
  });

  $('task-create-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const title = $('task-title-input').value.trim();
    if (!title) return;
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    try {
      await api('POST', `/v1/channels/${slug}/tasks`, { title }, { 'Idempotency-Key': 'tsk-' + Date.now() });
      $('task-title-input').value = '';
      toast('Task created');
      await refreshAll();
    } catch (err) { toast(err.message); }
  });

  $('btn-ai-briefing').addEventListener('click', async () => {
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    const box = $('ai-briefing-box');
    box.classList.remove('hidden');
    box.textContent = 'Generating AI Oracle briefing…';
    try {
      const data = await api('POST', `/v1/channels/${slug}/summarize`);
      box.textContent = `[${data.source}] ${data.summary}`;
    } catch (err) { box.textContent = 'Error: ' + err.message; }
  });

  $('btn-room-search').addEventListener('click', async () => {
    const q = $('room-search-input').value.trim();
    if (!q) { await loadActiveRoom(); return; }
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    try {
      const data = await api('GET', `/v1/channels/${slug}/search?q=${encodeURIComponent(q)}`);
      const matches = data.matches || [];
      $('room-messages').innerHTML = matches.length ? matches.map((m) => `
        <div class="msg-row"><div><span class="msg-nick">${esc(m.nick)}</span></div><div class="msg-text">${esc(m.text)}</div></div>
      `).join('') : `<div class="empty">No matches for "${esc(q)}".</div>`;
    } catch (err) { toast(err.message); }
  });

  // AHP attach form
  $('ahp-attach-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    try {
      const ch = $('ahp-channel').value.trim();
      await api('POST', '/v1/ahp/hosts', {
        name: $('ahp-name').value.trim(),
        hub_url: $('ahp-hub-url').value.trim(),
        url: $('ahp-ws-url').value.trim(),
        token: $('ahp-token').value.trim(),
        default_channel: ch,
        resolution: $('ahp-res').value,
        auto_bind: ch !== '',
      });
      toast('AHP host attached');
      await loadFleet();
    } catch (err) { toast('Attach failed: ' + err.message); }
  });

  // Delegated click handlers
  document.addEventListener('click', async (e) => {
    const el = e.target.closest('button');
    if (!el) return;
    try {
      if (el.dataset.selectRoom) {
        activeRoom = el.dataset.selectRoom;
        $('ai-briefing-box').classList.add('hidden');
        await loadRooms();
      } else if (el.dataset.gateDecide) {
        const approved = el.dataset.approved === 'true';
        await api('POST', `/v1/ahp/gates/${encodeURIComponent(el.dataset.gateDecide)}/decide`, { approved }, { 'Idempotency-Key': 'gate-' + el.dataset.gateDecide + '-' + approved });
        toast(approved ? 'Gate approved' : 'Gate denied');
        await refreshAll();
      } else if (el.dataset.resolveBlocker) {
        const slug = encodeURIComponent(el.dataset.channel.replace(/^#/, ''));
        await api('POST', `/v1/channels/${slug}/blockers/${encodeURIComponent(el.dataset.resolveBlocker)}/resolve`, { resolution: 'Resolved via Mission Control' });
        toast('Blocker resolved');
        await refreshAll();
      } else if (el.dataset.taskDone) {
        const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
        await api('PATCH', `/v1/channels/${slug}/tasks/${encodeURIComponent(el.dataset.taskDone)}`, { status: 'done' });
        toast('Task completed');
        await refreshAll();
      } else if (el.dataset.hostRefresh) {
        await api('POST', `/v1/ahp/hosts/${encodeURIComponent(el.dataset.hostRefresh)}/refresh`);
        toast('Sessions refreshed');
        await loadFleet();
      } else if (el.dataset.hostDetach) {
        await api('DELETE', `/v1/ahp/hosts/${encodeURIComponent(el.dataset.hostDetach)}`);
        toast('Host detached');
        await loadFleet();
      } else if (el.dataset.steerSend) {
        const id = el.dataset.steerSend;
        const input = document.querySelector(`[data-steer-input="${CSS.escape(id)}"]`);
        const text = input ? input.value.trim() : '';
        if (!text) return;
        await api('POST', `/v1/ahp/sessions/${encodeURIComponent(id)}/steer`, { text }, { 'Idempotency-Key': 'steer-' + Date.now() });
        input.value = '';
        toast('Steered session');
      } else if (el.dataset.answerQ) {
        await api('POST', `/v1/questions/${encodeURIComponent(el.dataset.answerQ)}/answer`, { answer: el.dataset.answerVal }, { 'Idempotency-Key': 'q-' + el.dataset.answerQ });
        toast('Question answered');
        await refreshAll();
      } else if (el.dataset.answerCustom) {
        const qid = el.dataset.answerCustom;
        const inp = document.querySelector(`[data-q-input="${CSS.escape(qid)}"]`);
        const val = inp ? inp.value.trim() : '';
        if (!val) return;
        await api('POST', `/v1/questions/${encodeURIComponent(qid)}/answer`, { answer: val }, { 'Idempotency-Key': 'q-' + qid });
        toast('Question answered');
        await refreshAll();
      } else if (el.dataset.quickMention) {
        const inp = $('room-send-input');
        const tag = el.dataset.quickMention;
        inp.value = inp.value ? `${inp.value} ${tag} ` : `${tag}: `;
        inp.focus();
      } else if (el.dataset.sessionCancel) {
        await api('POST', `/v1/ahp/sessions/${encodeURIComponent(el.dataset.sessionCancel)}/cancel`);
        toast('Turn cancelled');
      }
    } catch (err) { toast(err.message); }
  });

  // Boot
  (async () => {
    if (!token) {
      const auto = await tryDevToken();
      if (!auto) { showLogin(); return; }
    }
    try {
      connectStream();
      await refreshAll();
    } catch {
      showLogin();
    }
  })();
})();
