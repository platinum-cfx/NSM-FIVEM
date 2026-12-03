// forum-festive.js — falling snow for the AFX FORUMS ONLY. Loaded exclusively
// by forum.tmpl and forum_topic.tmpl. Lightweight canvas overlay: ~80 flakes,
// DPR-aware, paused when the tab is hidden, and skipped entirely for visitors
// who prefer reduced motion.
(function () {
  'use strict';
  if (window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
  if (document.getElementById('sixm-snow')) return;

  var canvas = document.createElement('canvas');
  canvas.id = 'sixm-snow';
  canvas.setAttribute('aria-hidden', 'true');
  document.body.appendChild(canvas);
  var ctx = canvas.getContext('2d');

  var flakes = [];
  var COUNT = 80;
  var running = true;
  var w = 0, h = 0, dpr = 1;

  function resize() {
    dpr = Math.min(window.devicePixelRatio || 1, 2);
    w = window.innerWidth;
    h = window.innerHeight;
    canvas.width = Math.floor(w * dpr);
    canvas.height = Math.floor(h * dpr);
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  }

  function mk(reset) {
    return {
      x: Math.random() * w,
      y: reset ? -10 - Math.random() * 40 : Math.random() * h,
      r: 1.1 + Math.random() * 2.6,
      vy: 0.45 + Math.random() * 1.15,
      sway: Math.random() * Math.PI * 2,
      swayV: 0.006 + Math.random() * 0.012,
      a: 0.35 + Math.random() * 0.55
    };
  }

  function init() {
    resize();
    flakes = [];
    for (var i = 0; i < COUNT; i++) flakes.push(mk(false));
  }

  function tick() {
    if (!running) return;
    ctx.clearRect(0, 0, w, h);
    for (var i = 0; i < flakes.length; i++) {
      var f = flakes[i];
      f.sway += f.swayV;
      f.x += Math.sin(f.sway) * 0.55;
      f.y += f.vy;
      if (f.y > h + 8 || f.x < -12 || f.x > w + 12) flakes[i] = mk(true);
      ctx.globalAlpha = f.a;
      ctx.fillStyle = '#f4f8ff';
      ctx.beginPath();
      ctx.arc(f.x, f.y, f.r, 0, Math.PI * 2);
      ctx.fill();
    }
    ctx.globalAlpha = 1;
    requestAnimationFrame(tick);
  }

  window.addEventListener('resize', resize);
  document.addEventListener('visibilitychange', function () {
    if (document.hidden) {
      running = false;
    } else if (!running) {
      running = true;
      requestAnimationFrame(tick);
    }
  });

  init();
  requestAnimationFrame(tick);

  // In-app navigation replaces <body>: stop this canvas + its rAF loop so the
  // next page's snow is the only one running (no invisible extra animation).
  if (window.sixmOnSwap) {
    window.sixmOnSwap(function () {
      running = false;
      if (canvas.parentNode) canvas.parentNode.removeChild(canvas);
    });
  }
})();
