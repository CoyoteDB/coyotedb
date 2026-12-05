// What a person running CoyoteDB in Docker (or on one computer) sees, after
// the new-user end-to-end test of 2026-12-03: the commands name the
// container, the certificate comes out with docker cp, a Docker Desktop
// line is for the other computer, and times are the person's own.
import { expect, test, type Page } from '@playwright/test';
import { axe, go, noOverflow, scenario, setTheme, shot, signIn, THEMES, watchConsole } from './helpers';

// The browser is in Chicago (UTC-6 in December); a container's clock is UTC.
test.use({ timezoneId: 'America/Chicago', locale: 'en-US' });

test.beforeEach(async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
});

const SIZES = [
  { w: 1366, h: 1000 },
  { w: 390, h: 844 },
] as const;

/** Screenshots of one screen at 1366 and 390 wide, light and dark (prefix panelfix-). */
async function shots(page: Page, name: string, open: (page: Page) => Promise<void>): Promise<void> {
  for (const theme of THEMES) {
    for (const s of SIZES) {
      await setTheme(page, theme);
      await page.setViewportSize({ width: s.w, height: s.h });
      await open(page);
      await noOverflow(page, `${name} ${s.w} ${theme}`);
      await shot(page, `panelfix-${name}-${s.w}-${theme}`);
    }
  }
}

test('sign-in page: the command the computer needs (Docker known, unknown)', async ({ page, request, browser }) => {
  // Never signed in from this browser, and the agent does not answer
  // GET /v1/sign-in-help: both commands, Docker's with docker logs for the first link.
  await scenario(request, 'docker');
  const ctx = await browser.newContext({ timezoneId: 'America/Chicago', locale: 'en-US' });
  const fresh = await ctx.newPage();
  await fresh.route('**/v1/sign-in-help', (r) => r.abort());
  await fresh.goto('/');
  await expect(fresh.getByRole('heading', { name: 'Open the control panel from CoyoteDB' })).toBeVisible();
  await expect(fresh.locator('pre').filter({ hasText: /^\$ coyote dashboard$/ })).toBeVisible();
  await expect(fresh.locator('pre').filter({ hasText: 'docker exec coyote coyote dashboard' })).toBeVisible();
  await expect(fresh.getByText(/docker logs coyote/)).toBeVisible();
  await axe(fresh, 'sign-in unknown');
  await ctx.close();

  // Never signed in, the agent answers (D89, no session needed): the one Docker command, with the container's ID.
  const ctx2 = await browser.newContext({ timezoneId: 'America/Chicago', locale: 'en-US' });
  const fresh2 = await ctx2.newPage();
  await fresh2.goto('/');
  await expect(fresh2.getByText(/CoyoteDB runs in Docker here/)).toBeVisible();
  await expect(fresh2.locator('pre').filter({ hasText: 'docker exec 3f9c1a2b7d4e coyote dashboard' })).toBeVisible();
  await expect(fresh2.getByText(/docker logs 3f9c1a2b7d4e/)).toBeVisible();
  await expect(fresh2.getByText(/is this container’s ID; its name works too/)).toBeVisible();
  await expect(fresh2.locator('pre').filter({ hasText: /^\$ coyote dashboard$/ })).toHaveCount(0);
  await ctx2.close();

  // After a session in Docker: only the Docker form, also after a reload.
  await signIn(page);
  await page.getByRole('button', { name: 'Sign out' }).first().click();
  await expect(page.getByText(/CoyoteDB runs in Docker here/)).toBeVisible();
  await expect(page.locator('pre').filter({ hasText: 'docker exec 3f9c1a2b7d4e coyote dashboard' })).toBeVisible();
  await expect(page.locator('pre').filter({ hasText: /^\$ coyote dashboard$/ })).toHaveCount(0);
  await shots(page, 'signin-docker', async (p) => {
    await p.goto('/');
    await expect(p.getByText(/CoyoteDB runs in Docker here/)).toBeVisible();
  });
  await axe(page, 'sign-in docker');

  // Not in Docker: the native command only.
  await scenario(request, 'two-healthy');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page);
  await page.getByRole('button', { name: 'Sign out' }).first().click();
  await page.goto('/');
  await expect(page.locator('pre').filter({ hasText: /^\$ coyote dashboard$/ })).toBeVisible();
  await expect(page.locator('pre').filter({ hasText: 'docker exec' })).toHaveCount(0);
});

