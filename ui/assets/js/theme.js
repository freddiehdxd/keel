/*
 * Keel theme, applied before the page is painted.
 *
 * The page follows the visitor's system setting unless they chose light or
 * dark with the theme switch. The choice is kept in this browser only. This
 * file is loaded in the <head> without "defer" so that a page never flashes
 * in the wrong theme; it is tiny for that reason. The switch itself is in
 * keel.js.
 */
(function () {
  'use strict';
  try {
    var theme = localStorage.getItem('keel-theme');
    if (theme === 'light' || theme === 'dark') {
      document.documentElement.setAttribute('data-theme', theme);
    }
  } catch (e) {
    // Storage is blocked: follow the system setting.
  }
})();
