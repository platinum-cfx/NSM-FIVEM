/* forum-ux.js — Discourse-style forum behavior for the NSM/AFX forum:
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
        el.className = 'nsm-user-card';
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
          '<div class="uc-meta">Joined ' + esc(d.joinedStr || '') + ' &middot; ' + (d.memberForDays || 0) + ' days</div>' +
          '<div class="uc-actions">' +
            '<a class="uc-primary" href="' + esc(d.profileURL) + '">View profile</a>' +
            '<a href="' + esc(d.profileURL) + '?tab=about">About</a>' +
          '</div>';
        document.body.appendChild(el);
        cardEl = el;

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
  var progMountedFor = null;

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

  function nearestPostLabel() {
    var best = '', bestD = 1e9;
    qsa('[id^="post-"]').forEach(function (el) {
      var r = el.getBoundingClientRect();
      var d = Math.abs(r.top - window.innerHeight * 0.3);
      if (d < bestD) { bestD = d; best = el.id.replace('post-', ''); }
    });
    return best ? 'post #' + best : '';
  }

  function mountProgress() {
    var tid = topicIDFromPath();
    if (!tid || !maxPostNumber()) return;
    if (qs('.nsm-topic-progress')) return;
    var el = document.createElement('div');
    el.className = 'nsm-topic-progress';
    el.innerHTML =
      '<button class="tp-btn" data-tp="top" title="Back to top">&#9650;</button>' +
      '<div class="tp-track">' +
        '<div class="tp-fill"></div>' +
        '<div class="tp-thumb"></div>' +
        '<div class="tp-tip"></div>' +
      '</div>' +
      '<button class="tp-btn" data-tp="bottom" title="Jump to the last post">&#9660;</button>';
    document.body.appendChild(el);

    var track = qs('.tp-track', el), fill = qs('.tp-fill', el),
        thumb = qs('.tp-thumb', el), tip = qs('.tp-tip', el);

    function paint() {
      var p = scrollProgress();
      fill.style.height = (p * 100) + '%';
      thumb.style.top = 'calc(' + (p * 100) + '% - 8px)';
      tip.style.top = (p * 100) + '%';
      tip.textContent = nearestPostLabel();
      track.style.setProperty('--tp-pct', (p * 100) + '%');
    }
    paint();
    window.addEventListener('scroll', paint, { passive: true });

    function seek(clientY) {
      var r = track.getBoundingClientRect();
      var p = Math.min(1, Math.max(0, (clientY - r.top) / r.height));
      var doc = document.documentElement;
      window.scrollTo(0, p * (doc.scrollHeight - window.innerHeight));
    }
    track.addEventListener('mousedown', function (e) {
      track.classList.add('dragging');
      seek(e.clientY);
      function mv(ev) { seek(ev.clientY); }
      function up() {
        track.classList.remove('dragging');
        document.removeEventListener('mousemove', mv);
        document.removeEventListener('mouseup', up);
      }
      document.addEventListener('mousemove', mv);
      document.addEventListener('mouseup', up);
    });
    el.addEventListener('click', function (e) {
      var b = e.target.closest ? e.target.closest('[data-tp]') : null;
      if (!b) return;
      if (b.getAttribute('data-tp') === 'top') window.scrollTo({ top: 0, behavior: 'smooth' });
      else {
        var posts = qsa('[id^="post-"]');
        var last = posts[posts.length - 1];
        if (last) last.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }
    });
    progMountedFor = tid;
  }

  function mountLeftOff() {
    var tid = topicIDFromPath();
    if (!tid) return;
    var max = maxPostNumber();
    if (!max) return;
    var key = 'nsm-topic-read-' + tid;
    var saved = parseInt(localStorage.getItem(key) || '0', 10);
    var host = qs('#reply-control') ? qs('#reply-control').parentNode : null;
    var anchor = qs('.topic-map') || qs('[id^="post-"]');
    if (saved > 0 && saved < max && anchor && !qs('.nsm-leftoff')) {
      var bar = document.createElement('div');
      bar.className = 'nsm-leftoff';
      bar.innerHTML =
        '<span>Continue from where you left off &mdash; <b>post #' + (saved + 1) + '</b> of ' + max + '</span>' +
        '<button type="button">Jump to post #' + (saved + 1) + '</button>';
      (anchor.parentNode || document.body).insertBefore(bar, anchor);
      bar.querySelector('button').addEventListener('click', function () {
        var t = document.getElementById('post-' + (saved + 1));
        if (t) t.scrollIntoView({ behavior: 'smooth', block: 'start' });
      });
    }
    var tick = function () {
      var seen = parseInt(localStorage.getItem(key) || '0', 10);
      qsa('[id^="post-"]').forEach(function (el) {
        var n = parseInt(el.id.replace('post-', ''), 10);
        if (!isNaN(n) && el.getBoundingClientRect().top < window.innerHeight * 0.65 && n > seen) seen = n;
      });
      if (seen > 0) localStorage.setItem(key, String(seen));
    };
    var tmr = null;
    window.addEventListener('scroll', function () {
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
    var src = art.getAttribute('data-quote') || '';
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
      if (form.dataset.nsmAjaxLike) return;
      form.dataset.nsmAjaxLike = '1';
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

  /* ---------------- Profile summary (Discourse-style) ---------------- */
  function mountSummary() {
    var host = qs('[data-profile-summary]');
    if (!host || host.dataset.nsmLoaded) return;
    var username = host.getAttribute('data-profile-summary');
    if (!username) return;
    host.dataset.nsmLoaded = '1';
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
          '<div class="nsm-summary">' +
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
      .catch(function () { host.dataset.nsmLoaded = ''; });
  }

  /* ---------------- One-time delegated bindings ---------------- */
  function bindOnce() {
    document.addEventListener('click', function (e) {
      var t = e.target;
      if (!t || !t.closest) return;
      if (t.closest('.nsm-user-card')) return; // links inside the card navigate normally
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
    closeCard();
    mountProgress();
    mountLeftOff();
    mountSummary();
    wireLikeForms();
  }

  if (window.__nsmForumUX) {
    window.__nsmForumUX.reinit();
  } else {
    window.__nsmForumUX = { reinit: reinit, closeCard: closeCard };
    bindOnce();
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', reinit);
    else reinit();
  }
})();
