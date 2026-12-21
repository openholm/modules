// The releases module's blocks in the browser (download, extension-install). Without this script every panel
// shows and every button is a link; with it several panels become tabs that open on the visitor's system, a format
// choice swaps the download button, the card of the visitor's browser is marked and the copy buttons work.
// Nothing is stored, nothing is put in the address, nothing is sent anywhere.
(function () {
  'use strict';

  var doc = document;
  var nav = navigator;
  var ua = nav.userAgent || '';
  var each = function (list, f) { Array.prototype.forEach.call(list, f); };

  // A phone or a tablet: no system or browser is marked. An iPad asks for desktop pages as "MacIntel" with touch.
  function handheld() {
    if (nav.userAgentData && nav.userAgentData.mobile) return true;
    if (/Android|iPhone|iPad|Mobile/.test(ua)) return true;
    return nav.platform === 'MacIntel' && nav.maxTouchPoints > 1;
  }

  // The visitor's desktop system: "macos", "windows", "linux"; "" when unknown, handheld or ChromeOS.
  function visitorOS() {
    if (handheld() || /CrOS/.test(ua)) return '';
    var p = (nav.userAgentData && nav.userAgentData.platform) || nav.platform || '';
    if (/mac/i.test(p)) return 'macos';
    if (/win/i.test(p)) return 'windows';
    if (/linux/i.test(p)) return 'linux';
    if (/Macintosh|Mac OS X/.test(ua)) return 'macos';
    if (/Windows/.test(ua)) return 'windows';
    if (/Linux|X11/.test(ua)) return 'linux';
    return '';
  }

  // The visitor's browser family for an extension: "firefox", "chromium"; "" for any other or a handheld.
  function visitorBrowser() {
    if (handheld()) return '';
    if (/Firefox\//.test(ua)) return 'firefox';
    var brands = (nav.userAgentData && nav.userAgentData.brands) || [];
    for (var i = 0; i < brands.length; i++) {
      if (brands[i].brand === 'Chromium') return 'chromium';
    }
    return /Chrome\/|Chromium\//.test(ua) ? 'chromium' : '';
  }

  // Tabs of a download block with several panels: click, arrows (wrapping), Home and End, a roving tabindex. The
  // visitor's system opens first and gets its chip; otherwise the first panel stays.
  function tabs(root) {
    var list = root.querySelector('[role="tablist"]');
    if (!list) return;
    var all = Array.prototype.slice.call(list.querySelectorAll('[role="tab"]'));
    var panels = all.map(function (t) { return doc.getElementById(t.getAttribute('aria-controls')); });
    // The panels become tabpanels only now: without the script they are plain sections.
    panels.forEach(function (p, j) {
      if (!p) return;
      p.setAttribute('role', 'tabpanel');
      p.setAttribute('aria-labelledby', all[j].id);
      p.tabIndex = 0;
    });
    function select(i, focus) {
      all.forEach(function (t, j) {
        var on = j === i;
        t.setAttribute('aria-selected', on ? 'true' : 'false');
        t.tabIndex = on ? 0 : -1;
        if (panels[j]) panels[j].hidden = !on;
      });
      if (focus) all[i].focus();
    }
    list.addEventListener('click', function (e) {
      var t = e.target.closest('[role="tab"]');
      if (t && all.indexOf(t) >= 0) select(all.indexOf(t), false);
    });
    list.addEventListener('keydown', function (e) {
      var i = all.indexOf(doc.activeElement);
      var n = all.length;
      if (i < 0) return;
      var to = { ArrowRight: (i + 1) % n, ArrowLeft: (i - 1 + n) % n, Home: 0, End: n - 1 }[e.key];
      if (to === undefined) return;
      e.preventDefault();
      select(to, true);
    });
    var os = visitorOS();
    var mine = -1;
    for (var j = 0; os && j < all.length; j++) {
      if (all[j].getAttribute('data-os') === os) { mine = j; break; }
    }
    if (mine >= 0) {
      var chip = all[mine].querySelector('[data-your]');
      if (chip) chip.hidden = false;
    }
    select(mine >= 0 ? mine : 0, false);
    list.hidden = false;
  }

  // The format choice of a download card: the chosen radio's address, label and size go on the button. The
  // plain links of the other formats (for a page without the script) give way to the choice.
  function formats(root) {
    each(root.querySelectorAll('[data-download-card]'), function (card) {
      var choice = card.querySelector('[data-formats]');
      var button = card.querySelector('[data-download-button]');
      if (!choice || !button) return;
      var label = button.querySelector('[data-download-label]') || button;
      var size = card.querySelector('[data-download-size]');
      function apply(r) {
        var href = r.getAttribute('data-href');
        if (href && button.tagName === 'A') button.setAttribute('href', href);
        label.textContent = r.getAttribute('data-label') || '';
        if (size) {
          size.textContent = r.getAttribute('data-size') || '';
          size.hidden = !size.textContent;
        }
      }
      card.addEventListener('change', function (e) {
        if (e.target.matches('input[data-format]')) apply(e.target);
      });
      var checked = card.querySelector('input[data-format]:checked');
      if (checked) apply(checked); // a choice the browser restored (back button) shows its file
      choice.hidden = false;
      var links = card.querySelector('[data-format-links]');
      if (links) links.hidden = true;
    });
  }

  // An extension-install block: the card of the visitor's browser family gets data-yours and its chip.
  function stores(root) {
    var family = visitorBrowser();
    if (!family) return;
    var card = root.querySelector('[data-store="' + family + '"]');
    if (!card) return;
    card.setAttribute('data-yours', '');
    var chip = card.querySelector('[data-your]');
    if (chip) chip.hidden = false;
  }

  // Copy buttons, shared with the other scripts of a page (theme, other modules): [data-copy] names the id of the
  // element whose text is copied, [data-copied] and [data-copy-failed] the texts shown and announced. The first
  // script to run installs one delegated handler and one live region (#openholm-copy-status); the others skip.
  function installCopy() {
    var html = doc.documentElement;
    if (html.dataset.openholmCopy) return;
    html.dataset.openholmCopy = 'releases';
    var status = doc.getElementById('openholm-copy-status');
    if (!status) {
      status = doc.createElement('div');
      status.id = 'openholm-copy-status';
      status.setAttribute('role', 'status');
      status.setAttribute('aria-live', 'polite');
      status.style.cssText = 'position:absolute;width:1px;height:1px;margin:-1px;padding:0;border:0;' +
        'overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap';
      doc.body.appendChild(status);
    }
    var timers = new WeakMap();
    var labels = new WeakMap();
    function announce(text) {
      status.textContent = '';
      setTimeout(function () { status.textContent = text; }, 50); // a repeated text is announced again
    }
    // flash shows text on the button for 1.6 s with data-copy-state (copied or failed); a [data-copy-label] inside it
    // takes the text instead (an icon stays).
    function flash(btn, text, state) {
      var label = btn.querySelector('[data-copy-label]') || btn;
      if (!labels.has(btn)) labels.set(btn, label.textContent);
      clearTimeout(timers.get(btn));
      label.textContent = text;
      btn.setAttribute('data-copy-state', state);
      timers.set(btn, setTimeout(function () {
        label.textContent = labels.get(btn);
        labels.delete(btn);
        btn.removeAttribute('data-copy-state');
      }, 1600));
    }
    doc.addEventListener('click', function (e) {
      var btn = e.target.closest && e.target.closest('[data-copy]');
      if (!btn) return;
      var target = doc.getElementById(btn.getAttribute('data-copy'));
      if (!target) return;
      var copied = btn.getAttribute('data-copied') || 'Copied';
      var failed = btn.getAttribute('data-copy-failed') || 'Could not copy';
      var fail = function () {
        flash(btn, failed, 'failed');
        announce(failed);
      };
      if (!nav.clipboard || !nav.clipboard.writeText) {
        fail();
        return;
      }
      nav.clipboard.writeText(target.textContent).then(function () {
        flash(btn, copied, 'copied');
        announce(copied);
      }, fail);
    });
  }

  installCopy();
  each(doc.querySelectorAll('[data-download]'), function (root) {
    tabs(root);
    formats(root);
  });
  each(doc.querySelectorAll('[data-extension]'), stores);
  // The module's copy buttons wait for the script, which makes them work.
  each(doc.querySelectorAll('[data-download] [data-copy][hidden], [data-extension] [data-copy][hidden]'), function (b) {
    b.hidden = false;
  });
  // data-ready: the blocks are now driven by the script (tabs, choice, copy); a theme may style that state.
  each(doc.querySelectorAll('[data-download], [data-extension]'), function (root) {
    root.setAttribute('data-ready', '');
  });
})();
