#!/usr/bin/env python3
"""Startup time and idle memory: DeepGo vs the original DeepSeek Harness (Linux only).

Usage: python3 bench.py /path/to/deepgo /path/to/dsh [runs]
Needs: playwright for Python and a Chrome/Chromium it can launch (set CHROME if needed).
"""
import os, re, signal, statistics, subprocess, sys, tempfile, threading, time, urllib.request, http.cookiejar
from playwright.sync_api import sync_playwright

def tree(root):
    kids = {}
    for d in os.listdir('/proc'):
        if d.isdigit():
            try:
                ppid = int(open(f'/proc/{d}/stat').read().rsplit(')', 1)[1].split()[1])
                kids.setdefault(ppid, []).append(int(d))
            except OSError:
                pass
    out, todo = [], [root]
    while todo:
        p = todo.pop(); out.append(p); todo += kids.get(p, [])
    return out

def pss_mb(root):
    kb = 0
    for p in tree(root):
        try:
            kb += int(re.search(r'^Pss:\s+(\d+)', open(f'/proc/{p}/smaps_rollup').read(), re.M)[1])
        except (OSError, TypeError):
            pass
    return kb / 1024

def run(cmd, env, cwd, browser):
    t0 = time.perf_counter()
    proc = subprocess.Popen(cmd, env=env, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                            text=True, start_new_session=True)
    found = []
    def reader():
        for line in proc.stdout:
            m = re.search(r'https?://127\.0\.0\.1:\d+\S*', line)
            if m and not found:
                found.append(m[0])
    threading.Thread(target=reader, daemon=True).start()
    try:
        while True:
            if time.perf_counter() - t0 > 90 or proc.poll() is not None:
                raise RuntimeError(f'{cmd[0]} did not start')
            if found:
                try:
                    op = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
                    op.open(found[0], timeout=2).read()
                    break
                except OSError:
                    pass
            time.sleep(0.005)
        start_ms = (time.perf_counter() - t0) * 1000
        page = browser.new_page()
        page.goto(found[0]); page.get_by_text('Into the Unknown').wait_for(timeout=60000)
        time.sleep(10)
        mem = pss_mb(proc.pid)
        page.close()
        return start_ms, mem
    finally:
        os.killpg(proc.pid, signal.SIGKILL); proc.wait()

def main():
    deepgo, dsh = map(os.path.abspath, sys.argv[1:3])
    runs = int(sys.argv[3]) if len(sys.argv) > 3 else 7
    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=os.environ.get('CHROME', '/usr/bin/google-chrome'))
        for name, cmd in (('DeepGo', [deepgo, '-no-open', '-port', '3391']),
                          ('DeepSeek Harness', [dsh, 'web', '--no-open', '--port', '3392'])):
            home, ws = tempfile.mkdtemp(), tempfile.mkdtemp()
            env = {k: v for k, v in os.environ.items() if not k.startswith(('DEEPSEEK', 'DSH', 'DEEPGO'))}
            env['HOME'] = home
            run(cmd, env, ws, browser)  # warm-up: first run creates its data directory
            res = [run(cmd, env, ws, browser) for _ in range(runs)]
            for label, vals, unit in (('start', [r[0] for r in res], 'ms'), ('memory', [r[1] for r in res], 'MB')):
                print(f'{name:18} {label:7} median {statistics.median(vals):8.1f} {unit}  '
                      f'(min {min(vals):.1f}, max {max(vals):.1f}, n={runs})')

if __name__ == '__main__':
    main()
