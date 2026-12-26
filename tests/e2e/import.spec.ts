import { test, expect } from '@playwright/test';
import path from 'node:path';
import { learnerState } from './helpers';

// The learner imports, so the package's note types can't clash with the owner's Basic and Cloze.
test.use({ storageState: learnerState });

const fixture = path.join(__dirname, '..', 'fixtures', 'apkg', 'mathematics-schema18.apkg');

test('an imported package lands on a deck that shows its notes', async ({ page }) => {
  await page.goto('/decks');
  await page.getByRole('button', { name: 'Import' }).click();
  await page.getByLabel('.apkg or .colpkg file').setInputFiles(fixture);
  await page.getByRole('button', { name: 'Import' }).click();

  await expect(page).toHaveURL(/\/decks\/[0-9a-f-]{36}$/);
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Limits, Functions, Continuity');
  await expect(page.getByText('9 notes, 11 cards')).toBeVisible();

  await page.locator('#notes summary').click();
  await expect(page.getByRole('cell', { name: 'log x + log y =' })).toBeVisible();
  await page.getByRole('row', { name: /Cloze/ }).getByRole('link', { name: 'Edit' }).click();
  await expect(page.locator('textarea[name="field[]"]').first()).toHaveValue('{{c1::1}} + {{c2::1}} = {{c3::2}}');
});

test('a file that is not a package shows an error', async ({ page }) => {
  await page.goto('/import');
  await page.getByLabel('.apkg or .colpkg file').setInputFiles({
    name: 'not-a-package.apkg',
    mimeType: 'application/octet-stream',
    buffer: Buffer.from('not a zip file'),
  });
  await page.getByRole('button', { name: 'Import' }).click();

  await expect(page.getByText('Could not read package')).toBeVisible();
  await expect(page).toHaveURL(/\/import\?u=/);
});
