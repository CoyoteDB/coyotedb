// Easy add (2026-11-29): the overview leads to "stays up by itself" (a second computer,
// then a witness), and Add a computer gives one line to paste per kind of computer.
import { expect, test } from '@playwright/test';
import { axe, noOverflow, scenario, shot, signIn, THEMES, watchConsole } from './helpers';

for (const theme of THEMES) {
  for (const width of [390, 1280]) {
    test(`two computers → add a witness in one line, at ${width} ${theme}`, async ({ page, request }) => {
      const problems = watchConsole(page);
      await scenario(request, 'two-healthy');
      await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: theme });
      await page.setViewportSize({ width, height: 1000 });
      await signIn(page);
      await expect(page.getByText('If node-a, the main computer, stops, the database waits until it is back. Add a witness and the copy takes over by itself.')).toBeVisible();
      await page.getByRole('link', { name: 'Add a witness (2 minutes)' }).click();
      await expect(page).toHaveURL(/\/add\?role=witness$/);
      await expect(page.getByRole('radio', { name: /Witness/ })).toBeChecked();
      await expect(page.getByText('Where can the witness run?')).toBeVisible();
      await expect(page.getByText(/A cheap rented server/)).toBeVisible();
      await page.getByRole('button', { name: /Make an invite code/ }).click();
      await expect(page.getByRole('heading', { name: 'On the witness computer' })).toBeVisible();
      const line = page.locator('#paste-line pre');
      await expect(line).toHaveText(/^\$ sudo coyote service install && echo coyote-[a-z0-9]+ \| sudo coyote witness$/);
      await expect(page.getByRole('tab', { name: 'Windows' })).toHaveCount(0);
      await expect(page.getByText(/service install;/)).toHaveCount(0);
      await page.getByRole('tab', { name: 'Docker on Linux' }).click();
      await expect(line).toHaveText(/--restart unless-stopped .*--network host .* setup; echo coyote-[a-z0-9]+ \| docker exec -i coyote-witness coyote witness$/);
      await expect(page.getByText(/Needs Docker on Linux/)).toBeVisible();
      await page.getByRole('tab', { name: 'Docker Desktop' }).click();
      await expect(line).toHaveText(/^\$ docker run -d --name coyote-witness --hostname "\$\(hostname\)" --restart unless-stopped --stop-timeout 120 -p 7481:7481 -v coyote-witness:\/data \S+ setup; echo coyote-[a-z0-9]+ \| docker exec -i coyote-witness coyote witness$/);
      await expect(page.getByText(/your database finds the address it sees that computer at/)).toBeVisible();
      await expect(page.getByText('Mac Terminal, or PowerShell on Windows')).toBeVisible();
      await expect(page.getByText(/in PowerShell on Windows \(not cmd\)/)).toBeVisible();
      await page.getByRole('tab', { name: 'Linux', exact: true }).click();
      await expect(page.getByText('On a Mac or Windows: use the Docker Desktop line, or the window-only line below.')).toBeVisible();
      await expect(page.getByText(/Raspberry/)).toHaveCount(0);
      await page.getByText('Mac, Windows or Linux, in that window only (no administrator rights needed)').click();
      await expect(page.getByText(/Paste it in Terminal, PowerShell or cmd\. It stops when the window closes; on a Mac or Windows, the Docker Desktop line is the way to have it start again by itself\./)).toBeVisible();
      await expect(page.locator('details pre').first()).toHaveText(/^\$ echo coyote-[a-z0-9]+ \| coyote witness$/);
      await axe(page, `add witness ${width} ${theme}`);
      await noOverflow(page, `add witness ${width} ${theme}`);
      await shot(page, `easyadd-witness-${width}-${theme}`);
      expect(problems).toEqual([]);
    });
  }
}

test('one computer → add a second computer: Data computer is chosen, the line joins and copies', async ({ page, request }) => {
  const problems = watchConsole(page);
  await scenario(request, 'single');
  await page.setViewportSize({ width: 1280, height: 1000 });
  await signIn(page);
  await expect(page.getByText('If node-a stops, the database stops until it is back.')).toBeVisible();
  await page.getByRole('link', { name: 'Add a second computer' }).click();
  await expect(page).toHaveURL(/\/add\?role=data$/);
  await expect(page.getByRole('radio', { name: /Data computer/ })).toBeChecked();
  await expect(page.getByText('Where can the witness run?')).toHaveCount(0);
  await page.getByRole('button', { name: /Make an invite code/ }).click();
  await expect(page.getByRole('heading', { name: 'On the new computer' })).toBeVisible();
  await expect(page.getByText(/It joins, copies the data and starts again by itself after a restart\./)).toBeVisible();
  await expect(page.locator('#paste-line pre')).toHaveText(/\| sudo coyote join$/);
  await axe(page, 'add data one-line');
  await shot(page, 'easyadd-data-1280-light');
  expect(problems).toEqual([]);
});

test('in Docker the Docker line comes first', async ({ page, request }) => {
  await scenario(request, 'docker');
  await page.setViewportSize({ width: 1280, height: 1000 });
  await signIn(page, '/add');
  await page.getByRole('button', { name: /Make an invite code/ }).click();
  await expect(page.getByRole('tab', { name: 'Docker on Linux' })).toHaveAttribute('aria-selected', 'true');
  await expect(page.locator('#paste-line pre')).toHaveText(/docker exec -i coyote-witness coyote witness$/); // two computers: a witness is recommended
  await page.getByText('Prefer the setup page?').click();
  await expect(page.getByText('Easiest: its setup page')).toBeVisible();
  await axe(page, 'add docker one-line');
});
