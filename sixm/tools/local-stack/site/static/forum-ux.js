/* forum-ux.js — Discourse-style forum behavior for the SIXM/AFX forum:
   user-card popovers (click avatar -> card -> click avatar -> profile),
   the topic scroll navigator + "continue from where you left off",
   quote-into-composer, and AJAX like toggles.
   Loaded by forum/topic/profile/users pages; visually neutral so the
   Christmas skin (forum-festive.css) stays exactly as it is. */
(function () {
  'use strict';

  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  }
  function qs(sel, root) { return (root || document).querySelector(sel); }

  // window listeners registered by the current page instance; reinit() tears
  // them down first so an in-app navigation cannot stack duplicates.
  var cleanups = [];
  function on(target, type, fn, opts) {
    target.addEventListener(type, fn, opts);
    cleanups.push(function () { target.removeEventListener(type, fn, opts); });
  }

  /* ---------------- Presence ("Seen") ---------------- */
  function seenText(ms) {
    if (!ms) return 'not yet';
    var d = Date.now() - ms;
    if (d < 60000) return 'now';
    if (d < 3600000) return Math.floor(d / 60000) + 'm ago';
    if (d < 86400000) return Math.floor(d / 3600000) + 'h ago';
    if (d < 2592000000) return Math.floor(d / 86400000) + 'd ago';
    return new Date(ms).toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' });
  }
  function paintPresence(root) {
    qsa('[data-last-seen]', root || document).forEach(function (el) {
      var ms = parseInt(el.getAttribute('data-last-seen') || '0', 10);
      var txt = el.querySelector('.sixm-presence-text') || el;
      txt.textContent = seenText(ms);
      if (el.classList) el.classList.toggle('is-online', !!ms && Date.now() - ms < 300000);
    });
  }
  function qsa(sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); }

  /* ---------------- User card ---------------- */
  var cardEl = null, cardFor = '';

  function closeCard() {
    if (cardEl && cardEl.parentNode) cardEl.parentNode.removeChild(cardEl);
    cardEl = null; cardFor = '';
  }

  function userFromHref(href) {
    var m = /\/u\/([^\/?#]+)/.exec(href || '');
    return m ? decodeURIComponent(m[1]) : '';
  }

  function showCard(anchor, username) {
    if (cardFor === username && cardEl) { closeCard(); return; }
    closeCard();
    cardFor = username;
    fetch('/api/forum/user-card/' + encodeURIComponent(username), { credentials: 'same-origin' })
      .then(function (r) {
        if (!r.ok) throw new Error('no user');
        return r.json();
      })
      .then(function (d) {
        if (cardFor !== username) return;
        var roleChip = (d.role && d.role !== 'user')
          ? '<span class="uc-role">' + esc(d.role) + '</span>' : '';
        var bio = d.bio ? '<p class="uc-bio">' + esc(d.bio) + '</p>' : '';
        var metaBits = [];
        if (d.location) metaBits.push(esc(d.location));
        if (d.website) metaBits.push(esc(d.website));
        if (d.github) metaBits.push('github.com/' + esc(d.github));
        if (d.discord) metaBits.push(esc(d.discord));
        var meta = metaBits.length
          ? '<div class="uc-meta">' + metaBits.join(' &middot; ') + '</div>' : '';
        var st = d.stats || {};
        var el = document.createElement('div');
        el.className = 'sixm-user-card';
        el.innerHTML =
          '<div class="uc-top">' +
            '<a class="uc-avatar-link" href="' + esc(d.profileURL) + '" title="Open full profile">' +
              '<img class="uc-avatar" src="' + esc(d.avatar) + '" alt="' + esc(d.username) + '">' +
            '</a>' +
            '<div>' +
              '<div class="uc-name"><a href="' + esc(d.profileURL) + '">' + esc(d.displayName) + '</a>' + roleChip + '</div>' +
              '<div class="uc-handle">@' + esc(d.username) + '</div>' +
              '<div class="uc-title">' + esc(d.title || '') + '</div>' +
            '</div>' +
          '</div>' + bio + meta +
          '<div class="uc-stats">' +
            '<div class="uc-stat"><b>' + (st.posts || 0) + '</b><span>Posts</span></div>' +
            '<div class="uc-stat"><b>' + (st.topics || 0) + '</b><span>Topics</span></div>' +
            '<div class="uc-stat"><b>' + (st.likesReceived || 0) + '</b><span>Likes</span></div>' +
          '</div>' +
          '<div class="uc-meta"><span class="sixm-presence' + (d.online ? ' is-online' : '') + '" data-last-seen="' + (d.lastSeen || 0) + '">' +
            '<span class="sixm-presence-dot"></span><span class="sixm-presence-text">' + esc(d.lastSeenStr || 'now') + '</span></span>' +
            ' &middot; joined ' + esc(d.joinedStr || '') + ' &middot; ' + (d.memberForDays || 0) + ' days</div>' +
          '<div class="uc-actions">' +
            '<a class="uc-primary" href="' + esc(d.profileURL) + '">View profile</a>' +
            '<a href="' + esc(d.profileURL) + '?tab=about">About</a>' +
          '</div>';
        document.body.appendChild(el);
        cardEl = el;
        paintPresence(el);

        var r = anchor.getBoundingClientRect();
        var w = 320, h = el.offsetHeight;
        var left = Math.min(Math.max(12, r.left), window.innerWidth - w - 12);
        var top = r.bottom + 10;
        if (top + h > window.innerHeight - 12) top = Math.max(12, r.top - h - 10);
        el.style.left = left + 'px';
        el.style.top = top + 'px';
      })
      .catch(closeCard);
  }

  /* ---------------- Topic scroll navigator + left-off ---------------- */

  function topicIDFromPath() {
    var m = /\/forum\/t\/(\d+)/.exec(location.pathname);
    return m ? m[1] : '';
  }

  function maxPostNumber() {
    var max = 0;
    qsa('[id^="post-"]').forEach(function (el) {
      var n = parseInt((el.id || '').replace('post-', ''), 10);
      if (!isNaN(n) && n > max) max = n;
    });
    return max;
  }

  function scrollProgress() {
    var doc = document.documentElement;
    var span = (doc.scrollHeight - window.innerHeight);
    return span <= 0 ? 1 : Math.min(1, Math.max(0, window.scrollY / span));
  }

  function currentPost() {
    var best = null, bestD = 1e9;
    qsa('[id^="post-"]').forEach(function (el) {
      var r = el.getBoundingClientRect();
      var d = Math.abs(r.top - window.innerHeight * 0.3);
      if (d < bestD) {
        bestD = d;
        var dateEl = el.querySelector('.post-date');
        best = {
          n: parseInt((el.id || '').replace('post-', ''), 10),
          date: dateEl ? (dateEl.textContent || '').trim() : '',
          el: el
        };
      }
    });
    return best;
  }

  // Make the page's own Discourse timeline scrubber live: the handle tracks the
  // scroll position, "x / N" follows the current post, and the rail seeks.
  function wireTimeline() {
    var area = qs('.timeline-scrollarea');
    if (!area || !area.offsetParent) return false; // absent or hidden (mobile)
    var handle = qs('.timeline-handle', area);
    if (!handle) return false;
    var pads = qsa('.timeline-padding', area);
    var repliesEl = qs('.timeline-replies', area);
    var agoEl = qs('.timeline-ago', area);

    var H = Math.max(170, Math.min(430, Math.round(window.innerHeight * 0.45)));
    area.style.height = H + 'px';
    area.style.cursor = 'pointer';

    function paint() {
      var p = scrollProgress();
      var hh = handle.offsetHeight || 56;
      var span = Math.max(24, H - hh);
      if (pads[0]) pads[0].style.height = Math.round(p * span) + 'px';
      if (pads[1]) pads[1].style.height = Math.round((1 - p) * span) + 'px';
      var cur = currentPost();
      var total = maxPostNumber();
      if (repliesEl && cur) repliesEl.textContent = cur.n + ' / ' + total;
      if (agoEl && cur && cur.date) agoEl.textContent = cur.date;
    }

    function seek(clientY) {
      var r = area.getBoundingClientRect();
      var p = Math.min(1, Math.max(0, (clientY - r.top) / r.height));
      window.scrollTo(0, p * (document.documentElement.scrollHeight - window.innerHeight));
    }

    area.addEventListener('mousedown', function (e) {
      e.preventDefault();
      seek(e.clientY);
      function mv(ev) { seek(ev.clientY); }
      function up() {
        document.removeEventListener('mousemove', mv);
        document.removeEventListener('mouseup', up);
      }
      document.addEventListener('mousemove', mv);
      document.addEventListener('mouseup', up);
    });

    paint();
    on(window, 'scroll', paint, { passive: true });
    on(window, 'resize', paint);
    return true;
  }

  // Mobile fallback: the timeline rail is hidden under 980px, so show a slim
  // floating progress pill instead.
  function mountFloating() {
    if (qs('.sixm-topic-progress')) return;
    var el = document.createElement('div');
    el.className = 'sixm-topic-progress';
    el.innerHTML =
      '<div class="tp-track">' +
        '<div class="tp-fill"></div>' +
        '<div class="tp-thumb"></div>' +
        '<div class="tp-tip"></div>' +
      '</div>';
    document.body.appendChild(el);
    var fill = qs('.tp-fill', el), thumb = qs('.tp-thumb', el), tip = qs('.tp-tip', el),
        track = qs('.tp-track', el);

    function paint() {
      var p = scrollProgress();
      fill.style.height = (p * 100) + '%';
      thumb.style.top = 'calc(' + (p * 100) + '% - 8px)';
      tip.style.top = (p * 100) + '%';
      var cur = currentPost();
      tip.textContent = cur ? '#' + cur.n + ' / ' + maxPostNumber() : '';
      track.style.setProperty('--tp-pct', (p * 100) + '%');
    }
    paint();
    on(window, 'scroll', paint, { passive: true });
    track.addEventListener('mousedown', function (e) {
      var r = track.getBoundingClientRect();
      var p = Math.min(1, Math.max(0, (e.clientY - r.top) / r.height));
      window.scrollTo(0, p * (document.documentElement.scrollHeight - window.innerHeight));
    });
  }

  function mountProgress() {
    var tid = topicIDFromPath();
    if (!tid || !maxPostNumber()) return;
    if (wireTimeline()) return;
    mountFloating();
  }

  function mountLeftOff() {
    var tid = topicIDFromPath();
    if (!tid) return;
    var max = maxPostNumber();
    if (!max) return;
    var key = 'sixm-topic-read-' + tid;
    var saved = parseInt(localStorage.getItem(key) || '0', 10);
    var host = qs('#reply-control') ? qs('#reply-control').parentNode : null;
    var anchor = qs('.topic-map') || qs('[id^="post-"]');
    var bar = null;
    function paintBar(seen) {
      // Live position: the bar always names the next unread post.
      if (!bar || !bar.parentNode) return;
      var next = seen + 1;
      var span = bar.querySelector('span');
      var btn = bar.querySelector('button');
      if (span) span.innerHTML = 'Continue from where you left off &mdash; <b>post #' + next + '</b> of ' + max;
      if (btn) btn.textContent = 'Jump to post #' + next;
      bar.dataset.next = next;
    }
    if (saved > 0 && saved < max && anchor && !qs('.sixm-leftoff')) {
      bar = document.createElement('div');
      bar.className = 'sixm-leftoff';
      bar.innerHTML =
        '<span>Continue from where you left off &mdash; <b>post #' + (saved + 1) + '</b> of ' + max + '</span>' +
        '<button type="button">Jump to post #' + (saved + 1) + '</button>';
      bar.dataset.next = saved + 1;
      (anchor.parentNode || document.body).insertBefore(bar, anchor);
      bar.querySelector('button').addEventListener('click', function () {
        var next = parseInt(bar.dataset.next || '1', 10);
        var t = document.getElementById('post-' + next);
        if (t) t.scrollIntoView({ behavior: 'smooth', block: 'start' });
        // Once jumped, the bar has done its job — take it away.
        bar.remove();
        bar = null;
      });
    }
    var tick = function () {
      var seen = parseInt(localStorage.getItem(key) || '0', 10);
      qsa('[id^="post-"]').forEach(function (el) {
        var n = parseInt(el.id.replace('post-', ''), 10);
        if (!isNaN(n) && el.getBoundingClientRect().top < window.innerHeight * 0.65 && n > seen) seen = n;
      });
      if (seen > 0) localStorage.setItem(key, String(seen));
      paintBar(seen);
    };
    var tmr = null;
    on(window, 'scroll', function () {
      if (tmr) return;
      tmr = setTimeout(function () { tmr = null; tick(); }, 400);
    }, { passive: true });
    tick();
  }

  /* ---------------- Quote + AJAX like ---------------- */
  function quotePost(art) {
    var ta = document.getElementById('reply-textarea');
    if (!ta) return;
    var user = userFromHref((qs('.names a', art) || {}).href || '');
    var num = (art.id || '').replace('post-', '');
    var srcEl = art.hasAttribute('data-quote') ? art : art.querySelector('[data-quote]');
    var src = (srcEl && srcEl.getAttribute('data-quote')) || '';
    var lines = src.split('\n').slice(0, 8).map(function (l) { return '> ' + l; }).join('\n');
    var block = '**@' + user + '** wrote (#' + num + '):\n' + lines + '\n\n';
    if (ta.value.trim()) ta.value = ta.value.replace(/\s*$/, '') + '\n\n' + block;
    else ta.value = block;
    ta.focus();
    ta.setSelectionRange(ta.value.length, ta.value.length);
    ta.scrollIntoView({ behavior: 'smooth', block: 'center' });
  }

  function wireLikeForms() {
    qsa('form[action*="/like/"]').forEach(function (form) {
      if (form.dataset.sixmAjaxLike) return;
      form.dataset.sixmAjaxLike = '1';
      form.addEventListener('submit', function (e) {
        e.preventDefault();
        var btn = qs('button.toggle-like', form);
        var countEl = qs('.like-count', form);
        var svg = qs('svg', form);
        fetch(form.getAttribute('action'), { method: 'POST', credentials: 'same-origin' })
          .then(function (r) {
            if (!r.ok) throw new Error('like failed');
            var has = btn.classList.toggle('has-like');
            if (svg) svg.setAttribute('fill', has ? '#fa6c8d' : 'none');
            var n = parseInt((countEl && countEl.textContent) || '0', 10) + (has ? 1 : -1);
            if (countEl) {
              if (n > 0) { countEl.textContent = String(n); countEl.style.display = ''; }
              else if (countEl) countEl.style.display = 'none';
            } else if (n > 0) {
              var s = document.createElement('span');
              s.className = 'like-count';
              s.textContent = String(n);
              form.insertBefore(s, btn.firstChild);
            }
            btn.classList.add('bump');
            setTimeout(function () { btn.classList.remove('bump'); }, 180);
          })
          .catch(function () { form.submit(); });
      });
    });
  }

  /* ---------------- Ctrl+Enter to post (Discourse shortcut) ---------------- */
  function wireComposerShortcuts() {
    qsa('textarea#reply-textarea, textarea.d-textarea').forEach(function (ta) {
      if (ta.dataset.sixmCtrlEnter) return;
      ta.dataset.sixmCtrlEnter = '1';
      ta.addEventListener('keydown', function (e) {
        if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
          var form = ta.closest('form');
          if (!form) return;
          e.preventDefault();
          if (form.requestSubmit) form.requestSubmit();
          else form.submit();
        }
      });
    });
  }

  /* ---------------- Profile summary (Discourse-style) ---------------- */
  function mountSummary() {
    var host = qs('[data-profile-summary]');
    if (!host || host.dataset.sixmLoaded) return;
    var username = host.getAttribute('data-profile-summary');
    if (!username) return;
    host.dataset.sixmLoaded = '1';
    fetch('/api/forum/user-card/' + encodeURIComponent(username), { credentials: 'same-origin' })
      .then(function (r) { if (!r.ok) throw new Error('no user'); return r.json(); })
      .then(function (d) {
        var st = d.stats || {};
        function li(p) {
          return '<li><a href="/forum/t/' + p.topicId + '#post-' + p.postNumber + '">' + esc(p.topicTitle) + '</a>' +
            '<span class="ns-sub">#' + p.postNumber + ' &middot; ' + esc(p.createdStr) + ' &middot; ' + p.likes + ' likes</span></li>';
        }
        function tli(t) {
          return '<li><a href="/forum/t/' + t.id + '">' + esc(t.title) + '</a>' +
            '<span class="ns-sub">' + t.replies + ' replies &middot; ' + t.views + ' views &middot; ' + t.likes + ' likes</span></li>';
        }
        host.innerHTML =
          '<div class="sixm-summary">' +
            '<h3>Community summary</h3>' +
            '<div class="ns-tiles">' +
              '<div class="ns-tile"><b>' + (st.posts || 0) + '</b><span>Posts</span></div>' +
              '<div class="ns-tile"><b>' + (st.topics || 0) + '</b><span>Topics</span></div>' +
              '<div class="ns-tile"><b>' + (st.likesReceived || 0) + '</b><span>Likes received</span></div>' +
              '<div class="ns-tile"><b>' + (st.likesGiven || 0) + '</b><span>Likes given</span></div>' +
              '<div class="ns-tile"><b>' + (d.memberForDays || 0) + '</b><span>Days as member</span></div>' +
            '</div>' +
            '<div class="ns-cols">' +
              '<div><h3>Recent posts</h3><ul class="ns-list">' +
                ((d.recentPosts && d.recentPosts.length) ? d.recentPosts.map(li).join('') : '<li class="ns-empty">No posts yet.</li>') +
              '</ul></div>' +
              '<div><h3>Top topics</h3><ul class="ns-list">' +
                ((d.topTopics && d.topTopics.length) ? d.topTopics.map(tli).join('') : '<li class="ns-empty">No topics yet.</li>') +
              '</ul></div>' +
            '</div>' +
          '</div>';
      })
      .catch(function () { host.dataset.sixmLoaded = ''; });
  }

  /* ---------------- One-time delegated bindings ---------------- */
  function bindOnce() {
    document.addEventListener('click', function (e) {
      var t = e.target;
      if (!t || !t.closest) return;
      if (t.closest('.sixm-user-card')) return; // links inside the card navigate normally
      var trig = t.closest('.trigger-user-card');
      if (!trig) return;
      if (e.ctrlKey || e.metaKey || e.shiftKey || e.altKey || e.button !== 0) return;
      var link = trig.matches && trig.matches('a[href^="/u/"]') ? trig : qs('a[href^="/u/"]', trig);
      if (!link) return;
      var name = userFromHref(link.getAttribute('href'));
      if (!name) return;
      e.preventDefault();
      showCard(trig, name);
    });
    document.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') closeCard();
    });
    document.addEventListener('mousedown', function (e) {
      if (cardEl && !cardEl.contains(e.target) && !(e.target.closest && e.target.closest('.trigger-user-card'))) closeCard();
    });
    window.addEventListener('scroll', function () { if (cardEl) closeCard(); }, { passive: true });

    document.addEventListener('click', function (e) {
      var t = e.target;
      if (!t || !t.closest) return;
      var q = t.closest('.post-action-quote');
      if (q) {
        var art = q.closest('.topic-post') || q.closest('[id^="post-"]') || q.closest('article');
        if (art) quotePost(art);
        return;
      }
    });
  }

  function reinit() {
    for (var i = 0; i < cleanups.length; i++) { try { cleanups[i](); } catch (e) {} }
    cleanups = [];
    closeCard();
    mountProgress();
    mountLeftOff();
    mountSummary();
    wireLikeForms();
    wireComposerShortcuts();
    paintPresence();
    var presenceTick = setInterval(function () { paintPresence(); }, 20000);
    cleanups.push(function () { clearInterval(presenceTick); });
  }

  if (window.__sixmForumUX) {
    window.__sixmForumUX.reinit();
  } else {
    window.__sixmForumUX = { reinit: reinit, closeCard: closeCard };
    bindOnce();
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', reinit);
    else reinit();
  }
})();

