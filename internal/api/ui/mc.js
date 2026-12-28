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
  let inboxFilter = 'all';
  let lastInbox = { pending_gates: [], open_questions: [], open_blockers: [], active_tasks: [], ahp_sessions: [] };
  let channels = [];
  let allAgents = [];
  let ahpSessions = [];
  let lastSeq = 0;
  let cmdkSelected = 0;
  let pendingChord = '';

  const $ = (id) => document.getElementById(id);
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  const ICONS = {
    gate: '<svg class="ico ico-sm" viewBox="0 0 16 16" fill="none"><path d="M8 2l5 2v3.8c0 3.1-2.1 5.4-5 6.2-2.9-.8-5-3.1-5-6.2V4l5-2z" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"/><path d="M8 5.5v3M8 10.6h.01" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/></svg>',
    question: '<svg class="ico ico-sm" viewBox="0 0 16 16" fill="none"><circle cx="8" cy="8" r="6" stroke="currentColor" stroke-width="1.4"/><path d="M6.3 6.2a1.8 1.8 0 013.4.7c0 1.1-1.7 1.4-1.7 2.4M8 11.4h.01" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>',
    blocker: '<svg class="ico ico-sm" viewBox="0 0 16 16" fill="none"><path d="M8 2.4L14 13H2L8 2.4z" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"/><path d="M8 6.4v3M8 11.2h.01" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>',
    task: '<svg class="ico ico-sm" viewBox="0 0 16 16" fill="none"><circle cx="8" cy="8" r="5.6" stroke="currentColor" stroke-width="1.4"/></svg>',
    reply: '<svg class="ico ico-xs" viewBox="0 0 16 16" fill="none"><path d="M6 4.5L2.5 8 6 11.5M3 8h7.5a3 3 0 013 3v1" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/></svg>',
    plusTask: '<svg class="ico ico-xs" viewBox="0 0 16 16" fill="none"><rect x="2.5" y="2.5" width="11" height="11" rx="2.5" stroke="currentColor" stroke-width="1.4"/><path d="M8 5.5v5M5.5 8h5" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>',
    copy: '<svg class="ico ico-xs" viewBox="0 0 16 16" fill="none"><rect x="5.5" y="5.5" width="8" height="8" rx="1.5" stroke="currentColor" stroke-width="1.4"/><path d="M10.5 5.5V4a1.5 1.5 0 00-1.5-1.5H4A1.5 1.5 0 002.5 4v5A1.5 1.5 0 004 10.5h1.5" stroke="currentColor" stroke-width="1.4"/></svg>',
    check: '<svg class="ico ico-xs" viewBox="0 0 16 16" fill="none"><path d="M3.5 8.5l3 3 6-6.5" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/></svg>',
  };

  function avatarColor(name) {
    // Tasteful, desaturated Slack/Linear-grade avatar tones
    const palette = ['#4c56a8', '#6b4fa6', '#2b7a78', '#2f855a', '#9c6615', '#a23b44', '#8e4162', '#3d6399'];
    let h = 0;
    for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) | 0;
    return palette[Math.abs(h) % palette.length];
  }

  function formatDayLabel(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return '';
    const now = new Date();
    const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
    const target = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
    const diff = Math.round((today - target) / 86400000);
    if (diff === 0) return 'Today';
    if (diff === 1) return 'Yesterday';
    return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
  }

  function formatTimeShort(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return (iso || '').slice(11, 16);
    return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false });
  }

  function renderRichText(raw) {
    const str = String(raw || '');
    const parts = str.split(/```([a-zA-Z0-9_-]*)\n?([\s\S]*?)```/g);
    let html = '';
    for (let i = 0; i < parts.length; i += 3) {
      const plain = esc(parts[i] || '')
        .replace(/`([^`]+)`/g, '<code>$1</code>')
        .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
        .replace(/(@[a-zA-Z0-9_*-]+)/g, '<span class="mention-pill">$1</span>')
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
    toast._t = setTimeout(() => el.classList.add('hidden'), 2600);
  }

  async function api(method, path, body, extraHeaders = {}) {
    const headers = { Accept: 'application/json', ...extraHeaders };
    if (token) headers.Authorization = 'Bearer ' + token;
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const res = await fetch(apiURL(path), {
      method, headers, cache: 'no-store',
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    if (res.status === 401) { showLogin(); throw new Error('Unauthorized'); }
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
    document.querySelectorAll('.view').forEach((el) => el.classList.remove('active'));
    document.querySelectorAll('.nav-item').forEach((el) => el.classList.remove('active'));
    const target = $('view-' + view);
    if (target) target.classList.add('active');
    if (view === 'room') {
      document.querySelectorAll('[data-select-room]').forEach((el) => {
        el.classList.toggle('active', el.dataset.selectRoom === activeRoom);
      });
      loadActiveRoom();
    } else {
      const nav = document.querySelector(`.nav-item[data-view="${view}"]`);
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

  function renderInboxList() {
    const gates = lastInbox.pending_gates || [];
    const questions = lastInbox.open_questions || [];
    const blockers = lastInbox.open_blockers || [];
    const tasks = lastInbox.active_tasks || [];
    const rows = [];

    if (inboxFilter === 'all' || inboxFilter === 'gates') {
      gates.forEach((g) => rows.push(`
        <div class="list-row">
          <span class="row-icon amber">${ICONS.gate}</span>
          <div class="row-main">
            <div class="row-title-line">
              <span class="row-title">${esc(g.tool_name || 'Tool Approval')}</span>
              <span class="badge amber">Approval</span>
              ${g.channel ? `<button class="ch-link" data-select-room="${esc(g.channel)}">${esc(g.channel)}</button>` : ''}
            </div>
            <div class="row-sub">${esc(g.summary || g.tool_call_id || g.session_id)}</div>
          </div>
          <div class="row-actions">
            <button class="btn btn-success btn-xs" data-gate-decide="${esc(g.id)}" data-approved="true">Approve</button>
            <button class="btn btn-danger btn-xs" data-gate-decide="${esc(g.id)}" data-approved="false">Deny</button>
          </div>
        </div>
      `));
    }

    if (inboxFilter === 'all' || inboxFilter === 'questions') {
      questions.forEach((q) => rows.push(`
        <div class="list-row list-row-col">
          <div class="list-row-top">
            <span class="row-icon purple">${ICONS.question}</span>
            <div class="row-main">
              <div class="row-title-line">
                <span class="row-title">${esc(q.prompt)}</span>
                <span class="badge ${q.urgency === 'critical' ? 'red' : 'purple'}">${esc(q.urgency || 'normal')}</span>
                <span class="meta-pill">@${esc(q.nick)}</span>
                ${q.channel ? `<button class="ch-link" data-select-room="${esc(q.channel)}">${esc(q.channel)}</button>` : ''}
              </div>
            </div>
          </div>
          <div class="inline-reply">
            ${(q.options || []).map((opt) => `<button class="btn btn-subtle btn-xs" data-answer-q="${esc(q.id)}" data-answer-val="${esc(opt)}">${esc(opt)}</button>`).join('')}
            <input class="input input-sm flex1" type="text" placeholder="Reply to @${esc(q.nick)}…" data-q-input="${esc(q.id)}" />
            <button class="btn btn-primary btn-xs" data-answer-custom="${esc(q.id)}">Answer</button>
          </div>
        </div>
      `));
    }

    if (inboxFilter === 'all' || inboxFilter === 'blockers') {
      blockers.forEach((b) => rows.push(`
        <div class="list-row">
          <span class="row-icon red">${ICONS.blocker}</span>
          <div class="row-main">
            <div class="row-title-line">
              <span class="row-title">${esc(b.summary)}</span>
              <span class="badge red">Blocker</span>
              <span class="meta-pill">@${esc(b.nick)}</span>
              ${b.channel ? `<button class="ch-link" data-select-room="${esc(b.channel)}">${esc(b.channel)}</button>` : ''}
            </div>
          </div>
          <div class="row-actions">
            <button class="btn btn-subtle btn-xs" data-resolve-blocker="${esc(b.id)}" data-channel="${esc(b.channel)}">Resolve</button>
          </div>
        </div>
      `));
    }

    if (inboxFilter === 'all' || inboxFilter === 'tasks') {
      tasks.forEach((t) => rows.push(`
        <div class="list-row">
          <button class="check-circle" title="Mark done" data-inbox-task-done="${esc(t.id)}" data-channel="${esc(t.channel)}">${ICONS.check}</button>
          <div class="row-main">
            <div class="row-title-line">
              <span class="row-title">${esc(t.title)}</span>
              <span class="badge ${t.status === 'claimed' ? 'amber' : 'accent'}">${esc(t.status)}</span>
              <span class="meta-pill">${esc(t.owner_nick || 'unassigned')}</span>
              ${t.channel ? `<button class="ch-link" data-select-room="${esc(t.channel)}">${esc(t.channel)}</button>` : ''}
            </div>
          </div>
        </div>
      `));
    }

    $('inbox-list').innerHTML = rows.length ? rows.join('') : `
      <div class="empty-state">
        <svg class="ico" style="width:22px;height:22px;color:var(--text-3)" viewBox="0 0 16 16" fill="none"><path d="M3.5 8.5l3 3 6-6.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>
        <div>All clear — nothing waiting on you.</div>
      </div>
    `;
  }

  async function loadStatusAndInbox() {
    const [status, inbox] = await Promise.all([
      api('GET', '/v1/status'),
      api('GET', '/v1/inbox'),
    ]);
    lastInbox = inbox || lastInbox;
    $('health-dot').classList.add('ok');
    $('status-badge').textContent = status.uptime || 'online';

    const gates = lastInbox.pending_gates || [];
    const questions = lastInbox.open_questions || [];
    const blockers = lastInbox.open_blockers || [];
    const tasks = lastInbox.active_tasks || [];
    ahpSessions = lastInbox.ahp_sessions || [];
    if (lastInbox.latest_seq && lastInbox.latest_seq > lastSeq) lastSeq = lastInbox.latest_seq;

    const urgentCount = gates.length + questions.length + blockers.length;
    const totalCount = urgentCount + tasks.length;
    $('cnt-all').textContent = totalCount;
    $('cnt-gates').textContent = gates.length;
    $('cnt-questions').textContent = questions.length;
    $('cnt-blockers').textContent = blockers.length;
    $('cnt-tasks').textContent = tasks.length;
    $('inbox-fleet-meta').textContent = `${status.agents ?? 0} agents · ${ahpSessions.length} AHP`;

    const badgeInbox = $('badge-inbox');
    badgeInbox.textContent = urgentCount;
    badgeInbox.classList.toggle('hidden', urgentCount === 0);
    $('badge-fleet').textContent = ahpSessions.length;

    $('rail-ahp').innerHTML = ahpSessions.length ? ahpSessions.map((s) => `
      <button class="nav-item" data-jump-fleet="${esc(s.id)}" type="button">
        <span class="status-dot ok"></span>
        <span class="flex1" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(s.title || s.nick)}</span>
      </button>
    `).join('') : '<div class="nav-empty">No live sessions</div>';

    renderInboxList();
  }

  async function loadRoomsList() {
    const data = await api('GET', '/v1/channels');
    channels = (data.channels || []).map((c) => (typeof c === 'string' ? c : c.name)).filter(Boolean);
    if (!channels.includes(activeRoom) && channels.length > 0) activeRoom = channels[0];
    $('rail-rooms').innerHTML = channels.map((ch) => `
      <button class="nav-item ${activeView === 'room' && ch === activeRoom ? 'active' : ''}" data-select-room="${esc(ch)}" type="button">
        <span class="nav-hash">#</span>
        <span class="flex1" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(ch.replace(/^#/, ''))}</span>
      </button>
    `).join('') || '<div class="nav-empty">No channels</div>';
  }

  async function loadActiveRoom() {
    if (!activeRoom) return;
    const cleanName = activeRoom.replace(/^#/, '');
    const slug = encodeURIComponent(cleanName);
    $('active-room-title').textContent = cleanName;
    $('room-send-input').placeholder = `Message #${cleanName}`;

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
    const wasNearBottom = stream.scrollHeight - stream.scrollTop - stream.clientHeight < 100;
    const msgs = msgData.messages || [];
    window._roomMsgs = msgs;
    stream.classList.toggle('irc-mode', chatMode === 'irc');

    if (chatMode === 'irc') {
      stream.innerHTML = msgs.length ? msgs.map((m) => {
        const nick = m.nick || 'system';
        return `<div class="irc-line"><span class="irc-ts">${esc((m.at || '').slice(11, 19))}</span><span class="irc-nick" style="color:${avatarColor(nick)}">&lt;${esc(nick)}&gt;</span><span class="irc-text">${esc(m.text || '')}</span></div>`;
      }).join('') : '<div class="empty-state">No messages in #' + esc(cleanName) + ' yet.</div>';
    } else {
      let html = '';
      let prevNick = '';
      let prevTime = 0;
      let prevDay = '';

      msgs.forEach((m, idx) => {
        const nick = m.nick || 'system';
        const tsMs = m.at ? Date.parse(m.at) : 0;
        const day = formatDayLabel(m.at);
        if (day && day !== prevDay) {
          html += `<div class="day-divider">${esc(day)}</div>`;
          prevDay = day;
          prevNick = '';
        }
        const kind = msgKind(m.text || '');
        const grouped = !kind && nick === prevNick && tsMs && prevTime && (tsMs - prevTime) < 5 * 60 * 1000;
        const timeStr = formatTimeShort(m.at);
        const initials = nick.replace(/^mcp-|^ahp-/, '').slice(0, 2);
        const roleTag = nick.startsWith('ahp-') ? 'AHP' : (nick.startsWith('mcp-') ? 'MCP' : '');

        if (grouped) {
          html += `
            <div class="msg-row grouped" data-msg-idx="${idx}">
              <div class="msg-gutter"><span class="msg-hover-ts">${esc(timeStr)}</span></div>
              <div class="msg-content"><div class="msg-text">${renderRichText(m.text || '')}</div></div>
              <div class="msg-hover-bar">
                <button class="hover-act" data-quote-nick="${esc(nick)}" type="button">${ICONS.reply} Reply</button>
                <button class="hover-act" data-task-from="${esc((m.text || '').slice(0, 120))}" type="button">${ICONS.plusTask} Task</button>
                <button class="hover-act" data-copy-msg="${idx}" type="button">${ICONS.copy}</button>
              </div>
            </div>
          `;
        } else {
          html += `
            <div class="msg-row ${kind}" data-msg-idx="${idx}">
              <div class="msg-gutter"><div class="msg-avatar" style="background:${avatarColor(nick)}">${esc(initials)}</div></div>
              <div class="msg-content">
                <div class="msg-meta">
                  <span class="msg-author">${esc(nick)}</span>
                  ${roleTag ? `<span class="msg-role-tag">${roleTag}</span>` : ''}
                  <span class="msg-ts">${esc(timeStr)}</span>
                </div>
                <div class="msg-text">${renderRichText(m.text || '')}</div>
              </div>
              <div class="msg-hover-bar">
                <button class="hover-act" data-quote-nick="${esc(nick)}" type="button">${ICONS.reply} Reply</button>
                <button class="hover-act" data-task-from="${esc((m.text || '').slice(0, 120))}" type="button">${ICONS.plusTask} Task</button>
                <button class="hover-act" data-copy-msg="${idx}" type="button">${ICONS.copy}</button>
              </div>
            </div>
          `;
        }
        prevNick = nick;
        prevTime = tsMs;
      });

      stream.innerHTML = html || `<div class="empty-state">Start the conversation in #${esc(cleanName)}.</div>`;
    }
    if (wasNearBottom) stream.scrollTop = stream.scrollHeight;

    const tasks = briefing.active_tasks || [];
    $('insp-cnt-tasks').textContent = tasks.length;
    $('room-tasks').innerHTML = tasks.length ? tasks.map((t) => `
      <div class="insp-row">
        <button class="check-circle" title="Complete task" data-task-done="${esc(t.id)}" type="button">${ICONS.check}</button>
        <div class="flex1">
          <div class="insp-row-title">${esc(t.title)}</div>
          <div class="insp-row-sub">${esc(t.status)} · ${esc(t.owner_nick || 'unassigned')}</div>
        </div>
      </div>
    `).join('') : '<div class="empty-state-sm">No open tasks in this channel.</div>';

    const arts = briefing.recent_artifacts || [];
    const hnds = briefing.recent_handoffs || [];
    window._roomArtifacts = arts;
    $('insp-cnt-arts').textContent = arts.length + hnds.length;
    $('room-artifacts').innerHTML = [
      ...hnds.map((h) => `
        <div class="insp-row">
          <div class="flex1">
            <div class="insp-row-title">Handoff → @${esc(h.to)}</div>
            <div class="insp-row-sub">${esc(h.summary)}</div>
          </div>
        </div>
      `),
      ...arts.map((a, i) => `
        <div class="insp-row insp-row-click" data-open-artifact="${i}">
          <div class="flex1">
            <div class="insp-row-title">${esc(a.title)}</div>
            <div class="insp-row-sub">${esc(a.kind)} · ${esc(a.ref_url || (a.content || '').slice(0, 70))}</div>
          </div>
        </div>
      `),
    ].join('') || '<div class="empty-state-sm">No artifacts or handoffs yet.</div>';

    const subs = subData.subagents || [];
    $('insp-cnt-members').textContent = users.length;
    $('room-subagents').innerHTML = subs.length ? subs.map((r) => `
      <div class="insp-row">
        <div class="flex1">
          <div class="insp-row-title">${esc(r.parent_session)} → ${esc(r.subagent_name)}</div>
          <div class="insp-row-sub">${esc(r.role)} · ${esc(r.status)} ${r.summary ? '— ' + esc(r.summary) : ''}</div>
        </div>
      </div>
    `).join('') : '<div class="empty-state-sm">No subagents reported.</div>';

    $('room-members').innerHTML = users.length ? users.map((u) => {
      const nick = typeof u === 'string' ? u : u.nick;
      return `
        <div class="insp-row" style="align-items:center">
          <span class="status-dot ok"></span>
          <span class="insp-row-title">${esc(nick)}</span>
        </div>
      `;
    }).join('') : '<div class="empty-state-sm">No members online.</div>';
  }

  async function loadFleet() {
    const [hostsData, sessData, agentsData, subData] = await Promise.all([
      api('GET', '/v1/ahp/hosts').catch(() => ({ hosts: [] })),
      api('GET', '/v1/ahp/sessions').catch(() => ({ sessions: [] })),
      api('GET', '/v1/agents').catch(() => ({ agents: [] })),
      api('GET', '/v1/subagents').catch(() => ({ subagents: [] })),
    ]);
    allAgents = agentsData.agents || [];
    const hosts = hostsData.hosts || [];
    const sessions = sessData.sessions || [];
    const subs = subData.subagents || [];

    $('cnt-fleet-sessions').textContent = sessions.length;
    $('cnt-fleet-subs').textContent = subs.length;
    $('cnt-fleet-hosts').textContent = hosts.length;
    $('cnt-fleet-agents').textContent = allAgents.length;

    $('ahp-sessions-list').innerHTML = sessions.length ? sessions.map((s) => `
      <div class="list-row list-row-col">
        <div class="list-row-top">
          <span class="status-dot ok"></span>
          <div class="row-main">
            <div class="row-title-line">
              <span class="row-title">${esc(s.title || s.nick)}</span>
              <span class="badge ${s.subscribed ? 'green' : 'accent'}">${s.subscribed ? esc(s.channel) : 'unbound'}</span>
              <span class="meta-pill mono">${esc(s.nick)}</span>
            </div>
          </div>
          <button class="btn btn-danger btn-xs" data-session-cancel="${esc(s.id)}" type="button">Cancel Turn</button>
        </div>
        <div class="steer-bar">
          <input class="input input-sm flex1" type="text" placeholder="Steer ${esc(s.nick)}…" data-steer-input="${esc(s.id)}" />
          <button class="btn btn-primary btn-xs" data-steer-send="${esc(s.id)}" type="button">Steer</button>
        </div>
      </div>
    `).join('') : '<div class="empty-state">No AHP sessions attached yet. Click "+ Attach Host" to connect a Hub or agent host.</div>';

    const grouped = {};
    subs.forEach((r) => { (grouped[r.parent_session] = grouped[r.parent_session] || []).push(r); });
    const parents = Object.keys(grouped);
    $('fleet-subagents-list').innerHTML = parents.length ? parents.map((p) => `
      <div class="list-row list-row-col">
        <div class="list-row-top">
          <span class="row-icon accent">${ICONS.task}</span>
          <span class="row-title">${esc(p)}</span>
          <span class="meta-pill">${grouped[p].length} subagent(s)</span>
        </div>
        ${grouped[p].map((c, i) => `
          <div class="tree-branch">
            <span class="tree-glyph">${i === grouped[p].length - 1 ? '└─' : '├─'}</span>
            <strong style="color:var(--text-1)">${esc(c.subagent_name)}</strong>
            <span class="badge">${esc(c.role)}</span>
            <span class="badge ${c.status === 'completed' ? 'green' : (c.status === 'failed' ? 'red' : 'amber')}">${esc(c.status)}</span>
            ${c.channel ? `<button class="ch-link" data-select-room="${esc(c.channel)}">${esc(c.channel)}</button>` : ''}
            ${c.summary ? `<span class="flex1" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">— ${esc(c.summary)}</span>` : ''}
          </div>
        `).join('')}
      </div>
    `).join('') : '<div class="empty-state">No subagent runs reported yet.</div>';

    $('ahp-hosts-list').innerHTML = hosts.length ? hosts.map((h) => `
      <div class="list-row">
        <span class="status-dot ok"></span>
        <div class="row-main">
          <div class="row-title-line">
            <span class="row-title">${esc(h.name || h.id)}</span>
            <span class="badge">AHP ${esc(h.protocol_version)}</span>
            <span class="meta-pill">${h.session_count || 0} session(s)</span>
          </div>
          <div class="row-sub mono">${esc(h.url)}</div>
        </div>
        <div class="row-actions">
          <button class="btn btn-subtle btn-xs" data-host-refresh="${esc(h.id)}" type="button">Refresh</button>
          <button class="btn btn-danger btn-xs" data-host-detach="${esc(h.id)}" type="button">Detach</button>
        </div>
      </div>
    `).join('') : '<div class="empty-state">No AHP hosts attached.</div>';

    renderAgents();
  }

  function renderAgents() {
    const q = ($('agent-filter-input')?.value || '').toLowerCase();
    const list = allAgents.filter((a) => !q || (a.nick || '').toLowerCase().includes(q));
    $('fleet-agents-list').innerHTML = list.slice(0, 100).map((a) => `
      <div class="list-row">
        <span class="status-dot ${a.online ? 'ok' : ''}" style="${a.online ? '' : 'background:var(--text-3)'}"></span>
        <div class="row-main">
          <div class="row-title-line">
            <span class="row-title">${esc(a.nick)}</span>
            <span class="badge ${a.online ? 'green' : (a.revoked ? 'red' : '')}">${a.online ? 'online' : (a.revoked ? 'revoked' : 'offline')}</span>
            <span class="meta-pill">${esc(a.type || 'worker')}</span>
          </div>
          ${(a.channels || []).length ? `<div class="row-sub mono">${a.channels.map(esc).join('  ')}</div>` : ''}
        </div>
        <div class="row-actions">
          ${!a.revoked ? `<button class="btn btn-subtle btn-xs" data-revoke-agent="${esc(a.nick)}" type="button">Revoke</button>` : ''}
          <button class="btn btn-ghost btn-xs" data-delete-agent="${esc(a.nick)}" type="button">Delete</button>
        </div>
      </div>
    `).join('') || '<div class="empty-state">No matching agents.</div>';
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
      <div class="list-row">
        <div class="row-main">
          <div class="row-title-line"><span class="row-title">${esc(k.name || k.id)}</span></div>
          <div class="row-sub mono">${(k.scopes || []).map(esc).join(', ')}</div>
        </div>
        <button class="btn btn-danger btn-xs" data-revoke-key="${esc(k.id)}" type="button">Revoke</button>
      </div>
    `).join('') : '<div class="empty-state-sm">No API keys minted yet.</div>';

    const devs = devsData.devices || [];
    $('settings-devices').innerHTML = devs.length ? devs.map((d) => `
      <div class="list-row">
        <div class="row-main">
          <div class="row-title-line">
            <span class="row-title">${esc(d.platform)} · ${esc(d.id)}</span>
          </div>
          <div class="row-sub">${(d.events || []).map(esc).join(', ')}</div>
        </div>
        <button class="btn btn-danger btn-xs" data-del-device="${esc(d.id)}" type="button">Remove</button>
      </div>
    `).join('') : '<div class="empty-state-sm">No mobile devices registered. Use "Pair Mobile" in the sidebar.</div>';

    const bots = polData.behaviors || [];
    $('settings-bots').innerHTML = bots.length ? bots.map((b) => `
      <div class="list-row">
        <div class="row-main">
          <div class="row-title-line">
            <span class="row-title">${esc(b.name || b.id)}</span>
            ${b.nick ? `<span class="meta-pill mono">@${esc(b.nick)}</span>` : ''}
            <span class="badge ${b.enabled ? 'green' : ''}">${b.enabled ? 'enabled' : 'disabled'}</span>
          </div>
          <div class="row-sub">${esc(b.description || '')}</div>
        </div>
      </div>
    `).join('') : '<div class="empty-state-sm">No bot behaviors configured.</div>';

    const llms = llmData.backends || [];
    $('settings-llms').innerHTML = llms.length ? llms.map((b) => `
      <div class="list-row">
        <div class="row-main">
          <div class="row-title-line">
            <span class="row-title">${esc(b.name || b.backend)}</span>
            <span class="badge">${esc(b.backend)}</span>
          </div>
          <div class="row-sub mono">model: ${esc(b.model || 'default')}</div>
        </div>
      </div>
    `).join('') : '<div class="empty-state-sm">No LLM backends configured (using deterministic briefings).</div>';

    const topoChans = topoData.channels || [];
    $('settings-topology').innerHTML = topoChans.length ? topoChans.map((c) => `
      <div class="list-row">
        <div class="row-main">
          <div class="row-title-line">
            <span class="row-title">${esc(c.name || c.channel)}</span>
            <span class="badge accent">${esc(c.type || 'general')}</span>
          </div>
          ${c.topic ? `<div class="row-sub">${esc(c.topic)}</div>` : ''}
        </div>
      </div>
    `).join('') : '<div class="empty-state-sm">Dynamic channel topology active.</div>';

    const admins = adminsData.admins || [];
    $('settings-admins').innerHTML = admins.length ? admins.map((a) => `
      <div class="list-row"><span class="row-title">${esc(typeof a === 'string' ? a : (a.username || a.name))}</span><span class="badge">admin</span></div>
    `).join('') : '<div class="empty-state-sm">Bearer token auth mode.</div>';

    $('settings-config-yaml').textContent = typeof cfgData.yaml === 'string'
      ? cfgData.yaml
      : JSON.stringify(cfgData, null, 2);
  }

  // Command Palette (Cmd+K with keyboard arrows + Enter)
  function openCmdK() {
    $('cmdk-overlay').classList.remove('hidden');
    $('cmdk-input').value = '';
    cmdkSelected = 0;
    renderCmdK('');
    $('cmdk-input').focus();
  }
  function closeCmdK() { $('cmdk-overlay').classList.add('hidden'); }
  function renderCmdK(q) {
    const query = q.toLowerCase().trim();
    const items = [
      { label: 'Inbox', hint: 'g i', run: () => switchView('inbox') },
      { label: 'Fleet & AHP', hint: 'g f', run: () => switchView('fleet') },
      { label: 'Governance & Keys', hint: 'g s', run: () => switchView('settings') },
      { label: 'Attach AHP Host', hint: 'Action', run: () => { switchView('fleet'); $('ahp-modal-overlay').classList.remove('hidden'); } },
      { label: 'Pair Scuttlebot Mobile', hint: 'Action', run: () => $('btn-pair-mobile').click() },
      { label: `Switch to ${chatMode === 'slack' ? 'IRC' : 'Slack'} mode`, hint: 'Display', run: () => setChatMode(chatMode === 'slack' ? 'irc' : 'slack') },
      { label: 'Generate AI Briefing', hint: 'Action', run: () => { switchView('room', activeRoom); $('btn-ai-briefing').click(); } },
      ...channels.map((ch) => ({ label: ch, hint: 'Channel', run: () => switchView('room', ch) })),
    ].filter((it) => !query || it.label.toLowerCase().includes(query));
    window._cmdkItems = items;
    if (cmdkSelected >= items.length) cmdkSelected = 0;
    $('cmdk-results').innerHTML = items.map((it, idx) => `
      <button class="cmdk-item ${idx === cmdkSelected ? 'selected' : ''}" data-cmdk-idx="${idx}" type="button">
        <span>${esc(it.label)}</span>
        <span class="cmdk-hint">${esc(it.hint)}</span>
      </button>
    `).join('') || '<div class="empty-state-sm">No matching commands</div>';
  }

  document.addEventListener('keydown', (e) => {
    const tag = (e.target && e.target.tagName) || '';
    const typing = tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';

    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      openCmdK();
      return;
    }
    if (e.key === 'Escape') {
      closeCmdK();
      $('pair-overlay').classList.add('hidden');
      $('artifact-overlay').classList.add('hidden');
      $('ahp-modal-overlay').classList.add('hidden');
      return;
    }
    if (!$('cmdk-overlay').classList.contains('hidden')) {
      const items = window._cmdkItems || [];
      if (e.key === 'ArrowDown' && items.length) {
        e.preventDefault();
        cmdkSelected = (cmdkSelected + 1) % items.length;
        renderCmdK($('cmdk-input').value);
      } else if (e.key === 'ArrowUp' && items.length) {
        e.preventDefault();
        cmdkSelected = (cmdkSelected - 1 + items.length) % items.length;
        renderCmdK($('cmdk-input').value);
      } else if (e.key === 'Enter' && items[cmdkSelected]) {
        e.preventDefault();
        const it = items[cmdkSelected];
        closeCmdK();
        it.run();
      }
      return;
    }
    // Linear-style g + key navigation chords
    if (!typing && !e.metaKey && !e.ctrlKey && !e.altKey) {
      const k = e.key.toLowerCase();
      if (pendingChord === 'g') {
        pendingChord = '';
        if (k === 'i') switchView('inbox');
        else if (k === 'f') switchView('fleet');
        else if (k === 's') switchView('settings');
      } else if (k === 'g') {
        pendingChord = 'g';
        setTimeout(() => { pendingChord = ''; }, 900);
      }
    }
  });

  $('btn-cmdk').addEventListener('click', openCmdK);
  $('cmdk-input').addEventListener('input', (e) => { cmdkSelected = 0; renderCmdK(e.target.value); });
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

  // Filter / Section tabs
  document.querySelectorAll('[data-inbox-filter]').forEach((btn) => {
    btn.addEventListener('click', () => {
      inboxFilter = btn.dataset.inboxFilter;
      document.querySelectorAll('[data-inbox-filter]').forEach((b) => b.classList.remove('active'));
      btn.classList.add('active');
      renderInboxList();
    });
  });
  document.querySelectorAll('[data-fleet-tab]').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('[data-fleet-tab]').forEach((b) => b.classList.remove('active'));
      document.querySelectorAll('.fleet-pane').forEach((p) => p.classList.remove('active'));
      btn.classList.add('active');
      $('fleet-pane-' + btn.dataset.fleetTab).classList.add('active');
    });
  });
  document.querySelectorAll('[data-settings-tab]').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('[data-settings-tab]').forEach((b) => b.classList.remove('active'));
      document.querySelectorAll('.settings-pane').forEach((p) => p.classList.remove('active'));
      btn.classList.add('active');
      $('settings-pane-' + btn.dataset.settingsTab).classList.add('active');
    });
  });
  document.querySelectorAll('.insp-tab').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('.insp-tab').forEach((b) => b.classList.remove('active'));
      document.querySelectorAll('.insp-pane').forEach((p) => p.classList.remove('active'));
      btn.classList.add('active');
      $('insp-' + btn.dataset.insp).classList.add('active');
    });
  });

  // Top & Modal actions
  $('btn-refresh').addEventListener('click', async () => { await loadStatusAndInbox(); toast('Synced'); });
  $('btn-fleet-refresh').addEventListener('click', async () => { await loadFleet(); toast('Fleet refreshed'); });
  $('btn-logout').addEventListener('click', () => { token = ''; localStorage.removeItem('scuttlebot_token'); showLogin(); });
  $('btn-toggle-join').addEventListener('click', () => {
    $('room-join-form').classList.toggle('hidden');
    if (!$('room-join-form').classList.contains('hidden')) $('room-join-input').focus();
  });
  $('btn-toggle-inspector').addEventListener('click', () => {
    $('room-inspector').classList.toggle('hidden');
    $('btn-toggle-inspector').classList.toggle('active', !$('room-inspector').classList.contains('hidden'));
  });
  $('btn-close-briefing').addEventListener('click', () => $('ai-briefing-box').classList.add('hidden'));
  $('btn-artifact-close').addEventListener('click', () => $('artifact-overlay').classList.add('hidden'));
  $('btn-open-ahp-modal').addEventListener('click', () => $('ahp-modal-overlay').classList.remove('hidden'));
  $('btn-ahp-modal-close').addEventListener('click', () => $('ahp-modal-overlay').classList.add('hidden'));
  $('btn-ahp-modal-cancel').addEventListener('click', () => $('ahp-modal-overlay').classList.add('hidden'));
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

  // Auto-resize composer textarea + Enter to send
  const composerInput = $('room-send-input');
  composerInput.addEventListener('input', () => {
    composerInput.style.height = 'auto';
    composerInput.style.height = Math.min(composerInput.scrollHeight, 160) + 'px';
  });
  composerInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      $('room-send-form').requestSubmit();
    }
  });
  $('room-send-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    const text = composerInput.value.trim();
    if (!text) return;
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    try {
      await api('POST', `/v1/channels/${slug}/messages`, { text });
      composerInput.value = '';
      composerInput.style.height = 'auto';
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
        <div class="msg-row"><div class="msg-gutter"><div class="msg-avatar" style="background:${avatarColor(m.nick || 's')}">${esc((m.nick || 's').slice(0, 2))}</div></div><div class="msg-content"><div class="msg-meta"><span class="msg-author">${esc(m.nick)}</span></div><div class="msg-text">${renderRichText(m.text)}</div></div></div>
      `).join('') : `<div class="empty-state">No matches for "${esc(q)}".</div>`;
    } catch (err) { toast(err.message); }
  });

  $('btn-ai-briefing').addEventListener('click', async () => {
    const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
    $('ai-briefing-box').classList.remove('hidden');
    $('ai-briefing-source').textContent = 'Oracle Briefing';
    $('ai-briefing-text').textContent = 'Synthesizing channel state…';
    try {
      const data = await api('POST', `/v1/channels/${slug}/summarize`);
      $('ai-briefing-source').textContent = `Oracle Briefing · ${data.source}`;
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
      toast('Task added');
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
      $('ahp-modal-overlay').classList.add('hidden');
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

  // Delegated clicks
  document.addEventListener('click', async (e) => {
    const artRow = e.target.closest('[data-open-artifact]');
    if (artRow) {
      const art = (window._roomArtifacts || [])[Number(artRow.dataset.openArtifact)];
      if (art) {
        $('artifact-modal-title').textContent = `[${art.kind}] ${art.title}`;
        $('artifact-modal-meta').textContent = `${art.nick} · ${art.ref_url || art.id}`;
        $('artifact-modal-body').textContent = art.content || art.ref_url || '(empty)';
        $('artifact-overlay').classList.remove('hidden');
      }
      return;
    }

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
        composerInput.value = composerInput.value ? `${composerInput.value} ${el.dataset.quickMention} ` : `${el.dataset.quickMention}: `;
        composerInput.focus();
      } else if (el.dataset.quoteNick) {
        composerInput.value = `@${el.dataset.quoteNick}: ${composerInput.value}`;
        composerInput.focus();
      } else if (el.dataset.copyMsg !== undefined) {
        const m = (window._roomMsgs || [])[Number(el.dataset.copyMsg)];
        if (m) { await navigator.clipboard.writeText(m.text || ''); toast('Copied message'); }
      } else if (el.dataset.taskFrom) {
        const slug = encodeURIComponent(activeRoom.replace(/^#/, ''));
        await api('POST', `/v1/channels/${slug}/tasks`, { title: el.dataset.taskFrom }, { 'Idempotency-Key': 'tsk-msg-' + Date.now() });
        toast('Task created');
        await Promise.all([loadActiveRoom(), loadStatusAndInbox()]);
      } else if (el.dataset.gateDecide) {
        const approved = el.dataset.approved === 'true';
        await api('POST', `/v1/ahp/gates/${encodeURIComponent(el.dataset.gateDecide)}/decide`, { approved }, { 'Idempotency-Key': 'gate-' + el.dataset.gateDecide + '-' + approved });
        toast(approved ? 'Gate approved' : 'Gate denied');
        await loadStatusAndInbox();
      } else if (el.dataset.answerQ) {
        await api('POST', `/v1/questions/${encodeURIComponent(el.dataset.answerQ)}/answer`, { answer: el.dataset.answerVal }, { 'Idempotency-Key': 'q-' + el.dataset.answerQ });
        toast('Answered');
        await loadStatusAndInbox();
      } else if (el.dataset.answerCustom) {
        const qid = el.dataset.answerCustom;
        const inp = document.querySelector(`[data-q-input="${CSS.escape(qid)}"]`);
        const val = inp ? inp.value.trim() : '';
        if (!val) return;
        await api('POST', `/v1/questions/${encodeURIComponent(qid)}/answer`, { answer: val }, { 'Idempotency-Key': 'q-' + qid });
        toast('Answered');
        await loadStatusAndInbox();
      } else if (el.dataset.resolveBlocker) {
        const slug = encodeURIComponent(el.dataset.channel.replace(/^#/, ''));
        await api('POST', `/v1/channels/${slug}/blockers/${encodeURIComponent(el.dataset.resolveBlocker)}/resolve`, { resolution: 'Resolved via Mission Control' });
        toast('Blocker resolved');
        await loadStatusAndInbox();
      } else if (el.dataset.inboxTaskDone) {
        const slug = encodeURIComponent((el.dataset.channel || activeRoom).replace(/^#/, ''));
        await api('PATCH', `/v1/channels/${slug}/tasks/${encodeURIComponent(el.dataset.inboxTaskDone)}`, { status: 'done' });
        toast('Task completed');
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
