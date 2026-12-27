import { expect, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import path from 'node:path';

// The two accounts accounts.setup.ts signs up once per run. Specs load a saved session with
// `test.use({ storageState: ownerState })` instead of signing up or logging in: both are rate
// limited per IP (internal/auth/auth.go).
export const authDir = path.join(__dirname, '.auth');
export const ownerState = path.join(authDir, 'owner.json');
export const learnerState = path.join(authDir, 'learner.json');
export const emailFile = (account: 'owner' | 'learner') => path.join(authDir, `${account}.email`);
export const emailOf = (account: 'owner' | 'learner') => readFileSync(emailFile(account), 'utf8');

export const PASSWORD = 'correct-horse-battery-staple';
export const throwawayEmail = () => `e2e-${Date.now()}-${Math.floor(Math.random() * 1e6)}@example.com`;

export async function signUp(page: Page, email: string, name = 'E2E Reviewer') {
  await page.goto('/signup');
  await page.fill('#email', email);
  await page.fill('#display_name', name);
  await page.fill('#password', PASSWORD);
  await page.getByRole('button', { name: 'Sign up' }).click();
  await expect(page).toHaveURL(/\/decks$/);
}

// Fills in the login form on the current page.
export async function logIn(page: Page, email: string) {
  await page.fill('#email', email);
  await page.fill('#password', PASSWORD);
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page).toHaveURL(/\/decks$/);
}

export async function createDeck(page: Page, deckName: string) {
  await page.goto('/decks/new');
  await page.fill('#name', deckName);
  await page.getByRole('button', { name: 'Create deck' }).click();
  await expect(page).toHaveURL(/\/decks\/[0-9a-f-]{36}$/);
}

// Starts and ends on the deck page. Basic/Cloze are auto-seeded on signup
// (internal/auth/notetypes.go); one Basic note is one New card, due immediately.
export async function addBasicNote(page: Page, front: string, back: string, noteType = 'Basic') {
  await page.getByRole('button', { name: 'Add note' }).click();
  await page.getByLabel('Note type').selectOption({ label: noteType });
  await page.getByRole('button', { name: 'Continue' }).click();

  const fields = page.locator('textarea[name="field[]"]');
  await fields.nth(0).fill(front);
  await fields.nth(1).fill(back);
  await page.getByRole('button', { name: 'Add note' }).click();
  await expect(page).toHaveURL(/\/decks\/[0-9a-f-]{36}$/);
}

// Starts a session on a new deck whose cards ask for the Back field through the given tag.
export async function studyWith(page: Page, tag: string, notes: [string, string][], cloze = false) {
  const name = `Typed ${tag.replace(/\W+/g, ' ')} ${Date.now()}`;
  await page.goto('/note-types/new');
  await page.fill('#name', name);
  if (cloze) await page.check('#is_cloze');
  await page.locator('input[name="field_name[]"]').nth(0).fill('Front');
  await page.locator('input[name="field_name[]"]').nth(1).fill('Back');
  await page.locator('input[name="template_name[]"]').fill('Card 1');
  await page.locator('textarea[name="qfmt[]"]').fill(`{{Front}}<br>${tag}`);
  await page.locator('textarea[name="afmt[]"]').fill(`{{Front}}<hr>${tag}`);
  await page.getByRole('button', { name: 'Create note type' }).click();
  await expect(page).not.toHaveURL(/\/note-types\/new$/);

  await createDeck(page, name);
  for (const [front, back] of notes) await addBasicNote(page, front, back, name);
  await page.getByRole('button', { name: 'Study' }).click();
  await expect(page.locator('#review-stage')).toBeVisible();
}

// What the reviewer sees when the tab is switched away.
export const hidePage = (page: Page) =>
  page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
    document.dispatchEvent(new Event('visibilitychange'));
  });
