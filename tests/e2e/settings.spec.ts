import { test, expect } from '@playwright/test';
import { ownerState } from './helpers';

test.use({ storageState: ownerState });

// #218: settings values the handler didn't pass to the template rendered blank or as "<no value>".
test('settings renders its values and keeps changes across a reload', async ({ page }) => {
  await page.goto('/settings');
  await expect(page.getByRole('main').getByText(/^Version \d+\.\d+\.\d+/)).toBeVisible(); // the footer shows it too
  expect(await page.content()).not.toContain('no value');

  const name = page.getByLabel('Name', { exact: true });
  const retention = page.getByLabel('Desired retention');
  await expect(retention).toHaveValue(/^0\.\d+$/);

  // Both differ from what is there now, so a retry or repeat can't pass on an earlier run's save.
  const newName = `E2E Owner ${Date.now()}`;
  const newRetention = (await retention.inputValue()) === '0.85' ? '0.87' : '0.85';

  await name.fill(newName);
  await page.getByRole('button', { name: 'Update profile' }).click();
  await expect(page.getByText('Profile updated')).toBeVisible();
  await retention.fill(newRetention);
  await page.getByRole('button', { name: 'Update retention target' }).click();
  await expect(retention).toHaveValue(newRetention);

  await page.goto('/settings');
  await expect(name).toHaveValue(newName);
  await expect(retention).toHaveValue(newRetention);
});