test('connect, one computer: no "all 1 addresses", no repeated choices', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'single');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/connect');
  const opts = page.getByLabel('Your app runs on').locator('option');
  await expect(opts).toHaveText(['Another computer', 'This computer']);
  await expect(page.getByText(/runs on one computer, so it has one address/)).toBeVisible();
  await axe(page, 'connect one computer');
  await shots(page, 'connect-one-computer', async (p) => {
    await signIn(p, '/connect');
    await expect(p.getByText(/runs on one computer, so it has one address/)).toBeVisible();
  });
  expect(problems).toEqual([]);
});

test('connect in Docker: the certificate comes out with docker cp; "this computer" is the one that runs Docker', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'docker-one');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/connect');
  await expect(page.locator('pre').filter({ hasText: 'docker cp 3f9c1a2b7d4e:/data/coyote/ca.crt ./coyote-ca.crt' })).toBeVisible();
  await expect(page.getByText(/so the file is inside the container/)).toBeVisible();
  await page.getByLabel('Your app runs on').selectOption('local');
  await expect(page.getByLabel('Your app runs on').locator('option:checked')).toHaveText('This computer (the one that runs Docker)');
  // The container's own path is of no use to an app outside it.
  const cs = page.locator('.code pre').first();
  await expect(cs).toContainText('@127.0.0.1:5432/app?sslmode=verify-full&sslrootcert=/path/to/coyote-ca.crt&');
  await axe(page, 'connect docker');
  await shots(page, 'connect-docker', async (p) => {
    await signIn(p, '/connect');
    await expect(p.getByText(/so the file is inside the container/)).toBeVisible();
  });
  expect(problems).toEqual([]);
});

test('connect in Docker with container names (try-it compose): points at docker exec … conninfo', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'docker-try');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/connect');
  const note = page.locator('.notice', { hasText: 'These names may work only inside Docker' });
  await expect(note).toContainText('node1, node2, node3 are names the computers use to reach each other');
  await expect(note.locator('pre')).toHaveText('$ docker exec 3f9c1a2b7d4e coyote conninfo');
  // One computer picked: the note names only that one.
  await page.getByLabel('Your app runs on').selectOption('node2');
  await expect(note).toContainText('node2 is a name');
  // This computer: no note, and the port is the container's own.
  await page.getByLabel('Your app runs on').selectOption('local');
  await expect(note).toHaveCount(0);
  await expect(page.getByText(/It uses port 5432, the container’s own/)).toBeVisible();
  await axe(page, 'connect docker try-it');
  await shots(page, 'connect-docker-names', async (p) => {
    await signIn(p, '/connect');
    await expect(p.getByText('These names may work only inside Docker')).toBeVisible();
  });
  // Addresses (not names): no note.
  await scenario(request, 'docker');
  await signIn(page, '/connect');
  await expect(page.getByText('Connection string', { exact: true })).toBeVisible();
  await expect(page.getByText('These names may work only inside Docker')).toHaveCount(0);
  expect(problems).toEqual([]);
});

