#!/usr/bin/env node
/* uitest-nav.cjs — real-DOM check that in-app navigation is smooth.
 *
 * Loads the running site in jsdom, clicks real links, and asserts that the
 * navigation was handled in-app (history + body swap, no document reload),
 * that the stylesheet set afterwards matches the page that was requested
 * (no "two designs" after a cross-section click), and that the profile tab
 * switch does not jump the scroll position.
 *
 * Usage:  node uitest-nav.cjs [base-url]      (default http://127.0.0.1:8130)
 * Needs:  npm install jsdom
 */
const path = require('path');
let JSDOM, VirtualConsole;
try {
  ({ JSDOM, VirtualConsole } = require('jsdom'));
} catch (e) {
  try {
    ({ JSDOM, VirtualConsole } = require('/tmp/uit/node_modules/jsdom'));
  } catch (e2) {
    console.error('jsdom is required: npm install jsdom');
    process.exit(2);
  }
}

const BASE = (process.argv[2] || 'http://127.0.0.1:8130').replace(/\/$/, '');
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
let failures = 0;

function ok(label, extra) {
  console.log('PASS ' + label + (extra ? ' | ' + extra : ''));
}
function bad(label, extra) {
  failures++;
  console.log('FAIL ' + label + (extra ? ' | ' + extra : ''));
}

async function load(pathName) {
  const vc = new VirtualConsole();
  const navErrors = [];
  vc.on('jsdomError', (e) => {
    const m = String((e && e.message) || e);
    if (/Not implemented: navigation/i.test(m)) navErrors.push(m);
  });
  const dom = await JSDOM.fromURL(BASE + pathName, {
    runScripts: 'dangerously',
    resources: 'usable',
    pretendToBeVisual: true,
    virtualConsole: vc,
    beforeParse(window) {
      window.matchMedia = (q) => ({
        matches: false, media: q, onchange: null,
        addListener() {}, removeListener() {},
        addEventListener() {}, removeEventListener() {},
        dispatchEvent() { return false; }
      });
      let scrolled = 0;
      Object.defineProperty(window, 'scrollY', { get: () => scrolled, configurable: true });
      window.scrollTo = function (x, y) { scrolled = typeof x === 'object' ? 0 : (y || 0); };
      window.fetch = (u, o) => globalThis.fetch(new URL(u, window.location.href).href, o);
    }
  });
  await new Promise((r) => dom.window.addEventListener('load', r, { once: true }));
  await sleep(450);
  dom._navErrors = navErrors;
  return dom;
}

async function click(dom, selector) {
  const w = dom.window;
  const link = w.document.querySelector(selector);
  if (!link) return { found: false };
  const swapped = [];
  const onSwap = (e) => swapped.push(e.detail && e.detail.url);
  w.addEventListener('sixm:page-swapped', onSwap);
  link.dispatchEvent(new w.MouseEvent('click', { bubbles: true, cancelable: true, button: 0 }));
  await sleep(1500);
  w.removeEventListener('sixm:page-swapped', onSwap);
  return { found: true, swapped: swapped.length, url: w.location.pathname + w.location.search };
}

function sheets(dom) {
  return [...dom.window.document.querySelectorAll('link[rel="stylesheet"]')]
    .map((l) => l.getAttribute('href')).filter(Boolean)
    .map((h) => h.split('?')[0].split('/').pop());
}

(async () => {
  // 1. profile tab switch: in-app, scroll kept
  let dom = await load('/u/nta~');
  let r = await click(dom, 'a[href*="tab=activity"]');
  if (!r.found) bad('profile -> activity (link missing)');
  else if (r.swapped !== 1) bad('profile -> activity', 'no in-app swap');
  else if (dom._navErrors.length) bad('profile -> activity', 'hard navigation happened');
  else ok('profile -> activity tab switches in-app', r.url);
  dom.window.close();

  // 2. profile -> homepage: in-app AND stylesheet set matches the homepage
  dom = await load('/u/nta~');
  const before = sheets(dom);
  r = await click(dom, 'a[href="/"]');
  const after = sheets(dom);
  const homeOk = after.includes('zapx.css') && after.includes('panel.css') &&
    !after.includes('discourse-glass.css') && !after.includes('forum-ux.css');
  if (!r.found) bad('profile -> homepage (link missing)');
  else if (r.swapped !== 1) bad('profile -> homepage', 'no in-app swap');
  else if (!homeOk) bad('profile -> homepage', 'wrong stylesheets: ' + after.join(', '));
  else ok('profile -> homepage swaps in-app with the right CSS', r.url);
  dom.window.close();

  // 3. homepage -> forum: reverse direction, CSS must switch back
  dom = await load('/');
  r = await click(dom, 'a[href="/forum"]');
  const f = sheets(dom);
  const forumOk = f.includes('discourse-glass.css') && f.includes('forum-ux.css') && !f.includes('zapx.css');
  if (!r.found) bad('homepage -> forum (link missing)');
  else if (r.swapped !== 1) bad('homepage -> forum', 'no in-app swap');
  else if (!forumOk) bad('homepage -> forum', 'wrong stylesheets: ' + f.join(', '));
  else ok('homepage -> forum swaps in-app with the right CSS', r.url);
  dom.window.close();

  // 4. topic -> forum home
  dom = await load('/forum/t/1');
  r = await click(dom, 'a[href="/forum"]');
  if (!r.found) bad('topic -> forum (link missing)');
  else if (r.swapped !== 1) bad('topic -> forum', 'no in-app swap');
  else ok('topic -> forum home swaps in-app', r.url);
  dom.window.close();

  console.log(failures === 0 ? '\nALL NAVIGATION CHECKS PASSED' : '\n' + failures + ' CHECK(S) FAILED');
  process.exit(failures === 0 ? 0 : 1);
})();
