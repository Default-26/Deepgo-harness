// The "APIs" button and the panel it opens over the app.
(() => {
  if (window.top !== window) return;
  const open = () => {
    const back = document.createElement('div');
    back.style.cssText = 'position:fixed;inset:0;z-index:2147483646;background:rgba(0,0,0,.5);display:flex;align-items:center;justify-content:center';
    const box = document.createElement('div');
    box.style.cssText = 'position:relative;width:min(560px,94vw);height:min(720px,88vh);border-radius:12px;overflow:hidden;background:Canvas';
    const frame = document.createElement('iframe');
    frame.src = '/providers';
    frame.style.cssText = 'width:100%;height:100%;border:0;color-scheme:normal';
    const close = document.createElement('button');
    close.textContent = '✕';
    close.setAttribute('aria-label', 'Close');
    close.style.cssText = 'position:absolute;top:10px;right:14px;border:0;background:transparent;color:CanvasText;font-size:16px;cursor:pointer';
    close.onclick = () => location.reload(); // the model list is read at load
    box.append(frame, close);
    back.append(box);
    document.documentElement.append(back);
  };
  const button = document.createElement('button');
  button.id = 'deepgo-apis';
  button.textContent = 'APIs & MCP';
  button.title = 'Add or change model APIs';
  button.onclick = open;
  const bar = document.getElementById('deepgo-titlebar');
  if (bar) {
    button.style.cssText = 'width:auto;padding:0 14px;font:600 12px system-ui,sans-serif';
    bar.querySelector('button').before(button);
    bar.querySelector('.grip').style.right = '200px';
  } else {
    button.style.cssText = 'position:fixed;right:14px;bottom:14px;z-index:2147483000;padding:6px 14px;border-radius:16px;border:1px solid #8886;background:Canvas;color:CanvasText;font:600 12px system-ui,sans-serif;cursor:pointer';
    document.documentElement.append(button);
  }
})();
