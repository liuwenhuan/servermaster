// Sends a visitor of the site root to the page in their language.
(function () {
  var langs = (navigator.languages && navigator.languages.length ? navigator.languages : [navigator.language || 'en']);
  var pick = 'en';
  for (var i = 0; i < langs.length; i++) {
    var l = String(langs[i]).toLowerCase();
    if (l.indexOf('zh') === 0) { pick = /hant|tw|hk|mo/.test(l) ? 'zh-TW' : 'zh-CN'; break; }
    var base = l.split('-')[0];
    if (base === 'en' || base === 'es' || base === 'pt' || base === 'ru') { pick = base; break; }
  }
  try { var saved = localStorage.getItem('sm-lang'); if (saved) pick = saved; } catch (e) {}
  location.replace(pick + '/index.html');
})();
