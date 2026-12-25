import { test as setup } from '@playwright/test';
import { mkdirSync, writeFileSync } from 'node:fs';
import { authDir, emailFile, learnerState, ownerState, signUp, throwawayEmail } from './helpers';

// Two of the 5 sign-ups per IP per hour (internal/auth/auth.go); see README.md.
for (const [account, state] of [['owner', ownerState], ['learner', learnerState]] as const) {
  setup(`sign up the ${account}`, async ({ page }) => {
    const email = throwawayEmail();
    await signUp(page, email);
    mkdirSync(authDir, { recursive: true });
    writeFileSync(emailFile(account), email);
    await page.context().storageState({ path: state });
  });
}
