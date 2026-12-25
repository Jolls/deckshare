import { test, expect, type Page } from '@playwright/test';
import { ownerState, studyWith } from './helpers';

// {{type:ci:...}}, {{type:nc:...}} and {{type:cloze:...}} (#342): the comparison itself runs only in
// web/static/review.js. Plain {{type:Field}} is covered in review-grading.spec.ts.

test.use({ storageState: ownerState });

// Types an answer to the card asking `question`, reveals it, and reads the comparison.
async function answer(page: Page, question: string, typed: string) {
  const stage = page.locator('#review-stage');
  await expect(stage.locator('.card-question')).toContainText(question);
  await stage.locator('input.type-answer').fill(typed);
  await page.keyboard.press('Enter');
  await expect(stage).toHaveAttribute('data-revealed', 'true');
  const marked = (cls: string) =>
    stage.locator(`.card-answer .${cls}`).allInnerTexts().then((t) => t.join(''));
  const result = { good: await marked('typeGood'), bad: await marked('typeBad'), missed: await marked('typeMissed') };
  await page.keyboard.press('Digit4'); // Easy: never requeues
  return result;
}

test('type:ci ignores case and shows the answer as written', async ({ page }) => {
  await studyWith(page, '{{type:ci:Back}}', [['One', 'Paris'], ['Two', 'Paris'], ['Three', 'élite']]);
  expect(await answer(page, 'One', 'pARIS')).toEqual({ good: 'Paris', bad: '', missed: '' });
  expect(await answer(page, 'Two', 'pariz')).toEqual({ good: 'pariPari', bad: 'z', missed: 's' });
  expect(await answer(page, 'Three', 'elite')).toEqual({ good: 'litelite', bad: 'e', missed: 'é' });
});

test('type:nc ignores accents but not case', async ({ page }) => {
  await studyWith(page, '{{type:nc:Back}}', [['One', 'élite'], ['Two', 'بَطِّيخ'], ['Three', 'Élite']]);
  expect(await answer(page, 'One', 'elite')).toEqual({ good: 'élite', bad: '', missed: '' });
  expect(await answer(page, 'Two', 'بطيخ')).toEqual({ good: 'بَطِّيخ', bad: '', missed: '' });
  expect(await answer(page, 'Three', 'elite')).toEqual({ good: 'litelite', bad: 'e', missed: 'É' });
});

test('type:cloze asks for the hidden text, and combines with ci and nc', async ({ page }) => {
  await studyWith(
    page,
    '{{cloze:Back}} {{type:cloze:nc:ci:Back}}',
    [['One', '{{c1::Élan}} and {{c1::Vital::hint}}'], ['Two', '{{c1::Red}}, {{c1::Red}}']],
    true,
  );
  expect(await answer(page, 'One', 'elan, vital')).toEqual({ good: 'Élan, Vital', bad: '', missed: '' });
  expect(await answer(page, 'Two', 'red')).toEqual({ good: 'Red', bad: '', missed: '' });
});
