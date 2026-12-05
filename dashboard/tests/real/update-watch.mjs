// Watches the REAL control panel's Update page while a database is being
// updated (test/docker TestDockerSelfUpdatePanel, D90). Not part of
// `npm run e2e` (that one runs against the mock).
//
//   node tests/real/update-watch.mjs SIGN-IN-LINK SCREENSHOT-DIR
//
// Signs in with the one-time link, opens /update and prints one JSON line
// each time what the page shows changes: the computers in order, which
// are ticked, the next one and its line. A screenshot of each state goes
// to SCREENSHOT-DIR. It runs until its standard input closes. Playwright's
// own headless Chromium, never the system browser.
import { chromium } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { join } from 'node:path';

const [link, shots] = process.argv.slice(2);
if (!link || !shots) {
  console.error('usage: update-watch.mjs SIGN-IN-LINK SCREENSHOT-DIR');
  process.exit(2);
}
mkdirSync(shots, { recursive: true });

let stop = false;
process.stdin.on('end', () => (stop = true));
process.stdin.on('close', () => (stop = true));
process.stdin.resume();

const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1366, height: 1000 } });
const u = new URL(link);
await page.goto(link);
await page.waitForFunction(() => location.pathname === '/' && location.hash === '', null, { timeout: 30000 });
await page.evaluate(() => {
  history.pushState(null, '', '/update');
  dispatchEvent(new PopStateEvent('popstate'));
});
await page.waitForSelector('.up-list > li', { timeout: 30000 });
console.log(JSON.stringify({ event: 'ready', base: u.origin }));

let last = '';
let n = 0;
while (!stop) {
  const state = await page.evaluate(() => {
    const rows = [...document.querySelectorAll('.up-list > li')].map((li) => ({
      name: li.querySelector('.s-label')?.textContent?.trim() ?? '',
      done: li.classList.contains('done'),
      next: li.classList.contains('active'),
      meta: li.querySelector('.up-meta')?.textContent?.replace(/\s+/g, ' ').trim() ?? '',
    }));
    const line = document.querySelector('.up-list > li.active pre, .up-list > li.active code')?.textContent?.replace(/^\$\s*/, '').trim() ?? '';
    const notices = [...document.querySelectorAll('.up-messages, .notice')].map((e) => e.textContent?.replace(/\s+/g, ' ').trim());
    const all = document.body.innerText.includes('Every computer runs');
    return { rows, line, notices, all, version: (document.querySelector('input.mono') )?.value ?? '' };
  });
  const s = JSON.stringify(state);
  if (s !== last) {
    last = s;
    n++;
    await page.screenshot({ path: join(shots, `real-update-${String(n).padStart(2, '0')}.png`), fullPage: true });
    console.log(JSON.stringify({ event: 'state', n, ...state }));
  }
  await page.waitForTimeout(400);
}
await browser.close();
