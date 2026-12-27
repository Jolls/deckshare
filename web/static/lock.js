// Locking (#180). The lock screen stores which lock is current. A signed-in page remembers the one it was
// first opened under, in its history entry, so it knows when a later lock has made it stale: at once in other
// open tabs, and when Back brings it out of a cache.
(function () {
  'use strict';

  var KEY = 'deckshare-lock'; // "<lock> <time stored>"
  var lock = document.currentScript.dataset.lock;
  if (lock) {
    if (stored().split(' ')[0] !== lock) localStorage.setItem(KEY, lock + ' ' + Date.now());
    return;
  }

  function stored() {
    return localStorage.getItem(KEY) || '';
  }

  // A page requested before a lock and shown after it would otherwise take the new lock for its own. Leaving
  // for nothing only costs a reload; the minute stops a clock that was set back from causing one after another.
  function loadedAcrossLock() {
    var age = Number(stored().split(' ')[1]) - (Date.now() - performance.now());
    return age > 0 && age < 60000;
  }

  var entry = history.state;
  if (!entry) {
    entry = { lock: loadedAcrossLock() ? 'stale' : stored() };
    history.replaceState(entry, '');
  }

  function leaveIfLocked() {
    if (stored() === entry.lock) return;
    document.documentElement.hidden = true;
    history.replaceState(null, ''); // replacing /decks with itself would keep the old state, and loop
    location.replace('/decks'); // the server sends it on to /lock while this browser is locked
  }

  leaveIfLocked();
  window.addEventListener('storage', leaveIfLocked);
  window.addEventListener('pageshow', leaveIfLocked);
})();