test('connect in Docker with COYOTE_APP_HOSTS: the string `coyote conninfo` prints, the docker cp line by ID', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'docker-try-env');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/connect');
  const opts = page.getByLabel('Your app runs on').locator('option');
  // COYOTE_APP_HOSTS names addresses, not computers: no choice per computer.
  await expect(opts).toHaveText(['Another computer — use all 3 addresses (recommended)', 'This computer (the one that runs Docker)']);
  const cs = page.locator('.code pre').first();
  await expect(cs).toContainText(
    '@127.0.0.1:25432,127.0.0.1:25433,127.0.0.1:25434/app?sslmode=verify-full&sslrootcert=./coyote-ca.crt&target_session_attrs=read-write&connect_timeout=30&tcp_user_timeout=10000',
  );
  await expect(page.getByText('These names may work only inside Docker')).toHaveCount(0);
  await expect(page.getByText(/as COYOTE_APP_HOSTS gives them/)).toBeVisible();
  await expect(page.locator('pre').filter({ hasText: 'docker cp 3f9c1a2b7d4e:/data/coyote/ca.crt ./coyote-ca.crt' })).toBeVisible();
  await axe(page, 'connect docker app hosts');
  await shots(page, 'connect-docker-app-hosts', async (p) => {
    await signIn(p, '/connect');
    await expect(p.getByText(/as COYOTE_APP_HOSTS gives them/)).toBeVisible();
  });
  expect(problems).toEqual([]);
});

test('times the agent writes on the container’s UTC clock show in the browser’s zone (D89)', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'docker-utc');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/');
  // The mock's times are minutes in the past: just after midnight they fall
  // on yesterday in the browser's zone (failed at 00:35, 2026-12-05).
  // The one-way address problem: no "UTC" from the agent's clock left in its line.
  const banner = page.locator('.problem[data-code="address_unreachable"]');
  await expect(banner.locator('.p-sum')).toContainText(/since (today|yesterday) at \d\d:\d\d (AM|PM)\./);
  await expect(banner.locator('.p-sum')).not.toContainText('UTC');
  // Writes: "Running on one copy since …" in the browser's time.
  await page.getByText('Technical details').click();
  const writes = page.locator('dt', { hasText: /^Writes$/ }).locator('xpath=following-sibling::dd[1]');
  await expect(writes).toContainText(/Running on one copy since (today|yesterday) at \d\d:\d\d (AM|PM): writes are saved on node-a only\./);
  await expect(writes).not.toContainText('UTC');
  // Backups: what CoyoteDB reported, with the failing time in the browser's time.
  await go(page, '/backups');
  await page.getByText('What CoyoteDB reported').click();
  const said = page.locator('details.said p').first();
  await expect(said).toContainText(/Saving changes to the backup has failed since (today|yesterday) \d\d:\d\d (AM|PM): cannot write/);
  await axe(page, 'docker utc times');
  expect(problems).toEqual([]);
});

test('add a computer in Docker: run the line on the other computer; how to clean up after a failed try', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'docker');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/add');
  await page.getByRole('button', { name: /Make an invite code/ }).click();
  await page.getByRole('tab', { name: 'Docker Desktop' }).click();
  await expect(page.getByText('Run it on the other computer, not on this one.')).toBeVisible();
  await page.getByText('If it did not work').click();
  await expect(page.locator('pre').filter({ hasText: /^\$ docker rm coyote-witness$/ })).toBeVisible();
  await expect(page.getByText(/cannot remove a CoyoteDB that runs/)).toBeVisible();
  await axe(page, 'add docker desktop');
  await shots(page, 'add-docker-desktop', async (p) => {
    await signIn(p, '/add');
    await p.getByRole('button', { name: /Make an invite code/ }).click();
    await p.getByRole('tab', { name: 'Docker Desktop' }).click();
    await p.getByText('If it did not work').click();
  });
  expect(problems).toEqual([]);
});

