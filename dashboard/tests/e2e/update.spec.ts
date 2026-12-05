// Update CoyoteDB (§15a): the computers in the safe order, the next one's
// line, ticks as computers come back on the new version (the mock's
// POST /__mock/update plays the line on one computer), and the Overview's
// notice while the computers run different versions.
import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import { axe, go, noOverflow, scenario, setTheme, shot, signIn, THEMES, watchConsole } from './helpers';

const LINE = 'docker run --rm -u 0 -v /var/run/docker.sock:/var/run/docker.sock coyotedb/coyote:';

test.beforeEach(async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
});

/** Plays the update line on one computer of the mock. */
async function runLine(request: APIRequestContext, name: string, version: string): Promise<void> {
  const r = await request.post('/__mock/update', { data: { name, version } });
  expect(r.ok()).toBeTruthy();
}

const row = (page: Page, name: string) => page.locator('.up-list > li').filter({ has: page.locator('.s-label', { hasText: new RegExp(`^${name}$`) }) });
const next = (page: Page) => page.locator('.up-list > li.active');

test('mixed: the next computer gets the line, and each is ticked off as it comes back', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'update-mixed');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/update');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Update CoyoteDB');

  // The target is found by itself: node-b already runs 0.3.3.
  await expect(page.getByLabel('New version')).toHaveValue('0.3.3');
  await expect(page.getByText('node-b already runs it.')).toBeVisible();
  const notes = page.getByRole('link', { name: 'Release notes' });
  await expect(notes).toHaveAttribute('href', 'https://github.com/CoyoteDB/coyotedb/releases');
  await expect(notes).toHaveAttribute('target', '_blank');
  await expect(notes).toHaveAttribute('rel', /noopener/);

  // Order: copies, then the main computer last.
  await expect(page.locator('.up-list .s-label')).toHaveText(['node-b', 'node-c', 'node-a']);
  await expect(row(page, 'node-b')).toHaveClass(/done/);
  await expect(row(page, 'node-b')).toContainText('copy · 0.3.3');
  await expect(row(page, 'node-a')).toContainText('main computer · an earlier version');
  await expect(next(page)).toHaveCount(1);
  await expect(next(page)).toContainText('On node-c, paste:');
  await expect(next(page).locator('pre')).toHaveText(`$ ${LINE}0.3.3 update`);
  await expect(next(page).getByRole('button', { name: /Copy/ })).toBeVisible();
  await expect(next(page)).toContainText('--name CONTAINER');
  await axe(page, 'update mixed');
  await noOverflow(page, 'update mixed 1366');

  // node-c runs the line: it restarts (the page waits), then is ticked off.
  await runLine(request, 'node-c', '0.3.3');
  await expect(page.getByText('Wait until every computer is back: the line refuses while node-c is not answering.')).toBeVisible();
  await expect(next(page).locator('pre')).toHaveCount(0);
  await expect(row(page, 'node-c')).toHaveClass(/done/, { timeout: 10_000 });
  await expect(row(page, 'node-c')).toContainText('copy · 0.3.3');

  // Only the main computer is left, on an earlier version: --yes and why.
  await expect(next(page)).toContainText('On node-a, paste:');
  await expect(next(page).locator('pre')).toHaveText(`$ ${LINE}0.3.3 update --yes`);
  await expect(next(page)).toContainText('It first switches the main computer over to an updated copy, by itself.');
  await expect(next(page)).toContainText('node-a runs a version that cannot see which version the others run');

  // node-a runs it: the main computer moves to an updated copy, node-a restarts and comes back.
  await runLine(request, 'node-a', '0.3.3');
  await expect(page.getByText('Every computer runs 0.3.3.')).toBeVisible({ timeout: 10_000 });
  await expect(page.locator('.up-list > li.done')).toHaveCount(3);
  await expect(page.locator('.up-list pre')).toHaveCount(0);
  await expect(row(page, 'node-a')).toContainText('copy · 0.3.3');
  await axe(page, 'update done');
  expect(problems).toEqual([]);
});

