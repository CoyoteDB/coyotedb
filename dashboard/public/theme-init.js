// Applies the theme before first paint (an external file, so the CSP needs no inline script):
// the person's saved choice, else the system's (light or dark).
(function () {
  var saved = null;
  try {
    saved = localStorage.getItem('coyote-theme');
  } catch {
    /* storage blocked: follow the system */
  }
  var dark = saved === 'dark' || (saved !== 'light' && !!window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
  if (dark) document.documentElement.dataset.theme = 'dark';
})();
