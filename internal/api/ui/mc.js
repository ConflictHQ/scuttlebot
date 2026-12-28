(() => {
  'use strict';

  const basePrefix = (() => {
    const p = window.location.pathname;
    const idx = p.indexOf('/ui/');
    return idx > 0 ? p.slice(0, idx) : '';
  })();
  const apiURL = (path) => basePrefix + path;

  let token = localStorage.getItem('scuttlebot_token') || '';
  let chatMode = localStorage.getItem('scuttlebot_chat_mode') || 'slack';
  let activeView = 'inbox';
  let activeRoom = '#general';
  let channels = [];
  let allAgents = [];
  let ahpSessions = [];
  let lastSeq = 0;

  const $ = (id) => document.getElementById(id);
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  function avatarColor(name) {
    const palette = ['#2563eb', '#7c3aed', '#0891b2', '#059669', '#d97706', '#dc2626', '#db2777', '#4f46e5'];
    let h = 0;
    for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) | 0;
    return palette[Math.abs(h) % palette.length];
  }

  function renderRichText(raw) {
    const str = String(raw || '');
    // Split fenced code blocks ```...```
    const parts = str.split(/```([a-zA-Z0-9_-]*)\n?([\s\S]*?)```/g);
    let html = '';
    for (let i = 0; i < parts.length; i += 3) {
      const plain = esc(parts[i] || '')
        .replace(/`([^`]+)`/g, '<code>$1</code>')
        .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
        .replace(/(@[a-zA-Z0-9_*-]+)/g, '<span style="color:#93c5fd;font-weight:600">$1</span>')
        .replace(/\n/g, '<br/>');
      html += plain;
      if (i + 2 < parts.length) {
        const lang = (parts[i + 1] || '').toLowerCase();
        const code = parts[i + 2] || '';
        if (lang === 'diff' || code.includes('\n+') || code.includes('\n-')) {
          const lines = code.split('\n').map((l) => {
            if (l.startsWith('+') && !l.startsWith('+++')) return `<span class="diff-add">${esc(l)}</span>`;
            if (l.startsWith('-') && !l.startsWith('---')) return `<span class="diff-del">${esc(l)}</span>`;
            return esc(l);
          }).join('\n');
          html += `<pre>${lines}</pre>`;
        } else {
          html += `<pre>${esc(code)}</pre>`;
        }
      }
    }
    return html;
  }

  function toast(msg) {
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(toast._t);
    toast._t = setTimeout(() => el.classList.add('hidden'), 3000);
  }

  async function api(method, path, body, extraHeaders = {}) {
    const headers = { Accept: 'application/json', ...extraHeaders };
    if (token) headers.Authorization = 'Bearer ' + token;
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

  function showLogin(prefill = '') {
    $('login-overlay').classList.remove('hidden');
    if (prefill) $('input-token').value = prefill;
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
      if (d.token) showLogin(d.token);
    } catch {}
    return false;
  }

  function switchView(view, roomName) {
    activeView = view;
    if (roomName) activeRoom = roomName;
    document.querySelectorAll('.stage-view').forEach((el) => el.classList.remove('active'));
    document.querySelectorAll('.rail-item').forEach((el) => el.classList.remove('active'));
    const target = $('view-' + view);
    if (target) target.classList.add('active');
    if (view === 'room') {
      document.querySelectorAll('[data-select-room]').forEach((el) => {
        el.classList.toggle('active', el.dataset.selectRoom === activeRoom);
      });
      loadActiveRoom();
    } else {
      const nav = document.querySelector(`.rail-item[data-view="${view}"]`);
      if (nav) nav.classList.add('active');
      if (view === 'settings') loadSettings();
      if (view === 'fleet') loadFleet();
    }
  }

  function startSyncLoop() {
    clearInterval(startSyncLoop._t);
    startSyncLoop._t = setInterval(async () => {
      if (!token) return;
      try {
        const res = await api('GET', `/v1/sync?since=${lastSeq}&limit=50`);
        if (res.events && res.events.length > 0) {
          lastSeq = res.next_cursor || lastSeq;
          await loadStatusAndInbox();
          if (activeView === 'room') await loadActiveRoom();
          if (activeView === 'fleet') await loadFleet();
        }
      } catch {}
    }, 3000);
  }

  async function loadStatusAndInbox() {
    const [status, inbox] = await Promise.all([
      api('GET', '/v1/status'),
      api('GET', '/v1/inbox'),
    ]);
    $('health-dot').classList.add('ok');
    $('status-badge').textContent = status.uptime || 'online';
    $('kpi-agents').textContent = status.agents ?? 0;

    const gates = inbox.pending_gates || [];
    const questions = inbox.open_questions || [];
    const blockers = inbox.open_blockers || [];
    const tasks = inbox.active_tasks || [];
    ahpSessions = inbox.ahp_sessions || [];
    if (inbox.latest_seq && inbox.latest_seq > lastSeq) lastSeq = inbox.latest_seq;

    $('kpi-gates').textContent = gates.length;
    $('kpi-questions').textContent = questions.length;
    $('kpi-blockers').textContent = blockers.length;
    $('kpi-tasks').textContent = tasks.length;
    $('kpi-ahp').textContent = ahpSessions.length;
    $('badge-inbox').textContent = gates.length + questions.length + blockers.length;
    $('badge-fleet').textContent = ahpSessions.length;

    $('rail-ahp').innerHTML = ahpSessions.length ? ahpSessions.map((s) => `
      <button class="rail-item" data-jump-fleet="${esc(s.id)}">
        <span class="pulse-dot ok"></span>
        <span class="flex1">${esc(s.title || s.nick)}</span>
      </button>
    `).join('') : '<div class="rail-empty">No AHP sessions</div>';

    $('inbox-gates').innerHTML = gates.length ? gates.map((g) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(g.tool_name || 'Tool Approval')} · ${esc(g.channel || g.session_id)}</span>
          <span class="tag blocked">approval</span>
        </div>
        <div class="item-meta">${esc(g.summary || g.tool_call_id)}</div>
        <div class="row-gap">
          <button class="btn small success" data-gate-decide="${esc(g.id)}" data-approved="true">Approve</button>
          <button class="btn small danger" data-gate-decide="${esc(g.id)}" data-approved="false">Deny</button>
        </div>
      </div>
    `).join('') : '<div class="empty">All clear — no pending tool approvals.</div>';

    $('inbox-questions').innerHTML = questions.length ? questions.map((q) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(q.nick)} · ${esc(q.channel)}</span>
          <span class="tag ${q.urgency === 'critical' ? 'blocked' : 'purple'}">${esc(q.urgency)}</span>
        </div>
        <div class="item-meta">${esc(q.prompt)}</div>
        ${(q.options || []).length ? `<div class="row-gap">${q.options.map((opt) => `<button class="btn small primary" data-answer-q="${esc(q.id)}" data-answer-val="${esc(opt)}">${esc(opt)}</button>`).join('')}</div>` : ''}
        <div class="row-gap">
          <input class="flex1" type="text" placeholder="Custom reply…" data-q-input="${esc(q.id)}" />
          <button class="btn small success" data-answer-custom="${esc(q.id)}">Answer</button>
        </div>
      </div>
    `).join('') : '<div class="empty">No agents waiting on questions.</div>';

    $('inbox-blockers').innerHTML = blockers.length ? blockers.map((b) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(b.channel)} · ${esc(b.nick)}</span>
          <button class="btn small success" data-resolve-blocker="${esc(b.id)}" data-channel="${esc(b.channel)}">Resolve</button>
        </div>
        <div class="item-meta">${esc(b.summary)}</div>
      </div>
    `).join('') : '<div class="empty">No open blockers.</div>';

    $('inbox-tasks').innerHTML = tasks.length ? tasks.map((t) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(t.title)}</span>
          <span class="tag ${esc(t.status)}">${esc(t.status)}</span>
        </div>
        <div class="item-meta">${esc(t.channel)} · owner: ${esc(t.owner_nick || 'unassigned')}</div>
      </div>
    `).join('') : '<div class="empty">No active tasks across rooms.</div>';
  }

  async function loadRoomsList() {
    const data = await api('GET', '/v1/channels');
    channels = (data.channels || []).map((c) => (typeof c === 'string' ? c : c.name)).filter(Boolean);
    if (!channels.includes(activeRoom) && channels.length > 0) activeRoom = channels[0];
    $('rail-rooms').innerHTML = channels.map((ch) => `
      <button class="rail-item ${activeView === 'room' && ch === activeRoom ? 'active' : ''}" data-select-room="${esc(ch)}">
        <span class="rail-icon">#</span>
        <span class="flex1">${esc(ch.replace(/^#/, ''))}</span>
      </button>
    `).join('') || '<div class="rail-empty">No rooms</div>';
  }

  async function loadActiveRoom() {
    if (!activeRoom) return;
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    $('active-room-title').textContent = activeRoom;
    const [msgData, briefing, usersData, subData] = await Promise.all([
      api('GET', `/v1/channels/${slug}/messages`),
      api('GET', `/v1/channels/${slug}/briefing?messages=20`).catch(() => ({})),
      api('GET', `/v1/channels/${slug}/users`).catch(() => ({ users: [] })),
      api('GET', `/v1/channels/${slug}/subagents`).catch(() => ({ subagents: [] })),
    ]);

    const users = usersData.users || [];
    $('room-member-count').textContent = `${users.length} online`;

    const msgKind = (txt) => {
      if (txt.startsWith('[APPROVAL GATE') || txt.startsWith('[BLOCKER')) return 'kind-alert';
      if (txt.startsWith('[QUESTION')) return 'kind-question';
      if (txt.startsWith('[TASK') || txt.startsWith('[HANDOFF')) return 'kind-task';
      if (txt.startsWith('[SUBAGENT')) return 'kind-subagent';
      return '';
    };
    const stream = $('room-messages');
    const wasNearBottom = stream.scrollHeight - stream.scrollTop - stream.clientHeight < 90;
    const msgs = msgData.messages || [];
    stream.classList.toggle('irc-mode', chatMode === 'irc');
    if (chatMode === 'irc') {
      stream.innerHTML = msgs.length ? msgs.map((m) => {
        const nick = m.nick || 'system';
        return `<div class="irc-line"><span class="irc-ts">[${esc((m.at || '').slice(11, 19))}]</span><span class="irc-nick" style="color:${avatarColor(nick)}">&lt;${esc(nick)}&gt;</span><span class="irc-text">${esc(m.text || '')}</span></div>`;
      }).join('') : '<div class="empty">No messages in this room yet.</div>';
    } else {
      stream.innerHTML = msgs.length ? msgs.map((m, idx) => {
        const nick = m.nick || 'system';
        const initials = nick.replace(/^mcp-|^ahp-/, '').slice(0, 2);
        const kind = msgKind(m.text || '');
        return `
          <div class="msg-group ${kind}" data-msg-idx="${idx}">
            <div class="avatar" style="background:${avatarColor(nick)}">${esc(initials)}</div>
            <div class="msg-col">
              <div class="msg-head">
                <span class="msg-nick">${esc(nick)}</span>
                <span class="msg-time">${esc((m.at || '').slice(11, 19))}</span>
              </div>
              <div class="msg-body">${renderRichText(m.text || '')}</div>
            </div>
            <div class="msg-actions">
              <button class="msg-act-btn" data-quote-nick="${esc(nick)}">Reply</button>
              <button class="msg-act-btn" data-task-from="${esc((m.text || '').slice(0, 120))}">+ Task</button>
            </div>
          </div>
        `;
      }).join('') : '<div class="empty">No messages in this room yet.</div>';
    }
    if (wasNearBottom) stream.scrollTop = stream.scrollHeight;

    const tasks = briefing.active_tasks || [];
    $('room-tasks').innerHTML = tasks.length ? tasks.map((t) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(t.title)}</span>
          <span class="tag ${esc(t.status)}">${esc(t.status)}</span>
        </div>
        <div class="row-between">
          <span class="item-meta">${esc(t.owner_nick || 'unassigned')}</span>
          <button class="btn small success" data-task-done="${esc(t.id)}">Done</button>
        </div>
      </div>
    `).join('') : '<div class="empty">No active tasks.</div>';

    const arts = briefing.recent_artifacts || [];
    const hnds = briefing.recent_handoffs || [];
    window._roomArtifacts = arts;
    $('room-artifacts').innerHTML = [
      ...hnds.map((h) => `<div class="item-card"><div class="item-title">Handoff → @${esc(h.to)}</div><div class="item-meta">${esc(h.summary)}</div></div>`),
      ...arts.map((a, i) => `
        <div class="item-card">
          <div class="row-between">
            <span class="item-title">[${esc(a.kind)}] ${esc(a.title)}</span>
            <button class="btn small" data-open-artifact="${i}">Inspect</button>
          </div>
          <div class="item-meta">${esc(a.ref_url || (a.content || '').slice(0, 90))}</div>
        </div>
      `),
    ].join('') || '<div class="empty">No artifacts or handoffs yet.</div>';

    const subs = subData.subagents || [];
    $('room-subagents').innerHTML = subs.length ? subs.map((r) => `
      <div class="item-card">
        <div class="item-title">${esc(r.parent_session)} → ${esc(r.subagent_name)}</div>
        <div class="item-meta">[${esc(r.role)}] ${esc(r.status)} ${r.summary ? '— ' + esc(r.summary) : ''}</div>
      </div>
    `).join('') : '<div class="empty">No subagents in this room.</div>';

    $('room-members').innerHTML = users.length ? users.map((u) => `
      <div class="item-card"><div class="row-gap"><span class="pulse-dot ok"></span><span class="item-title">${esc(typeof u === 'string' ? u : u.nick)}</span></div></div>
    `).join('') : '<div class="empty">No members online.</div>';
  }

  async function loadFleet() {
    const [hostsData, sessData, agentsData, subData] = await Promise.all([
      api('GET', '/v1/ahp/hosts').catch(() => ({ hosts: [] })),
      api('GET', '/v1/ahp/sessions').catch(() => ({ sessions: [] })),
      api('GET', '/v1/agents').catch(() => ({ agents: [] })),
      api('GET', '/v1/subagents').catch(() => ({ subagents: [] })),
    ]);
    allAgents = agentsData.agents || [];
    renderAgents();

    const hosts = hostsData.hosts || [];
    $('ahp-hosts-list').innerHTML = hosts.length ? hosts.map((h) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(h.name || h.id)} <span class="pill-subtle">AHP ${esc(h.protocol_version)}</span></span>
          <div class="row-gap">
            <button class="btn small" data-host-refresh="${esc(h.id)}">Refresh</button>
            <button class="btn small danger" data-host-detach="${esc(h.id)}">Detach</button>
          </div>
        </div>
        <div class="item-meta">${esc(h.url)} · ${h.session_count || 0} session(s)</div>
      </div>
    `).join('') : '<div class="empty">No AHP hosts attached.</div>';

    const sessions = sessData.sessions || [];
    $('ahp-sessions-list').innerHTML = sessions.length ? sessions.map((s) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(s.title || s.nick)}</span>
          <span class="tag ${s.subscribed ? 'done' : 'open'}">${s.subscribed ? esc(s.channel) : 'unbound'}</span>
        </div>
        <div class="item-meta">nick: ${esc(s.nick)} · id: ${esc(s.id)}</div>
        <div class="row-gap">
          <input class="flex1" type="text" placeholder="Steer instruction…" data-steer-input="${esc(s.id)}" />
          <button class="btn small primary" data-steer-send="${esc(s.id)}">Steer</button>
          <button class="btn small danger" data-session-cancel="${esc(s.id)}">Cancel</button>
        </div>
      </div>
    `).join('') : '<div class="empty">No AHP sessions attached yet.</div>';

    const subs = subData.subagents || [];
    const grouped = {};
    subs.forEach((r) => { (grouped[r.parent_session] = grouped[r.parent_session] || []).push(r); });
    const parents = Object.keys(grouped);
    $('fleet-subagents-list').innerHTML = parents.length ? parents.map((p) => `
      <div class="item-card">
        <div class="item-title">${esc(p)} <span class="pill-subtle">${grouped[p].length} subagent(s)</span></div>
        ${grouped[p].map((c) => `
          <div class="item-meta" style="padding-left:12px">
            ↳ <strong>${esc(c.subagent_name)}</strong> [${esc(c.role)}]
            <span class="tag ${c.status === 'completed' ? 'done' : (c.status === 'failed' ? 'blocked' : 'claimed')}">${esc(c.status)}</span>
            ${esc(c.channel)} ${c.summary ? '— ' + esc(c.summary) : ''}
          </div>
        `).join('')}
      </div>
    `).join('') : '<div class="empty">No subagent runs reported yet.</div>';
  }

  function renderAgents() {
    const q = ($('agent-filter-input')?.value || '').toLowerCase();
    const list = allAgents.filter((a) => !q || (a.nick || '').toLowerCase().includes(q));
    $('fleet-agents-list').innerHTML = list.slice(0, 60).map((a) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(a.nick)}</span>
          <span class="tag ${a.online ? 'done' : ''}">${a.online ? 'online' : (a.revoked ? 'revoked' : 'offline')}</span>
        </div>
        <div class="item-meta">${esc(a.type || 'worker')} · ${(a.channels || []).map(esc).join(', ')}</div>
        <div class="row-gap">
          ${!a.revoked ? `<button class="btn small danger" data-revoke-agent="${esc(a.nick)}">Revoke</button>` : ''}
          <button class="btn small ghost" data-delete-agent="${esc(a.nick)}">Delete</button>
        </div>
      </div>
    `).join('') || '<div class="empty">No matching agents.</div>';
  }

  async function loadSettings() {
    const [keysData, devsData, llmData, polData, adminsData, topoData, cfgData] = await Promise.all([
      api('GET', '/v1/api-keys').catch(() => ({ keys: [] })),
      api('GET', '/v1/devices').catch(() => ({ devices: [] })),
      api('GET', '/v1/llm/backends').catch(() => ({ backends: [] })),
      api('GET', '/v1/settings/policies').catch(() => ({})),
      api('GET', '/v1/admins').catch(() => ({ admins: [] })),
      api('GET', '/v1/topology').catch(() => ({ channels: [] })),
      api('GET', '/v1/config').catch(() => ({})),
    ]);
    const keys = keysData.keys || keysData.api_keys || [];
    $('settings-apikeys').innerHTML = keys.length ? keys.map((k) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(k.name || k.id)}</span>
          <button class="btn small danger" data-revoke-key="${esc(k.id)}">Revoke</button>
        </div>
        <div class="item-meta">scopes: ${(k.scopes || []).map(esc).join(', ')}</div>
      </div>
    `).join('') : '<div class="empty">No API keys.</div>';

    const devs = devsData.devices || [];
    $('settings-devices').innerHTML = devs.length ? devs.map((d) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(d.platform)} · ${esc(d.id)}</span>
          <button class="btn small danger" data-del-device="${esc(d.id)}">Remove</button>
        </div>
        <div class="item-meta">events: ${(d.events || []).map(esc).join(', ')}</div>
      </div>
    `).join('') : '<div class="empty">No mobile push devices registered yet.</div>';

    const llms = llmData.backends || [];
    $('settings-llms').innerHTML = llms.length ? llms.map((b) => `
      <div class="item-card">
        <div class="item-title">${esc(b.name || b.backend)}</div>
        <div class="item-meta">${esc(b.backend)} · model: ${esc(b.model || 'default')}</div>
      </div>
    `).join('') : '<div class="empty">No LLM backends configured (using deterministic briefings).</div>';

    const bots = polData.behaviors || [];
    $('settings-bots').innerHTML = bots.length ? bots.map((b) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(b.name || b.id)} <span class="pill-subtle">${esc(b.nick || '')}</span></span>
          <span class="tag ${b.enabled ? 'done' : ''}">${b.enabled ? 'enabled' : 'disabled'}</span>
        </div>
        <div class="item-meta">${esc(b.description || '')}</div>
      </div>
    `).join('') : '<div class="empty">No bot behaviors returned.</div>';

    const admins = adminsData.admins || [];
    $('settings-admins').innerHTML = admins.length ? admins.map((a) => `
      <div class="item-card"><div class="item-title">${esc(typeof a === 'string' ? a : (a.username || a.name))}</div></div>
    `).join('') : '<div class="empty">Token auth mode (no local admin accounts).</div>';

    const topoChans = topoData.channels || [];
    $('settings-topology').innerHTML = topoChans.length ? topoChans.map((c) => `
      <div class="item-card">
        <div class="row-between">
          <span class="item-title">${esc(c.name || c.channel)}</span>
          <span class="tag open">${esc(c.type || 'general')}</span>
        </div>
        <div class="item-meta">${esc(c.topic || '')}</div>
      </div>
    `).join('') : '<div class="empty">Default dynamic channel topology.</div>';

    $('settings-config-yaml').textContent = typeof cfgData.yaml === 'string'
      ? cfgData.yaml
      : JSON.stringify(cfgData, null, 2);
  }

  // Command Palette (Cmd+K)
  function openCmdK() {
    $('cmdk-overlay').classList.remove('hidden');
    $('cmdk-input').value = '';
    renderCmdK('');
    $('cmdk-input').focus();
  }
  function closeCmdK() { $('cmdk-overlay').classList.add('hidden'); }
  function renderCmdK(q) {
    const query = q.toLowerCase().trim();
    const items = [
      { label: 'Go to Attention Inbox', hint: 'View', run: () => switchView('inbox') },
      { label: 'Go to Fleet & AHP Control', hint: 'View', run: () => switchView('fleet') },
      { label: 'Go to Governance & Keys', hint: 'View', run: () => switchView('settings') },
      { label: 'Pair Scuttlebot Mobile (Deep Link)', hint: 'Action', run: () => $('btn-pair-mobile').click() },
      { label: 'Generate AI Oracle Briefing', hint: 'Action', run: () => { switchView('room', activeRoom); $('btn-ai-briefing').click(); } },
      ...channels.map((ch) => ({ label: `Open room ${ch}`, hint: 'Room', run: () => switchView('room', ch) })),
    ].filter((it) => !query || it.label.toLowerCase().includes(query));
    window._cmdkItems = items;
    $('cmdk-results').innerHTML = items.map((it, idx) => `
      <button class="cmdk-item" data-cmdk-idx="${idx}">
        <span>${esc(it.label)}</span>
        <span class="pill-subtle">${esc(it.hint)}</span>
      </button>
    `).join('') || '<div class="empty" style="padding:12px">No matches</div>';
  }

  document.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      openCmdK();
    } else if (e.key === 'Escape') {
      closeCmdK();
      $('pair-overlay').classList.add('hidden');
      $('artifact-overlay').classList.add('hidden');
    }
  });
  $('btn-cmdk').addEventListener('click', openCmdK);
  $('cmdk-input').addEventListener('input', (e) => renderCmdK(e.target.value));
  $('cmdk-overlay').addEventListener('click', (e) => { if (e.target === $('cmdk-overlay')) closeCmdK(); });

  // Auth handlers
  let loginMode = 'token';
  $('login-tab-token').addEventListener('click', () => {
    loginMode = 'token';
    $('login-tab-token').classList.add('active'); $('login-tab-user').classList.remove('active');
    $('login-token-fields').classList.remove('hidden'); $('login-user-fields').classList.add('hidden');
  });
  $('login-tab-user').addEventListener('click', () => {
    loginMode = 'user';
    $('login-tab-user').classList.add('active'); $('login-tab-token').classList.remove('active');
    $('login-user-fields').classList.remove('hidden'); $('login-token-fields').classList.add('hidden');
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
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ username: $('input-user').value.trim(), password: $('input-pass').value }),
        });
        const data = await res.json();
        if (!res.ok || !data.token) throw new Error(data.error || 'Login failed');
        token = data.token;
      }
      localStorage.setItem('scuttlebot_token', token);
      hideLogin();
      startSyncLoop();
      await Promise.all([loadStatusAndInbox(), loadRoomsList()]);
    } catch (err) {
      $('login-error').textContent = err.message;
      $('login-error').classList.remove('hidden');
    }
  });

  function setChatMode(mode) {
    chatMode = mode === 'irc' ? 'irc' : 'slack';
    localStorage.setItem('scuttlebot_chat_mode', chatMode);
    $('btn-mode-slack').classList.toggle('active', chatMode === 'slack');
    $('btn-mode-irc').classList.toggle('active', chatMode === 'irc');
    if (activeView === 'room') loadActiveRoom();
  }
  $('btn-mode-slack').addEventListener('click', () => setChatMode('slack'));
  $('btn-mode-irc').addEventListener('click', () => setChatMode('irc'));
  setChatMode(chatMode);

  // Top & Rail Actions
  $('btn-refresh').addEventListener('click', async () => { await loadStatusAndInbox(); toast('Synced'); });
  $('btn-fleet-refresh').addEventListener('click', async () => { await loadFleet(); toast('Fleet refreshed'); });
  $('btn-logout').addEventListener('click', () => { token = ''; localStorage.removeItem('scuttlebot_token'); showLogin(); });
  $('btn-toggle-join').addEventListener('click', () => $('room-join-form').classList.toggle('hidden'));
  $('btn-toggle-inspector').addEventListener('click', () => $('room-inspector').classList.toggle('hidden'));
  $('btn-close-briefing').addEventListener('click', () => $('ai-briefing-box').classList.add('hidden'));
  $('btn-artifact-close').addEventListener('click', () => $('artifact-overlay').classList.add('hidden'));
  $('agent-filter-input').addEventListener('input', renderAgents);

  $('btn-pair-mobile').addEventListener('click', async () => {
    try {
      const res = await api('POST', '/v1/pair', { name: 'mobile-' + new Date().toISOString().slice(0, 10), public_url: window.location.origin + basePrefix });
      $('pair-deeplink').value = res.deep_link || '';
      $('pair-token').value = res.token || '';
      $('pair-overlay').classList.remove('hidden');
    } catch (err) { toast('Pair failed: ' + err.message); }
  });
  $('btn-pair-close').addEventListener('click', () => $('pair-overlay').classList.add('hidden'));
  $('btn-pair-copy').addEventListener('click', async () => {
    try { await navigator.clipboard.writeText($('pair-deeplink').value); toast('Deep link copied'); } catch {}
  });
  $('btn-pair-copy-tok').addEventListener('click', async () => {
    try { await navigator.clipboard.writeText($('pair-token').value); toast('Token copied'); } catch {}
  });

  $('room-join-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const raw = $('room-join-input').value.trim().replace(/^#/, '');
    if (!raw) return;
    try {
      await api('POST', `/v1/channels/${encodeURIComponent(raw)}/join`);
      $('room-join-input').value = '';
      $('room-join-form').classList.add('hidden');
      await loadRoomsList();
      switchView('room', '#' + raw.toLowerCase());
      toast('Joined #' + raw.toLowerCase());
    } catch (err) { toast(err.message); }
  });

  // Composer: Enter sends, Shift+Enter newline
  $('room-send-input').addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      $('room-send-form').requestSubmit();
    }
  });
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

  $('room-search-input').addEventListener('keydown', async (e) => {
    if (e.key !== 'Enter') return;
    const q = e.target.value.trim();
    if (!q) { await loadActiveRoom(); return; }
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    try {
      const data = await api('GET', `/v1/channels/${slug}/search?q=${encodeURIComponent(q)}`);
      const matches = data.matches || [];
      $('room-messages').innerHTML = matches.length ? matches.map((m) => `
        <div class="msg-group"><div class="avatar" style="background:${avatarColor(m.nick || 's')}">${esc((m.nick || 's').slice(0, 2))}</div><div class="msg-col"><div class="msg-head"><span class="msg-nick">${esc(m.nick)}</span></div><div class="msg-body">${renderRichText(m.text)}</div></div></div>
      `).join('') : `<div class="empty">No matches for "${esc(q)}".</div>`;
    } catch (err) { toast(err.message); }
  });

  $('btn-ai-briefing').addEventListener('click', async () => {
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    $('ai-briefing-box').classList.remove('hidden');
    $('ai-briefing-source').textContent = 'Oracle Briefing';
    $('ai-briefing-text').textContent = 'Synthesizing room state…';
    try {
      const data = await api('POST', `/v1/channels/${slug}/summarize`);
      $('ai-briefing-source').textContent = `Oracle Briefing (${data.source})`;
      $('ai-briefing-text').innerHTML = renderRichText(data.summary || '');
    } catch (err) { $('ai-briefing-text').textContent = 'Error: ' + err.message; }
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
      await Promise.all([loadActiveRoom(), loadStatusAndInbox()]);
    } catch (err) { toast(err.message); }
  });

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
      await Promise.all([loadFleet(), loadStatusAndInbox()]);
    } catch (err) { toast('Attach failed: ' + err.message); }
  });

  $('agent-reg-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const nick = $('agent-reg-nick').value.trim();
    if (!nick) return;
    try {
      const res = await api('POST', '/v1/agents/register', { nick, type: 'worker', channels: [activeRoom || '#general'] });
      $('agent-reg-nick').value = '';
      const pass = res.credentials?.passphrase || res.password || '';
      $('agent-reg-result').textContent = `Registered ${nick}${pass ? ' — IRC pass: ' + pass : ''}`;
      $('agent-reg-result').classList.remove('hidden');
      await loadFleet();
    } catch (err) { toast(err.message); }
  });

  $('apikey-create-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const name = $('apikey-name-input').value.trim();
    if (!name) return;
    try {
      const res = await api('POST', '/v1/api-keys', { name, scopes: ['read', 'agents', 'channels', 'chat'] });
      $('apikey-name-input').value = '';
      $('apikey-new-box').textContent = `Minted key "${name}": ${res.token || res.key || ''}`;
      $('apikey-new-box').classList.remove('hidden');
      await loadSettings();
    } catch (err) { toast(err.message); }
  });

  $('btn-test-push').addEventListener('click', async () => {
    try {
      const res = await api('POST', '/v1/devices/test-push');
      toast(`Test push sent to ${res.sent || 0} device(s)`);
    } catch (err) { toast('Push error: ' + err.message); }
  });

  // Inspector tabs
  document.querySelectorAll('.insp-tab').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('.insp-tab').forEach((b) => b.classList.remove('active'));
      document.querySelectorAll('.insp-pane').forEach((p) => p.classList.remove('active'));
      btn.classList.add('active');
      $('insp-' + btn.dataset.insp).classList.add('active');
    });
  });

  // Delegated click handler
  document.addEventListener('click', async (e) => {
    const el = e.target.closest('button');
    if (!el) return;
    try {
      if (el.dataset.view) {
        switchView(el.dataset.view);
      } else if (el.dataset.selectRoom) {
        switchView('room', el.dataset.selectRoom);
      } else if (el.dataset.jumpFleet) {
        switchView('fleet');
      } else if (el.dataset.cmdkIdx !== undefined) {
        const it = (window._cmdkItems || [])[Number(el.dataset.cmdkIdx)];
        closeCmdK();
        if (it) it.run();
      } else if (el.dataset.quickMention) {
        const inp = $('room-send-input');
        inp.value = inp.value ? `${inp.value} ${el.dataset.quickMention} ` : `${el.dataset.quickMention}: `;
        inp.focus();
      } else if (el.dataset.quoteNick) {
        const inp = $('room-send-input');
        inp.value = `@${el.dataset.quoteNick}: ${inp.value}`;
        inp.focus();
      } else if (el.dataset.taskFrom) {
        const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
        await api('POST', `/v1/channels/${slug}/tasks`, { title: el.dataset.taskFrom }, { 'Idempotency-Key': 'tsk-msg-' + Date.now() });
        toast('Task created from message');
        await Promise.all([loadActiveRoom(), loadStatusAndInbox()]);
      } else if (el.dataset.openArtifact !== undefined) {
        const art = (window._roomArtifacts || [])[Number(el.dataset.openArtifact)];
        if (art) {
          $('artifact-modal-title').textContent = `[${art.kind}] ${art.title}`;
          $('artifact-modal-meta').textContent = `${art.nick} · ${art.ref_url || art.id}`;
          $('artifact-modal-body').textContent = art.content || art.ref_url || '(empty)';
          $('artifact-overlay').classList.remove('hidden');
        }
      } else if (el.dataset.gateDecide) {
        const approved = el.dataset.approved === 'true';
        await api('POST', `/v1/ahp/gates/${encodeURIComponent(el.dataset.gateDecide)}/decide`, { approved }, { 'Idempotency-Key': 'gate-' + el.dataset.gateDecide + '-' + approved });
        toast(approved ? 'Gate approved' : 'Gate denied');
        await loadStatusAndInbox();
      } else if (el.dataset.answerQ) {
        await api('POST', `/v1/questions/${encodeURIComponent(el.dataset.answerQ)}/answer`, { answer: el.dataset.answerVal }, { 'Idempotency-Key': 'q-' + el.dataset.answerQ });
        toast('Question answered');
        await loadStatusAndInbox();
      } else if (el.dataset.answerCustom) {
        const qid = el.dataset.answerCustom;
        const inp = document.querySelector(`[data-q-input="${CSS.escape(qid)}"]`);
        const val = inp ? inp.value.trim() : '';
        if (!val) return;
        await api('POST', `/v1/questions/${encodeURIComponent(qid)}/answer`, { answer: val }, { 'Idempotency-Key': 'q-' + qid });
        toast('Question answered');
        await loadStatusAndInbox();
      } else if (el.dataset.resolveBlocker) {
        const slug = encodeURIComponent(el.dataset.channel.replace(/^#/, ''));
        await api('POST', `/v1/channels/${slug}/blockers/${encodeURIComponent(el.dataset.resolveBlocker)}/resolve`, { resolution: 'Resolved via Mission Control' });
        toast('Blocker resolved');
        await loadStatusAndInbox();
      } else if (el.dataset.taskDone) {
        const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
        await api('PATCH', `/v1/channels/${slug}/tasks/${encodeURIComponent(el.dataset.taskDone)}`, { status: 'done' });
        toast('Task completed');
        await Promise.all([loadActiveRoom(), loadStatusAndInbox()]);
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
        const inp = document.querySelector(`[data-steer-input="${CSS.escape(id)}"]`);
        const text = inp ? inp.value.trim() : '';
        if (!text) return;
        await api('POST', `/v1/ahp/sessions/${encodeURIComponent(id)}/steer`, { text }, { 'Idempotency-Key': 'steer-' + Date.now() });
        inp.value = '';
        toast('Steered session');
      } else if (el.dataset.sessionCancel) {
        await api('POST', `/v1/ahp/sessions/${encodeURIComponent(el.dataset.sessionCancel)}/cancel`);
        toast('Turn cancelled');
      } else if (el.dataset.revokeAgent) {
        await api('POST', `/v1/agents/${encodeURIComponent(el.dataset.revokeAgent)}/revoke`);
        toast('Agent revoked');
        await loadFleet();
      } else if (el.dataset.deleteAgent) {
        await api('DELETE', `/v1/agents/${encodeURIComponent(el.dataset.deleteAgent)}`);
        toast('Agent deleted');
        await loadFleet();
      } else if (el.dataset.revokeKey) {
        await api('DELETE', `/v1/api-keys/${encodeURIComponent(el.dataset.revokeKey)}`);
        toast('API key revoked');
        await loadSettings();
      } else if (el.dataset.delDevice) {
        await api('DELETE', `/v1/devices/${encodeURIComponent(el.dataset.delDevice)}`);
        toast('Device removed');
        await loadSettings();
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
      startSyncLoop();
      await Promise.all([loadStatusAndInbox(), loadRoomsList()]);
    } catch {
      showLogin();
    }
  })();
})();
