import { test, expect } from '@playwright/test';
import { createDeck, ownerState } from './helpers';

test.use({ storageState: ownerState });

test('a cloze note can be added with the button, previewed, saved and edited', async ({ page }) => {
  await createDeck(page, `E2E Editor ${Date.now()}`);
  await page.getByRole('button', { name: 'Add note' }).click();
  await page.getByLabel('Note type').selectOption({ label: 'Cloze' });
  await page.getByRole('button', { name: 'Continue' }).click();

  const text = page.locator('textarea[name="field[]"]').first();
  const sentence = 'The capital of France is Paris';
  await text.fill(sentence);
  await text.evaluate((el: HTMLTextAreaElement, word) => {
    const start = el.value.indexOf(word);
    el.setSelectionRange(start, start + word.length);
  }, 'Paris');
  await page.getByRole('button', { name: 'Add cloze deletion' }).first().click();
  await expect(text).toHaveValue('The capital of France is {{c1::Paris}}');

  await page.getByRole('button', { name: 'Preview' }).click();
  const preview = page.locator('#note-preview');
  await expect(preview.locator('.card-question')).toContainText('The capital of France is [...]');
  await expect(preview.locator('.card-answer')).toContainText('The capital of France is Paris');

  await page.getByRole('button', { name: 'Add note' }).click();
  await expect(page).toHaveURL(/\/decks\/[0-9a-f-]{36}$/);
  await page.locator('#notes summary').click();
  await expect(page.getByRole('cell', { name: 'The capital of France is {{c1::Paris}}' })).toBeVisible();

  await page.getByRole('link', { name: 'Edit', exact: true }).click();
  await expect(text).toHaveValue('The capital of France is {{c1::Paris}}');
  await text.fill('The capital of Italy is {{c1::Rome}}');
  await page.getByRole('button', { name: 'Save' }).click();

  await expect(page).toHaveURL(/\/decks\/[0-9a-f-]{36}$/);
  await page.locator('#notes summary').click();
  await expect(page.getByRole('cell', { name: 'The capital of Italy is {{c1::Rome}}' })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'The capital of France is {{c1::Paris}}' })).toHaveCount(0);
});

// Why pages have no Cache-Control: no-store: it would lose this, and switched_account.html counts on it (#358).
test('Back keeps what was typed in a form', async ({ page }) => {
  await page.goto('/decks/new');
  await page.fill('#name', 'Half typed');
  await page.goto('/decks');
  await page.goBack();
  await expect(page.locator('#name')).toHaveValue('Half typed');
});
