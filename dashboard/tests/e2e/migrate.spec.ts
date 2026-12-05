// Move a database in (§13a, D72): the one-time move, the live copy and its
// switch, cancel, the refusals (bad password, unreachable, newer version,
// missing extension, live copy not on this computer), resume after a
// reload, the witness, and every state in light/dark at three widths with
// axe. The connection string's password must never reach the address bar
// or browser storage.
import { expect, test, type Page } from '@playwright/test';
import { axe, go, noOverflow, scenario, setTheme, shot, signIn, THEMES, watchConsole, WIDTHS } from './helpers';

const PW = 'Pw-9xQ2-secret';
const SRC = (db = 'shop', host = 'db.example.com', pw = PW) => `postgresql://postgres:${pw}@${host}:5432/${db}?sslmode=require`;

test.beforeEach(async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
});

async function open(page: Page, id = 'two-healthy'): Promise<void> {
  await scenario(page.request, id);
  await signIn(page, '/move-in');
  await expect(page.getByRole('heading', { level: 1, name: 'Move a database in' })).toBeVisible();
}

async function paste(page: Page, s: string): Promise<void> {
  await page.getByLabel('Connection string of the old database').fill(s);
}

async function checkIt(page: Page, s: string): Promise<void> {
  await paste(page, s);
  await page.getByRole('button', { name: 'Check it' }).click();
}

/** The password is nowhere the browser keeps things. */
async function noSecretKept(page: Page, secret = PW): Promise<void> {
  const kept = await page.evaluate(() => {
    const all: string[] = [location.href, document.cookie, JSON.stringify(history.state)];
    for (const st of [localStorage, sessionStorage]) for (let i = 0; i < st.length; i++) all.push(st.key(i) ?? '', st.getItem(st.key(i) ?? '') ?? '');
    return all.join('\n');
  });
  expect(kept).not.toContain(secret);
}

async function matrix(page: Page, name: string, ready: () => Promise<void>, reset?: () => Promise<void>): Promise<void> {
  for (const theme of THEMES) {
    await setTheme(page, theme);
    if (reset) await reset();
    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.reload();
    await ready();
    await axe(page, `${name} ${theme}`);
    for (const w of WIDTHS) {
      await page.setViewportSize({ width: w, height: w < 500 ? 800 : 1000 });
      await noOverflow(page, `${name} ${w} ${theme}`);
      await shot(page, `migrate-${name}-${w}-${theme}`);
    }
  }
  await page.setViewportSize({ width: 1440, height: 1000 });
}

