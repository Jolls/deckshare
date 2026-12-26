import { test, expect, type Page } from '@playwright/test';
import { addBasicNote, createDeck, hidePage, ownerState, studyWith } from './helpers';

// Undoing the last grade (#343): the reviewer holds the newest grade unsent until something else
// happens, and these cover both sides of that: what Undo restores, and when the grade goes out.

test.use({ storageState: ownerState });

const stage = (page: Page) => page.locator('#review-stage');
const question = (page: Page) => page.locator('#review-stage .card-question');
const easyLabel = (page: Page) => page.locator('[data-interval-for="4"]');
const undoButton = (page: Page) => page.getByRole('button', { name: 'Undo' });
const done = (page: Page) => page.locator('#review-done');
const progress = (page: Page) =>
  page.locator('#study-progress').evaluate((el: HTMLProgressElement) => `${el.value}/${el.max}`);
const isBatch = (url: string) => new URL(url).pathname === '/api/reviews/batch';

// A new deck with one card per question, open in the reviewer. Returns the deck's URL.
async function study(page: Page, ...questions: string[]) {
  await createDeck(page, `Undo ${Date.now()} ${Math.floor(Math.random() * 1e6)}`);
  const deckURL = page.url();
  for (const q of questions) await addBasicNote(page, q, 'Answer');
  await page.goto(`${deckURL}/review`);
  await expect(stage(page)).toBeVisible();
  return deckURL;
}

async function gradeWith(page: Page, q: string, key: string) {
  await expect(question(page)).toContainText(q);
  await page.keyboard.press('Space');
  await page.keyboard.press(key);
}

async function undo(page: Page) {
  await expect(undoButton(page)).toBeEnabled();
  await undoButton(page).click();
}

// Events sent by fetch. A pagehide beacon's body is not visible here.
function sentEvents(page: Page) {
  const events: { cardId: string; rating: number }[] = [];
  page.on('request', (req) => {
    if (isBatch(req.url())) events.push(...JSON.parse(req.postData() ?? '{}').events);
  });
  return events;
}

// The server has the grade once the deck has nothing left to show.
async function expectReviewed(page: Page, deckURL: string) {
  await expect(async () => {
    await page.goto(`${deckURL}/review`);
    await expect(done(page)).toBeVisible({ timeout: 1000 });
    await expect(stage(page)).toBeHidden({ timeout: 1000 });
  }).toPass({ timeout: 10000 });
}

test('a grade survives leaving the page', async ({ page }) => {
  const deckURL = await study(page, 'Q1');
  await gradeWith(page, 'Q1', 'Digit4');
  await page.goto('/decks');
  await expectReviewed(page, deckURL);
});

test('a requeued card shows refreshed intervals', async ({ page }) => {
  await study(page, 'Q1', 'Q2');
  await page.keyboard.press('Space');
  const before = (await easyLabel(page).textContent()) ?? '';
  await page.keyboard.press('Digit1');
  await gradeWith(page, 'Q2', 'Digit4');
  await expect(question(page)).toContainText('Q1');
  await expect(easyLabel(page)).not.toHaveText(before);
});

test('a card that comes straight back is sent and relabelled', async ({ page }) => {
  await study(page, 'Q1');
  const events = sentEvents(page);
  await page.keyboard.press('Space');
  const before = (await easyLabel(page).textContent()) ?? '';
  await page.keyboard.press('Digit1');
  await expect.poll(() => events.length, { timeout: 3000 }).toBe(1);
  expect(events[0].rating).toBe(1);
  await expect(question(page)).toContainText('Q1');
  await expect(easyLabel(page)).not.toHaveText(before);
});

test('undo keys are left to a focused text box', async ({ page }) => {
  await studyWith(page, '{{type:Back}}', [['One', 'Paris']]);
  const box = stage(page).locator('input.type-answer');
  await expect(box).toBeFocused();
  await page.keyboard.type('z');
  await expect(box).toHaveValue('z');
  await page.evaluate(() => {
    window.addEventListener('keydown', (e) => {
      if (e.key === 'z') document.body.dataset.zPrevented = String(e.defaultPrevented);
    });
  });
  await page.keyboard.press('Control+z');
  await expect(page.locator('body')).toHaveAttribute('data-z-prevented', 'false');
});

test('undo then regrade sends one event', async ({ page }) => {
  await study(page, 'Q1', 'Q2');
  const events = sentEvents(page);
  await gradeWith(page, 'Q1', 'Digit3');
  await undo(page);
  await expect(question(page)).toContainText('Q1');
  await expect(stage(page)).toHaveAttribute('data-revealed', 'false');
  await expect(stage(page).locator('.card-answer')).toBeHidden();

  await gradeWith(page, 'Q1', 'Digit4');
  await gradeWith(page, 'Q2', 'Digit4');
  await hidePage(page);
  await expect.poll(() => events.length).toBe(2);
  expect(events.map((e) => e.rating)).toEqual([4, 4]);
  expect(events[0].cardId).not.toBe(events[1].cardId);
});

