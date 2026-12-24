import { test, expect, type Page } from '@playwright/test';

// Drives a real browser through signup -> deck -> note -> review, the path CLAUDE.md §10
// priority 6 and issue #100 want covered: nothing else in the repo exercises web/static/review.js
// against a live server, so a wiring regression there (keybindings, the flush debounce, the
// Origin/CSRF-carrying fetch) would ship undetected.

const PASSWORD = 'correct-horse-battery-staple';
const throwawayEmail = () => `e2e-${Date.now()}-${Math.floor(Math.random() * 1e6)}@example.com`;

async function signUp(page: Page, email: string) {
  await page.goto('/signup');
  await page.fill('#email', email);
  await page.fill('#display_name', 'E2E Reviewer');
  await page.fill('#password', PASSWORD);
  await page.getByRole('button', { name: 'Sign up' }).click();
  await expect(page).toHaveURL(/\/decks$/);
}

// One account for every test that only looks at its own deck: sign-ups are limited to 5 per IP
// per window (internal/auth/auth.go), which a user per test plus CI's retry would exhaust.
let sharedEmail = '';
async function signInShared(page: Page) {
  if (!sharedEmail) {
    const email = throwawayEmail();
    await signUp(page, email);
    sharedEmail = email;
    return;
  }
  await page.goto('/login');
  await page.fill('#email', sharedEmail);
  await page.fill('#password', PASSWORD);
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page).toHaveURL(/\/decks$/);
}

async function createDeck(page: Page, deckName: string) {
  await page.goto('/decks/new');
  await page.fill('#name', deckName);
  await page.getByRole('button', { name: 'Create deck' }).click();
  await expect(page).toHaveURL(/\/decks\/[0-9a-f-]{36}$/);
}

// Starts and ends on the deck page. Basic/Cloze are auto-seeded on signup
// (internal/auth/notetypes.go); one Basic note is one New card, due immediately.
async function addBasicNote(page: Page, front: string, back: string) {
  await page.getByRole('button', { name: 'Add note' }).click();
  await page.getByLabel('Note type').selectOption({ label: 'Basic' });
  await page.getByRole('button', { name: 'Continue' }).click();

  const fields = page.locator('textarea[name="field[]"]');
  await fields.nth(0).fill(front);
  await fields.nth(1).fill(back);
  await page.getByRole('button', { name: 'Add note' }).click();
  await expect(page).toHaveURL(/\/decks\/[0-9a-f-]{36}$/);
}

async function createDeckWithDueCard(page: Page, deckName: string) {
  await createDeck(page, deckName);
  await addBasicNote(page, 'What is the capital of France?', 'Paris');
}

test('keyboard grading POSTs the batch within the flush debounce window', async ({ page }) => {
  await signInShared(page);
  await createDeckWithDueCard(page, `E2E Deck ${Date.now()}`);

  await page.getByRole('button', { name: 'Study' }).click();
  await expect(page).toHaveURL(/\/review$/);

  const stage = page.locator('#review-stage');
  await stage.waitFor({ state: 'visible' });

  await page.keyboard.press('Space'); // reveal
  await expect(stage).toHaveAttribute('data-revealed', 'true');

  const batchResponse = page.waitForResponse(
    (res) => new URL(res.url()).pathname === '/api/reviews/batch' && res.request().method() === 'POST',
    { timeout: 3000 }, // FLUSH_DEBOUNCE_MS (review.js) is 2000ms
  );
  await page.keyboard.press('Digit3'); // grade: Good

  const response = await batchResponse;
  expect(response.status()).toBe(200);

  const sentEvents = JSON.parse(response.request().postData() ?? '{}').events;
  const body = await response.json();
  const result = body.results.find((r: { id: string }) => r.id === sentEvents[0].id);

  expect(result).toBeTruthy();
  expect(result.status).toBe('applied');

  // #178: the grade POST carries the acting account id, and the server accepted it (200 above).
  const sentURL = new URL(response.url());
  expect(sentURL.searchParams.get('u')).toMatch(/^[0-9a-f-]{36}$/);
});

