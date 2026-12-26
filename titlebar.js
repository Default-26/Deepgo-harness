// Title bar of the borderless window. The native side binds deepgoWindow().
(() => {
  if (window.top !== window) return;
  const H = 32;
  const call = (a) => window.deepgoWindow && window.deepgoWindow(a);
  const add = () => {
    if (document.getElementById('deepgo-titlebar')) return;
    const css = document.createElement('style');
    css.textContent = `
      html { height: 100%; overflow: hidden; }
      body { position: fixed !important; inset: ${H}px 0 0 0 !important; height: auto !important;
             min-height: 0 !important; margin: 0 !important; transform: translateZ(0); }
      #deepgo-titlebar { position: fixed; inset: 0 0 auto 0; height: ${H}px; z-index: 2147483647;
             display: flex; align-items: center; user-select: none;
             font: 12px system-ui, sans-serif; border-bottom: 1px solid rgba(128,128,128,.25); }
      #deepgo-titlebar .grip { position: absolute; top: 0; left: 0; right: 138px; height: 4px; cursor: ns-resize; }
      #deepgo-titlebar .name { flex: 1; padding-left: 12px; font-weight: 600; }
      #deepgo-titlebar button { width: 46px; height: ${H}px; border: 0; padding: 0; background: transparent;
             color: inherit; font: 14px "Segoe UI Symbol", system-ui, sans-serif; }
      #deepgo-titlebar button:hover { background: rgba(128,128,128,.22); }
      #deepgo-titlebar button.close:hover { background: #c42b1c; color: #fff; }`;
    const bar = document.createElement('div');
    bar.id = 'deepgo-titlebar';
    bar.dir = 'ltr';
    bar.innerHTML = '<span class="name">DeepGo</span>' +
      '<button data-a="minimize" title="Minimize">&#x2013;</button>' +
      '<button data-a="maximize" title="Maximize">&#x25A1;</button>' +
      '<button data-a="close" class="close" title="Close">&#x2715;</button><div class="grip"></div>';
    bar.addEventListener('mousedown', (e) => {
      if (e.button !== 0 || e.target.closest('button')) return;
      e.preventDefault();
      if (e.target.className === 'grip') call('resizetop');
      else call(e.detail === 2 ? 'maximize' : 'drag');
    });
    bar.addEventListener('click', (e) => {
      const b = e.target.closest('button');
      if (b) call(b.dataset.a);
    });
    document.head.append(css);
    document.documentElement.append(bar);
    // Follow the light or dark theme of the page.
    const paint = () => {
      let bg = getComputedStyle(document.body).backgroundColor;
      if (bg === 'rgba(0, 0, 0, 0)' || bg === 'transparent') bg = 'Canvas';
      bar.style.background = bg;
      bar.style.color = getComputedStyle(document.body).color;
    };
    paint();
    setInterval(paint, 1000);
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', add);
  else add();
})();