test('undoing an Again removes the repeat', async ({ page }) => {
  await study(page, 'Q1', 'Q2');
  await gradeWith(page, 'Q1', 'Digit1');
  await undo(page);
  await expect(question(page)).toContainText('Q1');
  expect(await progress(page)).toBe('0/2');

  await gradeWith(page, 'Q1', 'Digit4');
  await gradeWith(page, 'Q2', 'Digit4');
  await expect(done(page)).toBeVisible();
  expect(await progress(page)).toBe('2/2');
});

test('Z and Ctrl+Z undo', async ({ page }) => {
  await study(page, 'Q1', 'Q2');
  for (const key of ['z', 'Control+z']) {
    await gradeWith(page, 'Q1', 'Digit3');
    await expect(question(page)).toContainText('Q2');
    await page.keyboard.press(key);
    await expect(question(page)).toContainText('Q1');
  }
});

test('undo works from the Done screen', async ({ page }) => {
  await study(page, 'Q1');
  const events = sentEvents(page);
  await expect(undoButton(page)).toBeDisabled();
  await gradeWith(page, 'Q1', 'Digit4');
  await expect(done(page)).toBeVisible();
  await undo(page);
  await expect(done(page)).toBeHidden();
  await expect(stage(page)).toBeVisible();
  expect(await progress(page)).toBe('0/1');
  await expect(undoButton(page)).toBeDisabled();
  expect(events).toHaveLength(0);
});

test('hiding the tab sends the held grade', async ({ page }) => {
  await study(page, 'Q1');
  const events = sentEvents(page);
  await gradeWith(page, 'Q1', 'Digit4');
  await page.waitForTimeout(2500); // longer than FLUSH_DEBOUNCE_MS (review.js)
  expect(events).toHaveLength(0);
  await hidePage(page);
  await expect.poll(() => events.length).toBe(1);
  await expect(undoButton(page)).toBeDisabled();
});

test('leaving the page sends the held grade', async ({ page }) => {
  const deckURL = await study(page, 'Q1');
  const events = sentEvents(page);
  await gradeWith(page, 'Q1', 'Digit4');
  await page.waitForTimeout(2500);
  expect(events).toHaveLength(0);
  await page.goto('/decks');
  await expectReviewed(page, deckURL);
});

test('Keep studying sends the held grade first', async ({ page }) => {
  await study(page, 'Q1');
  const log: string[] = [];
  page.on('requestfinished', (req) => {
    if (isBatch(req.url())) log.push('batch finished');
  });
  page.on('request', (req) => {
    if (new URL(req.url()).pathname === '/api/reviews/next') log.push('next requested');
  });
  await gradeWith(page, 'Q1', 'Digit4');
  await page.waitForTimeout(2500);
  expect(log).toEqual([]);
  await page.getByRole('button', { name: 'Keep studying' }).click();
  await expect.poll(() => log).toEqual(['batch finished', 'next requested']);
  await expect(undoButton(page)).toBeDisabled();
});

test('a card that comes straight back cannot be undone', async ({ page }) => {
  await study(page, 'Q1');
  const events = sentEvents(page);
  await gradeWith(page, 'Q1', 'Digit1');
  await expect.poll(() => events.length, { timeout: 3000 }).toBe(1);
  await expect(undoButton(page)).toBeDisabled();
});

test('an undone repeat shows current intervals', async ({ page }) => {
  await study(page, 'Q1', 'Q2');
  let open = () => {};
  const gate = new Promise<void>((resolve) => (open = resolve));
  let posts = 0;
  await page.route('**/api/reviews/batch*', async (route) => {
    if (++posts === 1) await gate;
    await route.continue();
  });

  await page.keyboard.press('Space');
  const before = (await easyLabel(page).textContent()) ?? '';
  await page.keyboard.press('Digit1');
  await gradeWith(page, 'Q2', 'Digit4'); // sends Q1's Again, held at the gate
  await gradeWith(page, 'Q1', 'Digit3');
  await expect(done(page)).toBeVisible();

  const second = page.waitForRequest((req) => isBatch(req.url()));
  open();
  await second; // so the first has settled
  await undo(page);
  await expect(question(page)).toContainText('Q1');
  await expect(easyLabel(page)).not.toHaveText(before);
});

// Nothing is sent, so the cards of other specs' decks in the mix are left as they were.
test('Study All can undo', async ({ page }) => {
  await createDeck(page, `Undo all ${Date.now()}`);
  await addBasicNote(page, 'Question', 'Answer');
  await page.goto('/study');
  await expect(stage(page)).toBeVisible();
  const cardId = (await stage(page).getAttribute('data-card-id')) ?? '';
  // Another spec's typed-answer card can come first, and Space would go into its text box.
  await page.keyboard.press((await stage(page).locator('input.type-answer').count()) ? 'Enter' : 'Space');
  await expect(stage(page)).toHaveAttribute('data-revealed', 'true');
  await page.keyboard.press('Digit4');
  await undo(page);
  await expect(stage(page)).toHaveAttribute('data-card-id', cardId);
});

test('shortcuts list undo', async ({ page }) => {
  await study(page, 'Q1');
  await expect(page.locator('.shortcuts')).toContainText('Ctrl');
  await expect(page.locator('.shortcuts')).toContainText('undo');
});
