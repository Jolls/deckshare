import { test, expect, type Page } from '@playwright/test';
import { addBasicNote, createDeck, emailOf, logIn, PASSWORD } from './helpers';

// These log in through the form in a browser of their own instead of loading a saved session:
// joining a set ends the saved session's token.

async function openMenu(page: Page) {
  await page.locator('.account-switcher > summary').click();
  await expect(page.locator('#account-menu')).toContainText('(current)');
}

async function addLearner(page: Page) {
  await openMenu(page);
  await page.getByRole('link', { name: 'Add another account' }).click();
  await expect(page.getByRole('heading', { name: 'Add another account' })).toBeVisible();
  await logIn(page, emailOf('learner'));
}

const switchTo = async (page: Page, email: string) => {
  await openMenu(page);
  await page.locator('#account-menu li', { hasText: email }).getByRole('button', { name: /^Switch to/ }).click();
  await expect(page).toHaveURL(/\/decks$/);
};

test('switch between two accounts from the menu, then log one out', async ({ page }) => {
  const menu = page.locator('#account-menu');
  await page.goto('/login');
  await logIn(page, emailOf('owner'));
  await addLearner(page);

  await openMenu(page);
  await expect(menu).toContainText(`${emailOf('learner')} (current)`);
  await page.goto('/decks');

  await switchTo(page, emailOf('owner'));
  await openMenu(page);
  await expect(menu).toContainText(`${emailOf('owner')} (current)`);

  await menu.getByRole('button', { name: 'Log out', exact: true }).click();
  await expect(page).toHaveURL(/\/decks$/);
  await openMenu(page);
  await expect(menu).toContainText(`${emailOf('learner')} (current)`);
  await expect(menu).not.toContainText(emailOf('owner'));
});

test('a reviewer left open across a switch refuses a report and keeps its text', async ({ page, context }) => {
  await page.goto('/login');
  await logIn(page, emailOf('owner'));
  await addLearner(page);
  await switchTo(page, emailOf('owner'));
  await createDeck(page, `E2E Switched ${Date.now()}`);
  await addBasicNote(page, 'Question', 'Answer');
  await page.getByRole('button', { name: 'Study' }).click();
  const stage = page.locator('#review-stage');
  await expect(stage).toBeVisible();

  const other = await context.newPage();
  await other.goto('/decks');
  await switchTo(other, emailOf('learner'));

  await stage.getByRole('button', { name: 'Report a problem' }).click();
  await stage.locator('[data-flag-comment]').fill('Typo in the question');
  const refused = page.waitForResponse(r => r.url().includes('/cards/flags'));
  await stage.getByRole('button', { name: 'Submit' }).click();
  expect((await refused).status()).toBe(409);
  await expect(page.locator('#review-error')).toContainText('different account');
  await expect(stage.locator('[data-flag-comment]')).toBeVisible();
  await expect(stage.locator('[data-flag-comment]')).toHaveValue('Typo in the question');
});

test('a second click on Log in is ignored', async ({ page }) => {
  await page.goto('/login');
  await logIn(page, emailOf('owner'));
  await page.goto('/login?add=1');
  await page.fill('#email', emailOf('learner'));
  await page.fill('#password', PASSWORD);
  // Held back as on a slow connection, or the first login would be over before the second click.
  let sent = 0;
  await page.route('**/login', async (route) => {
    sent++;
    await new Promise((resolve) => setTimeout(resolve, 500));
    await route.continue().catch(() => {}); // the browser drops the first of two
  });
  // Not dblclick(), whose second submit Chrome drops by itself.
  await page.getByRole('button', { name: 'Log in' }).evaluate((button: HTMLButtonElement) => {
    button.click();
    setTimeout(() => button.click(), 100);
  });
  await expect(page).toHaveURL(/\/decks$/);
  expect(sent).toBe(1);
  await openMenu(page);
  await expect(page.locator('#account-menu')).toContainText(`${emailOf('learner')} (current)`);
  await expect(page.locator('#account-menu')).toContainText(emailOf('owner'));
});

test('a reviewer left open across a switch takes no cards for the other account', async ({ page, context }) => {
  await page.goto('/login');
  await logIn(page, emailOf('owner'));
  await addLearner(page);
  await switchTo(page, emailOf('owner'));
  await createDeck(page, `E2E Refill ${Date.now()}`);
  await addBasicNote(page, 'Question', 'Answer');
  await page.getByRole('button', { name: 'Study' }).click();
  await expect(page.locator('#review-stage')).toBeVisible();

  const other = await context.newPage();
  await other.goto('/decks');
  await switchTo(other, emailOf('learner'));

  const refill = page.waitForResponse(r => r.url().includes('/api/reviews/next'));
  await page.evaluate(() => document.body.dispatchEvent(new CustomEvent('refill-needed')));
  expect((await refill).status()).toBe(409);
  await expect(page.locator('#review-error')).toContainText('different account');
});