// ============================================================================
// Header notification bell: dropdown of recent notifications (no navigation).
// ============================================================================
(function () {
  'use strict';
  function initBell() {
    var btn = document.getElementById('sixm-bell-btn');
    var dd = document.getElementById('sixm-bell-dropdown');
    var list = document.getElementById('sixm-bell-list');
    if (!btn || !dd || !list) return;
    function close() { dd.hidden = true; btn.setAttribute('aria-expanded', 'false'); }
    function esc(s) {
      return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
        return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
      });
    }
    function render(items) {
      if (!items.length) {
        list.innerHTML = '<div class="sixm-bell-empty">No notifications yet.</div>';
        return;
      }
      list.innerHTML = items.slice(0, 12).map(function (n) {
        var href = n.url || '#';
        return '<a class="sixm-bell-item' + (n.unread ? ' unread' : '') + '" href="' + esc(href) + '">' +
          '<span class="t">' + esc(n.title || 'Notification') + '</span>' +
          (n.excerpt ? '<span class="e">' + esc(n.excerpt) + '</span>' : '') +
          '</a>';
      }).join('');
    }
    function load() {
      list.innerHTML = '<div class="sixm-bell-empty">Loading…</div>';
      fetch('/api/notifications', { cache: 'no-store' })
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(function (d) { render(d && d.notifications ? d.notifications : []); })
        .catch(function () { list.innerHTML = '<div class="sixm-bell-empty">Could not load notifications.</div>'; });
    }
    btn.addEventListener('click', function (e) {
      e.stopPropagation();
      var opening = dd.hidden;
      if (opening) { load(); dd.hidden = false; btn.setAttribute('aria-expanded', 'true'); }
      else close();
    });
    dd.addEventListener('click', function (e) { e.stopPropagation(); });
    document.addEventListener('click', close);
    document.addEventListener('keydown', function (e) { if (e.key === 'Escape') close(); });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', initBell);
  else initBell();
  // Re-init after SPA swaps (the header is re-rendered).
  window.sixmOnSwap && window.sixmOnSwap(function () { initBell(); });
})();

// ============================================================================
// Topic watch bell: AJAX toggle so the page never reloads.
// ============================================================================
(function () {
  'use strict';
  function initWatch() {
    var form = document.querySelector('.sixm-watch-form');
    if (!form) return;
    var btn = form.querySelector('.sixm-watch-btn');
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      fetch(form.action, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'fetch' },
        body: '{}'
      })
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(function (d) {
          if (!d) return;
          var watching = !!d.watching;
          btn.classList.toggle('watching', watching);
          btn.setAttribute('aria-pressed', watching ? 'true' : 'false');
          btn.title = watching ? 'Watching this topic — click to stop' : 'Watch this topic for notifications';
          var svg = btn.querySelector('svg');
          if (svg) svg.setAttribute('fill', watching ? 'currentColor' : 'none');
        })
        .catch(function () { form.submit(); });
    });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', initWatch);
  else initWatch();
  window.sixmOnSwap && window.sixmOnSwap(initWatch);
})();