// #330: Study All mixes decks, so each report must be filed against the deck of the card on
// screen, not one deck for the whole page.
test("Study All reports a problem against the card's own deck", async ({ page }) => {
  await signUp(page, throwawayEmail());
  const deckURLs: Record<string, string> = {};
  for (const name of ['Alpha', 'Beta']) {
    await createDeck(page, name);
    await addBasicNote(page, `Question ${name}`, 'Answer');
    deckURLs[name] = page.url();
  }

  await page.goto('/study');
  const stage = page.locator('#review-stage');
  const seen: string[] = [];
  for (let i = 0; i < 2; i++) {
    await stage.waitFor({ state: 'visible' });
    // The mix is shuffled: read which deck's card this is rather than assuming an order.
    const question = (await stage.locator('.card-question').innerText()).trim();
    seen.push(question);
    await stage.getByRole('button', { name: 'Report a problem' }).click();
    await stage.locator('[data-flag-comment]').fill(`Typo in ${question}`);
    await stage.getByRole('button', { name: 'Submit' }).click();
    await expect(stage.locator('[data-flag-status]')).toHaveText('Flagged ✓');

    await page.keyboard.press('Space');
    await page.keyboard.press('Digit4'); // Easy: never requeues
  }
  expect(seen.sort()).toEqual(['Question Alpha', 'Question Beta']);

  for (const [name, other] of [['Alpha', 'Beta'], ['Beta', 'Alpha']]) {
    await page.goto(`${deckURLs[name]}/flags`);
    await expect(page.getByText(`Typo in Question ${name}`)).toBeVisible();
    await expect(page.getByText(`Typo in Question ${other}`)).toHaveCount(0);
  }
});

// #331: a card that comes back this session is not finished, so Again holds the bar still.
test('progress bar holds on a repeat and ends full', async ({ page }) => {
  await signInShared(page);
  await createDeck(page, `E2E Progress ${Date.now()}`);
  await addBasicNote(page, 'Question one', 'Answer');
  await addBasicNote(page, 'Question two', 'Answer');
  await page.getByRole('button', { name: 'Study' }).click();

  const question = page.locator('#review-stage .card-question');
  const bar = page.locator('#study-progress');
  const progress = () => bar.evaluate((el: HTMLProgressElement) => `${el.value}/${el.max}`);
  const gradeWith = async (key: string) => {
    await page.keyboard.press('Space');
    await page.keyboard.press(key);
  };

  await expect(question).toContainText('Question one');
  await expect(bar).toBeVisible();
  expect(await progress()).toBe('0/2');

  await gradeWith('Digit1'); // Again: comes back after card two
  await expect(question).toContainText('Question two');
  expect(await progress()).toBe('0/2');

  await gradeWith('Digit3');
  await expect(question).toContainText('Question one');
  expect(await progress()).toBe('1/2');

  await gradeWith('Digit3');
  await expect(page.getByText('No more cards due')).toBeVisible();
  expect(await progress()).toBe('2/2');
});

// #331: an extra round bigger than one 20-card batch drops the bar back once, up front, and not
// again when its next batch arrives.
test('Keep studying adds the whole extra round to the progress bar', async ({ page, baseURL }) => {
  const perDay = 21;
  await signInShared(page);
  await createDeck(page, `E2E Extra ${Date.now()}`);
  const deckURL = page.url();

  // Seeded by request, not through the form: 42 notes through the UI is most of a minute.
  await page.getByRole('button', { name: 'Add note' }).click();
  const noteType = (await page.getByLabel('Note type').locator('option', { hasText: 'Basic' }).first().getAttribute('value')) ?? '';
  const post = async (path: string, fields: [string, string][]) => {
    const res = await page.request.post(`${deckURL}${path}`, {
      headers: { Origin: baseURL!, 'Content-Type': 'application/x-www-form-urlencoded' },
      data: new URLSearchParams(fields).toString(),
    });
    expect(res.ok()).toBe(true);
  };
  await post('/edit', [['name', 'Extra'], ['description', ''], ['new_per_day', `${perDay}`], ['rev_per_day', `${perDay}`]]);
  for (let i = 0; i < perDay * 2; i++) {
    await post('/notes', [['note_type_id', noteType], ['field[]', `Q${i}`], ['field[]', 'A']]);
  }

  await page.goto(`${deckURL}/review`);
  const stage = page.locator('#review-stage');
  const bar = page.locator('#study-progress');
  const progress = () => bar.evaluate((el: HTMLProgressElement) => `${el.value}/${el.max}`);
  const gradeOne = async () => {
    await expect(stage).toBeVisible();
    await page.keyboard.press('Space');
    await page.keyboard.press('Digit4'); // Easy: never requeues
  };

  expect(await progress()).toBe(`0/${perDay}`);
  for (let i = 0; i < perDay; i++) await gradeOne();
  await expect(page.getByText('No more cards due')).toBeVisible();
  expect(await progress()).toBe(`${perDay}/${perDay}`);

  // Clicked straight away, with the last grades still inside the flush debounce: the round must be
  // sized after they land, or the server counts those cards as left too.
  await page.getByRole('button', { name: 'Keep studying' }).click();
  await expect(stage).toBeVisible();
  for (let i = 0; i < perDay; i++) {
    expect(await progress()).toBe(`${perDay + i}/${perDay * 2}`);
    await gradeOne();
  }
  await expect(page.getByText('No more cards due')).toBeVisible();
  expect(await progress()).toBe(`${perDay * 2}/${perDay * 2}`);
});