test('screenshots: mixed, 1366 and 390, light and dark', async ({ page, request }) => {
  await scenario(request, 'update-mixed');
  for (const theme of THEMES) {
    for (const s of [
      { w: 1366, h: 1000 },
      { w: 390, h: 844 },
    ]) {
      await setTheme(page, theme);
      await page.setViewportSize({ width: s.w, height: s.h });
      await signIn(page, '/update');
      await expect(next(page).locator('pre')).toBeVisible();
      await noOverflow(page, `update ${s.w} ${theme}`);
      // The line wraps inside its box.
      const box = await next(page).locator('.code').boundingBox();
      expect(box!.x + box!.width).toBeLessThanOrEqual(s.w);
      await shot(page, `update-mixed-${s.w}-${theme}`);
    }
  }
});

test('two computers and a witness: the witness after the copy', async ({ page, request }) => {
  await scenario(request, 'update-two-witness');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/update');
  await expect(page.locator('.up-list .s-label')).toHaveText(['node-b', 'pi-witness', 'node-a']);
  await expect(row(page, 'pi-witness')).toContainText('witness · an earlier version');
  await expect(next(page)).toContainText('On pi-witness, paste:');
  await expect(next(page).locator('pre')).toHaveText(`$ ${LINE}0.3.3 update`);
});

test('typing a version: a newer one starts again with the copies; a wrong one is said', async ({ page, request }) => {
  await scenario(request, 'update-done');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/update');
  await expect(page.getByText('Every computer runs 0.3.3.')).toBeVisible();
  const field = page.getByLabel('New version');
  await field.fill('0.3.4');
  await expect(next(page)).toContainText('On node-b, paste:');
  await expect(next(page).locator('pre')).toHaveText(`$ ${LINE}0.3.4 update`);
  await field.fill('latest');
  await expect(page.getByText('Type the version like this: 0.3.3')).toBeVisible();
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  await expect(page.locator('.up-list pre')).toHaveCount(0);
  await field.fill('0.3.2');
  await expect(page.getByText('already runs 0.3.3, which is newer.')).toBeVisible();
  await expect(page.locator('.up-list pre')).toHaveCount(0);
});

test('one computer: the database is down while it restarts', async ({ page, request }) => {
  await scenario(request, 'update-single');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/update');
  await page.getByLabel('New version').fill('0.3.4');
  await expect(page.getByText(/node-a holds the database alone, so the database is down while it restarts \(usually under a minute\)\. The line stops once to ask you to confirm; run it again with --yes, as it says\./)).toBeVisible();
  await expect(next(page)).toContainText('On node-a, paste:');
  await expect(next(page)).not.toContainText('switches the main computer over');
});

test('not in Docker: the order and versions, no line, the update steps', async ({ page, request }) => {
  await scenario(request, 'update-native');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/update');
  await expect(next(page)).toContainText('node-c');
  await expect(page.locator('.up-list pre')).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'The update steps' })).toHaveAttribute('href', 'https://coyotedb.com/docs/docker/#updating-to-a-new-version');
  await axe(page, 'update native');
});

test('overview: a notice while the computers run different versions', async ({ page, request }) => {
  await scenario(request, 'update-mixed');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page);
  const notice = page.getByText('Your computers run different versions.');
  await expect(notice).toBeVisible();
  await axe(page, 'overview update notice');
  await shot(page, 'update-overview-notice-1366-light');
  await page.getByRole('link', { name: 'Finish the update →' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Update CoyoteDB');

  // Once every computer runs the same version, the notice goes by itself.
  await go(page, '/');
  await expect(notice).toBeVisible();
  await runLine(request, 'node-c', '0.3.3');
  await runLine(request, 'node-a', '0.3.3');
  await expect(notice).toHaveCount(0, { timeout: 10_000 });

  await scenario(request, 'update-done');
  await signIn(page);
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  await expect(page.getByText('Your computers run different versions.')).toHaveCount(0);
});

test('the menu has the Update page', async ({ page, request }) => {
  await scenario(request, 'two-healthy');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page);
  await page.getByRole('link', { name: 'Update CoyoteDB' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Update CoyoteDB');
  // Every computer runs the same version: nothing to do.
  await expect(page.getByText('Every computer runs 0.6.0.')).toBeVisible();
});
