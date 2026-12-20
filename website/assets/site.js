(function () {
  // language switch: same page in another language
  var sel = document.getElementById('lang');
  if (sel) sel.addEventListener('change', function () {
    try { localStorage.setItem('sm-lang', sel.value); } catch (e) {}
    location.href = '../' + sel.value + '/' + sel.getAttribute('data-page') + location.hash;
  });

  // copy buttons on code blocks
  document.querySelectorAll('pre.code').forEach(function (pre) {
    var t = (pre.getAttribute('data-copy') || 'Copy|Copied').split('|');
    var b = document.createElement('button');
    b.type = 'button'; b.className = 'copy'; b.textContent = t[0];
    b.addEventListener('click', function () {
      var text = pre.querySelector('code').textContent;
      var done = function () { b.textContent = t[1]; setTimeout(function () { b.textContent = t[0]; }, 1600); };
      if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(text).then(done, function () { sel_(pre); });
      else sel_(pre);
    });
    pre.appendChild(b);
  });
  function sel_(pre) {
    var r = document.createRange(); r.selectNodeContents(pre.querySelector('code'));
    var s = getSelection(); s.removeAllRanges(); s.addRange(r);
  }

  // screenshots open larger
  var box = null;
  function close() { if (box) { box.remove(); box = null; document.removeEventListener('keydown', onKey); } }
  function onKey(e) { if (e.key === 'Escape') close(); }
  document.addEventListener('click', function (e) {
    var im = e.target.closest && e.target.closest('img[data-zoom]');
    if (!im || im.closest('a')) return;
    box = document.createElement('div'); box.className = 'lightbox'; box.setAttribute('role', 'dialog');
    var big = document.createElement('img'); big.src = im.src; big.alt = im.alt;
    box.appendChild(big); box.addEventListener('click', close); document.body.appendChild(box);
    document.addEventListener('keydown', onKey);
  });

  // download page: mark the package that fits this computer
  var cards = document.querySelectorAll('.dl[data-os]');
  if (cards.length) {
    var p = (navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || '';
    var ua = navigator.userAgent || '';
    var os = /Android/.test(ua) ? 'android' : /win/i.test(p) || /Windows/.test(ua) ? 'win' : /mac/i.test(p) || /Mac OS X/.test(ua) ? 'mac' : /linux|x11/i.test(p + ua) && !/Android/.test(ua) ? 'linux' : '';
    cards.forEach(function (c) {
      if (c.getAttribute('data-os') === os) { c.classList.add('mine'); var b = c.querySelector('.badge'); if (b) b.hidden = false; }
    });
  }
})();
