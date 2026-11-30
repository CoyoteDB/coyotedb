// What a non-technical person sees in the cases an ease review found
// confusing.
import { expect, test } from '@playwright/test';
import { axe, go, noOverflow, scenario, shot, signIn, THEMES, watchConsole } from './helpers';

test.beforeEach(async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
});

/** The agent's real feature list: no forced promote (audit B1 is about the real program). */
async function realFeatures(request: import('@playwright/test').APIRequestContext, on: boolean): Promise<void> {
  expect((await request.post('/__mock/features', { data: { real: on } })).ok()).toBeTruthy();
}

test.describe('two computers, no witness, the main one gone (audit #1, B1)', () => {
  test.afterEach(async ({ request }) => realFeatures(request, false));

  for (const theme of THEMES) {
    for (const width of [360, 1440]) {
      test(`survivor's overview at ${width} ${theme}: no button promised, no "open it there", how it comes back`, async ({ page, request }) => {
        const problems = watchConsole(page);
        await realFeatures(request, true);
        await scenario(request, 'two-main-down');
        await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: theme });
        await page.setViewportSize({ width, height: 1000 });
        await signIn(page);
        const h1 = page.getByRole('heading', { level: 1 });
        await expect(h1).toContainText('Down');
        await expect(page.locator('.sentence').first()).toHaveText('node-a, the main computer, is not responding. The database waits until it is back.');
        await expect(page.getByText('Start node-a again: the database comes back by itself, with every saved write.')).toBeVisible();
        await expect(page.getByRole('link', { name: 'Add a computer' }).first()).toBeVisible();
        await expect(page.getByRole('link', { name: 'Switch over' }).and(page.locator('.btn'))).toHaveCount(0);
        const body = (await page.locator('main').innerText()).replace(/\s+/g, ' ');
        expect(body).not.toMatch(/press Switch over|open (this|the) (dashboard|control panel) on/i);
        // "The main computer is off" leads; the address advice is secondary.
        const banners = page.locator('.problem');
        await expect(banners.first()).toContainText('node-a');
        await expect(page.getByText(/Did the computers get new addresses/)).toBeVisible();
        await expect(page.getByRole('button', { name: 'Show what to do' })).toBeVisible();
        await axe(page, `two-main-down ${width} ${theme}`);
        await noOverflow(page, `two-main-down ${width} ${theme}`);
        await shot(page, `ease-two-main-down-${width}-${theme}`);
        expect(problems).toEqual([]);
      });
    }
  }

  test('the address advice opens on request, and the Switch over page says why it waits', async ({ page, request }) => {
    await realFeatures(request, true);
    await scenario(request, 'two-main-down');
    await page.setViewportSize({ width: 768, height: 1000 });
    await signIn(page);
    await page.getByRole('button', { name: 'Show what to do' }).click();
    await expect(page.getByText(/coyote node set-address --local/).first()).toBeVisible();
    await go(page, '/switch');
    await expect(page.getByText(/Switching over by hand while node-a is off is not available yet/)).toBeVisible();
    await expect(page.getByRole('button', { name: /Make node-b the main computer/ })).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'Add a computer' })).toBeVisible();
    await axe(page, 'switch two-main-down');
    await shot(page, 'ease-switch-two-main-down-768-light');
  });
});

test('backups failing: the overview never says All good (audit #10)', async ({ page, request }) => {
  await scenario(request, 'backups-attention');
  await page.setViewportSize({ width: 1440, height: 1000 });
  await signIn(page);
  const h1 = page.getByRole('heading', { level: 1 });
  await expect(h1).toContainText('Needs attention');
  await expect(h1).not.toContainText('All good');
  await expect(page.locator('.sentence').first()).toContainText('Backups need attention: saving changes has failed since');
  await page.getByRole('link', { name: 'Fix backups' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toContainText(/attention/i);
  await expect(page.locator('.bk-hero .sentence')).toContainText(/Check that the drive with the backup folder is plugged in/);
  await axe(page, 'backups attention');
  await shot(page, 'ease-backups-attention-1440-light');
});

test('a copy card says "every write" only when it is true (audit #10)', async ({ page, request }) => {
  await scenario(request, 'three-healthy');
  await page.setViewportSize({ width: 1440, height: 1000 });
  await signIn(page);
  await expect(page.getByText('In the group that confirms writes: each write waits until it is on at least one of node-b or node-c.').first()).toBeVisible();
  await expect(page.getByText('Every write is saved here too before it is confirmed.')).toHaveCount(0);
});

for (const theme of THEMES) {
  test(`coding agents page (${theme}, phone): one command, read only by default, undo, no keys`, async ({ page, request }) => {
    const problems = watchConsole(page);
    const agentCalls: string[] = [];
    page.on('request', (r) => {
      if (new URL(r.url()).pathname.startsWith('/v1/agents')) agentCalls.push(r.url());
    });
    await scenario(request, 'three-healthy');
    await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: theme });
    await page.setViewportSize({ width: 390, height: 900 });
    await signIn(page, '/agents');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Coding agents');
    await expect(page.locator('pre', { hasText: /^\$ coyote agent-setup$/ })).toBeVisible();
    await expect(page.locator('pre', { hasText: /^\$ coyote agent-setup --allow-writes$/ })).toBeVisible();
    await expect(page.locator('pre', { hasText: /^\$ coyote agent-setup --remove$/ })).toBeVisible();
    await expect(page.getByText('Claude Code', { exact: true })).toBeVisible();
    for (const tool of ['Antigravity', 'Gemini CLI', 'Grok Build', 'OpenCode', 'VS Code (Copilot)']) await expect(page.getByText(tool, { exact: true })).toBeVisible();
    await expect(page.getByText(/Another tool\? Run coyote agent-setup --print: it shows the command and arguments/)).toBeVisible();
    await expect(page.getByText(/key/i).filter({ hasText: /API key|Make a key|Revoke/ })).toHaveCount(0);
    await page.waitForLoadState('networkidle');
    expect(agentCalls).toEqual([]);
    await axe(page, `agents ${theme}`);
    await noOverflow(page, `agents ${theme}`);
    await shot(page, `ease-agents-390-${theme}`);
    expect(problems).toEqual([]);
  });
}