test('one-time move: paste, check, copy once, done, change the app', async ({ page }) => {
  const problems = watchConsole(page);
  const bodies: string[] = [];
  page.on('request', (r) => {
    if (r.url().includes('/v1/')) {
      expect(r.url()).not.toContain(PW);
      if (r.method() === 'POST') bodies.push(new URL(r.url()).pathname);
    }
  });
  await open(page);
  await expect(page.getByRole('link', { name: 'Move a database in' })).toHaveAttribute('aria-current', 'page');
  await paste(page, SRC());
  await expect(page.getByText('postgresql://postgres:••••@db.example.com:5432/shop?sslmode=require')).toBeVisible();
  await page.getByText('Where do I find it?').click();
  await page.getByRole('tab', { name: 'Neon' }).click();
  await expect(page.getByText(/Turn off "Pooled connection"/)).toBeVisible();
  await page.getByRole('tab', { name: 'Supabase' }).click();
  await expect(page.getByText(/not the pooler on port 6543/)).toBeVisible();
  await page.getByRole('button', { name: 'Check it' }).click();
  await expect(page.getByRole('heading', { name: 'Ready to move' })).toBeVisible();
  await expect(page.getByText('PostgreSQL 16.4 at db.example.com:5432, database shop')).toBeVisible();
  await expect(page.getByText(/Users, roles and permissions of the old server/)).toBeVisible();
  await expect(page.getByText(/extension pg_stat_statements/)).toBeVisible();
  const once = page.getByRole('radio', { name: /^Copy once \(app paused\)/ });
  await expect(once).toBeChecked();
  await expect(page.locator('label.choice', { has: once })).toContainText('Recommended');
  await expect(page.locator('label.choice', { has: once })).toContainText('Your database is small (50.0 MB)');
  // The textarea is gone after the check; only the masked string is shown.
  await expect(page.getByLabel('Connection string of the old database')).toHaveCount(0);
  await expect(page.locator('body')).not.toContainText(PW);
  await page.getByRole('button', { name: 'Start the move' }).click();
  await expect(page.getByRole('heading', { name: 'Moving your database in…' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Cancel' })).toBeVisible();
  await expect(page.getByText('Cancel leaves nothing behind.')).toBeVisible();
  await expect(page.getByRole('progressbar')).toBeVisible({ timeout: 10_000 });
  await expect(page.getByRole('heading', { name: 'Your database is in CoyoteDB' })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByText('120,000')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Change your app to use this' })).toBeVisible();
  await expect(page.getByText('Change your app to use this connection string, then start it again.')).toBeVisible();
  const cs = page.locator('.code pre');
  await expect(cs).toContainText('postgresql://app:');
  await expect(cs).toContainText('target_session_attrs=read-write');
  await expect(page.getByText('Every address is listed, so your app keeps working when one computer stops.')).toBeVisible();
  await page.getByRole('button', { name: /Show password/ }).click();
  await expect(page.getByRole('button', { name: /Hide password/ })).toBeVisible();
  await expect(cs).not.toContainText('YOUR_PASSWORD');
  expect(bodies).toEqual(expect.arrayContaining(['/v1/migrate/check', '/v1/migrate', '/v1/connection/reveal']));
  await noSecretKept(page);
  await expect(page.locator('body')).not.toContainText(PW);
  // The activity log says it, without the password.
  await go(page, '/activity');
  await expect(page.getByText(/was moved in from db.example.com:5432, database shop/)).toBeVisible();
  await expect(page.locator('body')).not.toContainText(PW);
  // Moving again finds the database is no longer empty: replace, with the typed name.
  await go(page, '/move-in');
  await page.getByRole('button', { name: 'Move another database' }).click();
  await checkIt(page, SRC());
  await expect(page.getByText(/Database app on the cluster is not empty/)).toBeVisible();
  await page.getByLabel(/Replace what is there/).check();
  await expect(page.getByRole('heading', { name: 'Ready to move' })).toBeVisible();
  await page.getByRole('button', { name: 'Start the move' }).click();
  const dlg = page.getByRole('dialog', { name: 'Replace what is in app?' });
  await expect(dlg.getByRole('button', { name: 'Replace and move in' })).toBeDisabled();
  await dlg.getByLabel(/Type/).fill('app');
  await dlg.getByRole('button', { name: 'Replace and move in' }).click();
  await expect(page.getByRole('heading', { name: 'Moving your database in…' })).toBeVisible();
  expect(problems).toEqual([]);
});

test('live copy: keep in sync, then switch with the app stopped', async ({ page }) => {
  const problems = watchConsole(page);
  await open(page);
  await checkIt(page, SRC('big'));
  await expect(page.getByRole('heading', { name: 'Ready to move' })).toBeVisible();
  const live = page.getByRole('radio', {
    name: /^Keep in sync, switch when ready/,
  });
  await expect(live).toBeChecked();
  await expect(page.locator('label.choice', { has: live })).toContainText('Recommended');
  await expect(page.locator('label.choice', { has: live })).toContainText("Changes to tables' definitions");
  await page.getByRole('button', { name: 'Start the live copy' }).click();
  await expect(page.getByRole('heading', { name: 'Starting the live copy…' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'In sync, ready to switch' })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByText('Every change on the old database reaches CoyoteDB within seconds.')).toBeVisible();
  await expect(page.getByText(/48 of 48 tables copied/)).toBeVisible();
  await page.getByRole('button', { name: 'Switch now' }).click();
  const dlg = page.getByRole('dialog', { name: 'Switch to CoyoteDB?' });
  await expect(dlg.getByRole('button', { name: 'Switch now' })).toBeDisabled();
  await dlg.getByLabel(/My app is stopped/).check();
  await dlg.getByRole('button', { name: 'Switch now' }).click();
  await expect(page.getByRole('heading', { name: 'Switching to CoyoteDB…' })).toBeVisible();
  await expect(page.getByText(/Still to arrive:/)).toBeVisible({
    timeout: 10_000,
  });
  await expect(page.getByRole('heading', { name: 'Your database is in CoyoteDB' })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByRole('heading', { name: 'Change your app to use this' })).toBeVisible();
  await noSecretKept(page);
  expect(problems).toEqual([]);
});

test('a live copy into a database that is not empty: the switch asks for its name', async ({ page }) => {
  await open(page, 'migrate-live-replace');
  await expect(page.getByRole('heading', { name: 'In sync, ready to switch' })).toBeVisible();
  await page.getByRole('button', { name: 'Switch now' }).click();
  const dlg = page.getByRole('dialog', { name: 'Switch to CoyoteDB?' });
  await expect(dlg).toContainText('is not empty (table public.customers, table public.orders, and 4 more)');
  await expect(dlg.getByRole('button', { name: 'Not yet' })).toBeVisible();
  await dlg.getByLabel(/My app is stopped/).check();
  const go_ = dlg.getByRole('button', { name: 'Replace and switch' });
  await expect(go_).toBeDisabled();
  await dlg.getByLabel(/Type/).fill('app');
  await go_.click();
  await expect(page.getByRole('heading', { name: 'Your database is in CoyoteDB' })).toBeVisible({ timeout: 20_000 });
});

test('a switch refused for a database that is not empty goes back to the live copy', async ({ page }) => {
  await open(page, 'migrate-live-replace');
  // As an older page would: a switch without replace.
  const { csrf_token } = await (await page.request.get('/v1/session')).json();
  const origin = new URL(page.url()).origin;
  const r = await page.request.post('/v1/migrate/cutover', { data: { app_stopped: true }, headers: { 'X-Coyote-CSRF': csrf_token, Origin: origin } });
  expect(r.status()).toBe(202);
  await expect(page.getByRole('heading', { name: 'The switch did not finish' })).toBeVisible({ timeout: 10_000 });
  await expect(page.getByText(/Choose “Replace what is there”/)).toBeVisible();
  await page.getByRole('button', { name: 'Back to the live copy' }).click();
  await expect(page.getByRole('heading', { name: 'In sync, ready to switch' })).toBeVisible();
});

test('a failed look at CoyoteDB is tried again by itself', async ({ page }) => {
  await open(page, 'migrate-look-failed');
  await expect(page.getByText('Could not check CoyoteDB just now')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'In sync, ready to switch' })).toBeVisible({ timeout: 10_000 });
  await expect(page.getByText('Could not check CoyoteDB just now')).toHaveCount(0);
});

test('cancel mid-copy leaves nothing behind', async ({ page }) => {
  await open(page);
  await checkIt(page, SRC('slow'));
  await page.getByRole('button', { name: 'Start the move' }).click();
  await expect(page.locator('.mi-phase', { hasText: 'Copying out of the source…' })).toBeVisible({ timeout: 10_000 });
  await page.getByRole('button', { name: 'Cancel' }).click();
  const dlg = page.getByRole('dialog', { name: 'Stop the move?' });
  await expect(dlg).toContainText('Nothing: the unfinished copy was removed and the old database was not changed.');
  await dlg.getByRole('button', { name: 'Stop and remove it' }).click();
  await expect(page.getByRole('heading', { name: 'Stopping the move…' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Cancel' })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'The move was stopped' })).toBeVisible({ timeout: 10_000 });
  await expect(page.locator('p', { hasText: 'Left behind:' })).toContainText('Nothing: the unfinished copy was removed');
  // The page still has the string: "Try again" goes back to it.
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByLabel('Connection string of the old database')).toHaveValue(SRC('slow'));
});

test('a live copy is cancelled from its panel', async ({ page }) => {
  await open(page, 'migrate-live');
  await expect(page.getByRole('heading', { name: 'In sync, ready to switch' })).toBeVisible();
  await page.getByRole('button', { name: 'Cancel' }).click();
  const dlg = page.getByRole('dialog', { name: 'Stop the move?' });
  await expect(dlg).toContainText('publication and replication slot on the old database were removed');
  await dlg.getByRole('button', { name: 'Stop and remove it' }).click();
  await expect(
    page.getByRole('heading', {
      name: 'The live copy was stopped and removed',
    }),
  ).toBeVisible({ timeout: 10_000 });
});

test('a cancel that stopped partway is finished with Cancel again', async ({ page }) => {
  await open(page, 'migrate-cancel-pending');
  await expect(page.getByRole('heading', { name: 'A cancel stopped partway' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Switch now' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Cancel again' }).click();
  await page.getByRole('dialog', { name: 'Stop the move?' }).getByRole('button', { name: 'Stop and remove it' }).click();
  await expect(
    page.getByRole('heading', {
      name: 'The live copy was stopped and removed',
    }),
  ).toBeVisible({ timeout: 10_000 });
});

test('refusals: bad password, unreachable, newer version, missing extension', async ({ page }) => {
  await open(page);
  await checkIt(page, SRC('shop', 'db.example.com', 'wrong'));
  await expect(page.getByText('Could not read the old database')).toBeVisible();
  await expect(page.getByText(/refused user postgres with that password/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start the move' })).toHaveCount(0);
  // The fix is right there: paste it again.
  await page.getByRole('button', { name: 'Change the connection string' }).click();
  await expect(page.getByLabel('Connection string of the old database')).toBeFocused();
  await checkIt(page, SRC('shop', 'db.example.com', 'wrong'));
  await expect(page.getByText('Could not read the old database')).toBeVisible();

  await page.getByRole('button', { name: 'Change', exact: true }).click();
  await checkIt(page, SRC('shop', 'nowhere.example'));
  await expect(page.getByText(/Could not reach nowhere.example:5432 from this computer/)).toBeVisible();

  await page.getByRole('button', { name: 'Change', exact: true }).click();
  await checkIt(page, SRC('shop', 'new.example'));
  await expect(page.getByRole('heading', { name: 'Not ready to move yet' })).toBeVisible();
  await expect(page.getByText(/newer than CoyoteDB's PostgreSQL 18/)).toBeVisible();

  await page.getByRole('button', { name: 'Change', exact: true }).click();
  await checkIt(page, SRC('postgis'));
  await expect(page.getByText(/Extension postgis \(version 3.5.2\) is not part of CoyoteDB/)).toBeVisible();
  await page.getByLabel(/Leave out postgis/).check();
  await expect(page.getByRole('heading', { name: 'Ready to move' })).toBeVisible();
  await expect(page.getByText(/extension postgis \(you chose to leave it out/)).toBeVisible();

  await page.getByRole('button', { name: 'Change', exact: true }).click();
  await paste(page, 'mysql://u:p@h/d');
  await expect(page.getByText(/does not look like a connection string/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Check it' })).toBeDisabled();
});

test('live copy where it cannot run: not the main node, no logical changes', async ({ page }) => {
  await open(page, 'migrate-not-main');
  await checkIt(page, SRC());
  const live = page.getByRole('radio', { name: /^Keep in sync/ });
  await expect(live).toBeDisabled();
  const card = page.locator('label.choice', { has: live });
  await expect(card).toContainText('Not possible here');
  await expect(card).toContainText('Open the control panel on node-a, the main computer, to do this.');
  await expect(page.getByRole('link', { name: 'make this computer the main computer' })).toHaveAttribute('href', '/switch');

  await open(page);
  await checkIt(page, SRC('nowal'));
  await expect(
    page.locator('label.choice', {
      has: page.getByRole('radio', { name: /^Keep in sync/ }),
    }),
  ).toContainText('wal_level = logical');
  await expect(page.getByRole('radio', { name: /^Copy once/ })).toBeChecked();
});

test('resume: reopening the page mid-move shows the move', async ({ page }) => {
  await open(page, 'migrate-running');
  await expect(page.getByRole('heading', { name: 'Moving your database in…' })).toBeVisible();
  await expect(page.locator('.mi-phase', { hasText: 'Copying into CoyoteDB…' })).toBeVisible();
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Moving your database in…' })).toBeVisible();
  await go(page, '/');
  await expect(page.getByRole('heading', { name: 'Copying into CoyoteDB' })).toBeVisible();
  await page.getByRole('link', { name: /Follow it/ }).click();
  await expect(page.getByRole('heading', { name: 'Moving your database in…' })).toBeVisible();
});

test('elsewhere: witness, live copy on another computer, someone else moving', async ({ page }) => {
  await open(page, 'migrate-witness');
  await expect(page.getByText(/This computer is a witness: it holds no data/)).toBeVisible();
  await open(page, 'migrate-live-elsewhere');
  await expect(page.getByText('The live copy runs on node-a, the main computer. Open the control panel on node-a to follow it or switch.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Switch now' })).toHaveCount(0);
  await open(page, 'migrate-busy');
  await expect(page.getByText(/Started by coyote migrate on node-a/)).toBeVisible();
  await checkIt(page, SRC());
  await expect(page.getByRole('button', { name: 'Start the move' })).toBeDisabled();
});

test('overview: a quiet way in', async ({ page }) => {
  await scenario(page.request, 'two-healthy');
  await signIn(page);
  await expect(
    page.getByRole('heading', {
      name: 'Have a database somewhere else? Move it in',
    }),
  ).toBeVisible();
  await page.getByRole('link', { name: /Move it in/ }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Move a database in' })).toBeVisible();
});

test('every state: light/dark, 1440/768/360, axe, no sideways scroll', async ({ page }) => {
  test.setTimeout(240_000);
  const problems = watchConsole(page);
  await scenario(page.request, 'two-healthy');
  await signIn(page, '/move-in');
  await matrix(page, 'paste', async () => {
    await paste(page, SRC());
    await page.getByText('Where do I find it?').click();
  });
  await matrix(page, 'checked', async () => {
    await checkIt(page, SRC('postgis'));
    await expect(page.getByText(/Leave out/)).toBeVisible();
  });
  await matrix(page, 'problem', async () => {
    await checkIt(page, SRC('shop', 'db.example.com', 'wrong'));
    await expect(page.getByText('Could not read the old database')).toBeVisible();
  });
  await matrix(page, 'ready', async () => {
    await checkIt(page, SRC('big'));
    await expect(page.getByRole('heading', { name: 'Ready to move' })).toBeVisible();
  });
  const states: [string, string, string | RegExp][] = [
    ['migrate-running', 'running', 'Moving your database in…'],
    ['migrate-live', 'live', 'In sync, ready to switch'],
    ['migrate-live-replace', 'live-replace', 'In sync, ready to switch'],
    ['migrate-live-elsewhere', 'live-elsewhere', 'In sync, ready to switch'],
    ['migrate-cutover-pending', 'cutover-pending', 'A switch stopped partway'],
    ['migrate-cancel-pending', 'cancel-pending', 'A cancel stopped partway'],
    ['migrate-done', 'done', 'Change your app to use this'],
    ['migrate-failed', 'failed', 'The move did not finish'],
    ['migrate-not-main', 'not-main', 'The database to move'],
    ['migrate-busy', 'busy', 'Another move is running'],
    ['migrate-witness', 'witness', 'Not on this computer'],
  ];
  for (const [id, name, heading] of states) {
    await scenario(page.request, id);
    await matrix(
      page,
      name,
      async () => {
        await expect(page.getByRole('heading', { name: heading }).or(page.getByText(heading)).first()).toBeVisible();
      },
      () => scenario(page.request, id),
    );
  }
  expect(problems).toEqual([]);
});

test('one computer: the last step does not claim several addresses (real Docker run, 2026-12-04)', async ({ page }) => {
  const problems = watchConsole(page);
  await scenario(page.request, 'single');
  await signIn(page, '/move-in');
  await page.getByLabel('Connection string of the old database').fill(SRC());
  await page.getByRole('button', { name: 'Check it' }).click();
  await expect(page.getByRole('heading', { name: 'Ready to move' })).toBeVisible();
  await page.getByRole('button', { name: 'Start the move' }).click();
  await expect(page.getByRole('heading', { name: 'Your database is in CoyoteDB' })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByText('Your database runs on one computer, so it has one address.')).toBeVisible();
  await expect(page.getByText(/Every address is listed/)).toHaveCount(0);
  expect(problems).toEqual([]);
});