test('setup in Docker: no container ID as the name, no folder that cannot work, Docker’s disk named', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'fresh-docker');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page);
  await page.getByRole('button', { name: /Start a new database/ }).click();
  const name = page.getByLabel('Computer name');
  await expect(name).toHaveValue('');
  await expect(name).toHaveAttribute('placeholder', 'office-mini');
  await expect(page.getByText(/Docker named this container/)).toBeVisible();
  await name.blur();
  await expect(name).toHaveValue('');
  await axe(page, 'setup name docker');
  await shots(page, 'setup-name-docker', async (p) => {
    await signIn(p);
    await p.getByRole('button', { name: /Start a new database/ }).click();
    await expect(p.getByText(/Docker named this container/)).toBeVisible();
  });
  await signIn(page);
  await page.getByRole('button', { name: /Start a new database/ }).click();
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByText('Give this computer a name.')).toBeVisible();
  await name.fill('office-mini');
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('heading', { name: 'Keep backups of your data' })).toBeVisible();
  await expect(page.getByRole('radio', { name: /On, next to the database in its Docker volume/ })).toBeChecked();
  await expect(page.getByRole('radio', { name: /Another folder|A folder you gave/ })).toHaveCount(0);
  await expect(page.getByText(/GB free on Docker’s disk/)).toBeVisible();
  await page.getByText('Details for the technical').click();
  await expect(page.getByText(/at 03:00 AM on the container’s clock/)).toBeVisible();
  await axe(page, 'setup backups docker');
  await shots(page, 'setup-backups-docker', async (p) => {
    await signIn(p);
    await p.getByRole('button', { name: /Start a new database/ }).click();
    await p.getByLabel('Computer name').fill('office-mini');
    await p.getByRole('button', { name: 'Continue' }).click();
    await expect(p.getByText(/GB free on Docker’s disk/)).toBeVisible();
  });
  expect(problems).toEqual([]);
});

test('move a database in, in Docker: host.docker.internal, and the command line way when app is not empty', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'docker-one');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/move-in');
  await expect(page.getByText(/a database on this same computer is at/)).toBeVisible();
  await expect(page.locator('#mi-src-hint code').first()).toHaveText('host.docker.internal');
  const open = async (p: Page) => {
    await signIn(p, '/move-in');
    await p.getByLabel('Connection string of the old database').fill('postgresql://wiki:secret@host.docker.internal:55433/wiki');
    await p.getByRole('button', { name: 'Check it' }).click();
    await expect(p.getByText(/is not empty/).first()).toBeVisible();
  };
  await open(page);
  await expect(page.locator('pre').filter({ hasText: /^\$ docker exec -it 3f9c1a2b7d4e coyote migrate --database wiki$/ })).toBeVisible();
  await expect(page.getByText(/This page moves only into/)).toBeVisible();
  await axe(page, 'move-in docker not empty');
  await shots(page, 'movein-docker', open);
  expect(problems).toEqual([]);
});

test('backups in Docker: the schedule in the person’s own time (container on UTC, browser in Chicago)', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'docker');
  await page.setViewportSize({ width: 1366, height: 1000 });
  await signIn(page, '/backups');
  // 03:00 UTC is 9:00 PM in Chicago in December.
  await expect(page.getByText('A full copy is taken every day at 09:00 PM and kept 7 days.', { exact: false })).toBeVisible();
  await expect(page.getByText(/Next full backup at 09:00 PM/)).toBeVisible();
  await page.getByRole('button', { name: 'Change schedule…' }).click();
  await expect(page.getByText(/03:00 AM there is 09:00 PM your time/)).toBeVisible();
  await page.locator('#sc-at').fill('05:30');
  await expect(page.getByText(/05:30 AM there is 11:30 PM your time/)).toBeVisible();
  await axe(page, 'backups docker schedule');
  await shots(page, 'backups-docker-schedule', async (p) => {
    await signIn(p, '/backups');
    await p.getByRole('button', { name: 'Change schedule…' }).click();
    await expect(p.getByText(/03:00 AM there is 09:00 PM your time/)).toBeVisible();
  });
  // Not in Docker, same zone as the agent's clock: no "your time" sentence needed, the page's own local time.
  await scenario(request, 'two-healthy');
  await go(page, '/');
  await signIn(page, '/backups');
  await expect(page.getByText(/every day at \d\d:\d\d (AM|PM) and kept 7 days/)).toBeVisible();
  expect(problems).toEqual([]);
});