test('in Docker: the agents page gives the docker form, Settings says the container keeps it running', async ({ page, request }) => {
  await scenario(request, 'docker');
  await page.setViewportSize({ width: 1440, height: 1000 });
  await signIn(page, '/agents');
  await expect(page.locator('pre', { hasText: /^\$ claude mcp add coyotedb -- docker exec -i coyote coyote mcp$/ })).toBeVisible();
  await expect(page.getByText('CoyoteDB runs in Docker here')).toBeVisible();
  await expect(page.getByText(/^For other tools, delete the coyotedb server from their MCP settings\.$/)).toBeVisible();
  await axe(page, 'agents docker');
  await shot(page, 'ease-agents-docker-1440-light');
  await go(page, '/settings');
  await expect(page.getByText('While its container runs', { exact: true })).toBeVisible();
  await expect(page.getByText(/--restart unless-stopped/)).toBeVisible();
  await axe(page, 'settings docker');
});

test('Settings: "Runs in the background: No" comes with its next step (audit #4)', async ({ page, request }) => {
  await scenario(request, 'two-healthy');
  await page.setViewportSize({ width: 390, height: 900 });
  await signIn(page, '/settings');
  await expect(page.getByText('No: it stops when you close the window it was started in')).toBeVisible();
  await expect(page.getByText(/^\$ coyote up --data-dir "/)).toBeVisible();
  await axe(page, 'settings background');
  await noOverflow(page, 'settings background');
  await shot(page, 'ease-settings-background-390-light');
});

test('setup: after create, "Connect your app" (the app string, not the admin one) and "Keep it running"', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'fresh');
  await page.setViewportSize({ width: 390, height: 900 });
  await signIn(page);
  await page.getByRole('button', { name: /Start a new database/ }).click();
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('radio', { name: /Tailscale \(100\.64\.0\.44\)/ })).toBeChecked();
  await page.getByRole('button', { name: 'Start the database' }).click();
  await expect(page.getByRole('heading', { name: 'Your database is running' })).toBeVisible({ timeout: 20_000 });
  await expect(page.getByRole('heading', { name: 'Connect your app' })).toBeVisible();
  const conn = page.locator('pre', { hasText: 'postgresql://' });
  await expect(conn).toContainText('YOUR_PASSWORD', { timeout: 10_000 });
  await expect(conn).not.toContainText('postgres:'); // never the administrator
  await expect(conn).not.toContainText(':5433'); // never the admin port
  await expect(page.getByRole('heading', { name: 'Keep it running' })).toBeVisible();
  await expect(page.getByText(/^\$ coyote up --data-dir "/)).toBeVisible();
  await axe(page, 'setup success');
  await noOverflow(page, 'setup success');
  await shot(page, 'ease-setup-success-390-light');
  await page.getByRole('button', { name: /Get the connection string/ }).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Connect your app');
  expect(problems).toEqual([]);
});

test('setup: 127.0.0.1 outside a container needs "Use it anyway"', async ({ page, request }) => {
  await scenario(request, 'fresh');
  await page.setViewportSize({ width: 1440, height: 900 });
  await signIn(page);
  await page.getByRole('button', { name: /Start a new database/ }).click();
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('radio', { name: /Type an address or host name/ }).check();
  await page.getByRole('textbox', { name: 'Address or host name' }).fill('127.0.0.1');
  await expect(page.getByText('Only this computer can use that address')).toBeVisible();
  const start = page.getByRole('button', { name: 'Start the database' });
  await expect(start).toBeDisabled();
  await page.getByRole('button', { name: 'Use it anyway' }).click();
  await expect(start).toBeEnabled();
  await axe(page, 'setup loopback');
  await shot(page, 'ease-setup-loopback-1440-light');
});

test('no saved theme: the page follows the system dark mode (B11)', async ({ page, request }) => {
  await scenario(request, 'two-healthy');
  await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'dark' });
  await page.setViewportSize({ width: 1440, height: 900 });
  await signIn(page);
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await page.emulateMedia({ colorScheme: 'light' });
  await expect(page.locator('html')).not.toHaveAttribute('data-theme', 'dark');
});
