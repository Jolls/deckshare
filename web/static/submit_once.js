// Ignores a second submit of the forms marked data-submit-once, such as a double click. A second "Add another
// account" would arrive after the first had replaced the session, and so lose the accounts already there.
(function () {
  'use strict';

  var sent = false;
  document.addEventListener('submit', function (evt) {
    if (!evt.target.hasAttribute('data-submit-once')) return;
    if (sent) evt.preventDefault();
    sent = true;
  });
  // The page can come back from the back/forward cache with the form already sent.
  window.addEventListener('pageshow', function () { sent = false; });
})();
