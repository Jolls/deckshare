import { test, expect } from '@playwright/test';
import { addBasicNote, createDeck, emailOf, learnerState, ownerState } from './helpers';

test.use({ storageState: ownerState });

test('view access shows a deck without edit controls, and revoking removes it', async ({ page, browser }) => {
  const deckName = `E2E Shared ${Date.now()}`;
  await createDeck(page, deckName);
  const deckURL = page.url();
  await addBasicNote(page, 'Shared question', 'Shared answer');

  const learnerEmail = emailOf('learner');
  await page.getByRole('button', { name: 'Manage access' }).click();
  await page.getByLabel('Email').fill(learnerEmail);
  await expect(page.getByLabel('View', { exact: true })).toBeChecked();
  await page.getByRole('button', { name: 'Grant access' }).click();
  const collaborator = page.getByRole('row').filter({ hasText: learnerEmail });
  await expect(collaborator).toBeVisible();

  const learnerContext = await browser.newContext({ storageState: learnerState });
  const learner = await learnerContext.newPage();
  await learner.goto('/decks');
  await learner.getByRole('link', { name: deckName }).click();
  await expect(learner.getByRole('heading', { level: 1 })).toHaveText(deckName);
  for (const control of ['Add note', 'Edit deck', 'Manage access']) {
    await expect(learner.getByRole('button', { name: control })).toHaveCount(0);
  }
  expect((await learner.goto(`${deckURL}/access`))?.status()).toBe(404);
  await expect(learner.getByRole('heading', { name: 'Not found' })).toBeVisible();

  page.once('dialog', (dialog) => dialog.accept());
  await collaborator.getByRole('button', { name: 'Revoke' }).click();
  await expect(collaborator).toHaveCount(0);

  await learner.goto('/decks');
  await expect(learner.getByRole('heading', { name: 'Decks' })).toBeVisible();
  await expect(learner.getByRole('link', { name: deckName })).toHaveCount(0);
  expect((await learner.goto(deckURL))?.status()).toBe(404);
  await expect(learner.getByRole('heading', { name: 'Not found' })).toBeVisible();
  await learnerContext.close();
});
