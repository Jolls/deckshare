# Release notes

User-facing changes, newest first. Plain language: what a learner or instructor can now do.
Embedded in the binary and shown at `/release-notes` (#266). One `## [x.y.z] - date` section per
user-facing release, covering everything since the previous one; the patch releases in between
don't get sections of their own. Under it, `### New features`, `### Bug fixes` and
`### Security` (omit empty ones), each a list of `- Title: what changed` bullets (a bullet may
continue on indented lines). The section's version must also appear in `CHANGELOG.md`.

## [0.3.46] - 2026-12-27

### New features
- Other clozes marked: On the answer side of a cloze card, the words tested by the note's other
  cards have a dotted underline, including ones nested inside the answer.
- Undo: Pressed the wrong rating? Undo, or the Z key, brings the last card back so you can grade it
  again.
- Study streak: See how many days in a row you've studied, and fill a five-point star each day.
  Point at or tap the star to see what each point means and what's left to earn today.
  Every 7 days studied earns a save that covers a missed day, and you can take weekends off in
  Settings.
- Colour scheme and accent: Light, Dark or Auto, plus eight accent colours, under Appearance in
  Settings. Cards follow the scheme too.
- Study progress bar: See how far through today's cards you are, in a single deck or in Study All.
- Report a problem in Study All: Tell a deck's editors about a bad card without leaving Study All.
- Stats page: Your recall, pass rate, reviews and cards due, with charts.
- Upcoming reviews: The Stats page now shows how many cards are due each day for the next 30 days,
  and how many of your cards are new, being learned or in review.
- Typed answers: Cards that ask you to type the answer now show which characters you got right, wrong
  or missed. Press Enter to check your answer.
- More typed answers: Cards can now ignore capital letters or accents in what you type, or ask for the
  hidden words of a cloze card.
- Right-to-left fields: Mark a note type's field as right-to-left, and its text box runs that way when
  you write notes.
- Sort field: Choose which field a note type's notes are listed by.
- Edit while studying: If you can edit a deck, Edit note (or the E key) opens the card's note in a new
  tab, and your study session stays where it was.
- Keyboard shortcuts: The study page now lists them under the card.
- Nested decks: Decks with names like Spanish::Verbs now appear indented under their parent deck.
- Browse notes: Search the notes in all your decks by text, tag or deck, from Browse notes on the decks
  page or Search notes on a deck.
- Export all decks: Download every deck you own, with your progress, images and audio, as one file from
  the Decks page. Decks shared with you are not included.
- Export with shared decks: The same, plus every deck shared with you and your own progress on it. If a
  shared deck has the same name as one of yours, it gets a number, like Spanish (2).
- Note preview: Editing a note now shows its preview, images included, as soon as the page opens.
- Switch accounts: Sign in to more than one account in the same browser and switch between them from
  your name at the top of the page, with no password. Lock your browser when you step away.
- Lock: Choose Lock from the menu under your name to lock every account signed in on the browser. To
  come back, click your name and enter your password. Other open tabs go to the lock screen too, and
  text you haven't saved in them is lost.
- Release notes: This page, and a bar that appears after an update.
- Password reset links: An admin can generate a one-time link if you forget your password.
- No suspending or burying: Every card in a deck comes up in study, including any you had suspended or
  buried. Cards you suspended in Anki are active once imported, and the deck page tells you how many
  there were. If something is wrong with a card, use Report a problem.
- Closed instances: Sign-ups can be turned off.

### Bug fixes
- Daily limit: A study session now stops at the deck's daily limit instead of running past it.
  Learning cards still come on top.
- Recall: Cards you haven't answered yet no longer lower the Recall figure on the Stats page and the
  instructor dashboard.
- Keep studying: Pressing it right after your last card no longer leaves you with a blank page.
- SVG images: Decks that use `.svg` images, such as flag decks, now display them instead of a
  broken image, with no need to clear your browser's cache.
- Image names: Images with spaces or accented characters in their file names now display.
- Moving notes: A note's images and audio now follow it when you move it to another deck.
- Cards you add yourself: They now join the end of the deck's new-card queue in the order you
  added them, and keep that order when you export the deck.
- Importing a deck no longer misreads out-of-range values in a review history, which could turn
  an odd rating into an "Again".
- The Settings page no longer shows a "no value" placeholder for your retention target or version
  after saving.
- Sort field: Saving a note type no longer changes which field its notes are listed by.
- Note lists: A deck's notes list, Browse notes, the flags page and the lapse hotspots now show plain
  text instead of HTML code. A note with only an image or a sound shows the file's name.
- Importing the same deck twice at once, such as by double-clicking Import, no longer shows an error.
- Tags from AI import: A tag of several words is now joined with underscores, like heart_failure, so
  you can search for it and remove it. Tags you already have are fixed too.
- Exporting a deck: The file now includes the deck's images and audio. Decks made with AI import can be
  exported too.
- Re-importing a deck you exported no longer counts your reviews twice.
- Importing from Anki: Deck descriptions and right-to-left fields are no longer lost when the file is in
  Anki's newer format.
- Cloze cards: A hidden word inside a link address, an image description or text with furigana no longer
  breaks the card, and a < sign in or before one no longer hides the text around it.
- Note types, tags and deck names now have sensible size limits.

### Security
- Switched accounts: If you send a form from a page you opened under another account, nothing is saved and
  a page tells you how to go back and send it from the right account.
- Changing your password also cancels any reset link still outstanding.
