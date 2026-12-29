const presets = [
  ['Custom', 'openai', ''],
  ['OpenAI', 'openai', 'https://api.openai.com/v1'],
  ['Anthropic', 'anthropic', 'https://api.anthropic.com'],
  ['OpenRouter', 'openai', 'https://openrouter.ai/api/v1'],
  ['Google Gemini', 'openai', 'https://generativelanguage.googleapis.com/v1beta/openai'],
  ['Groq', 'openai', 'https://api.groq.com/openai/v1'],
  ['Mistral', 'openai', 'https://api.mistral.ai/v1'],
  ['xAI', 'openai', 'https://api.x.ai/v1'],
  ['Ollama (local)', 'openai', 'http://127.0.0.1:11434/v1'],
  ['LM Studio (local)', 'openai', 'http://127.0.0.1:1234/v1'],
];
const $ = (id) => document.getElementById(id);
let editing = '';

async function api(body) {
  const res = await fetch('/providers/api', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  const out = await res.json();
  if (out.error) throw new Error(out.error);
  return out;
}
const form = () => ({
  id: editing, name: $('name').value, format: $('format').value, baseURL: $('baseURL').value, apiKey: $('apiKey').value,
  headers: $('headers').value.split('\n').map((h) => h.trim()).filter(Boolean),
  models: $('models').value.split('\n').map((m) => m.trim()).filter(Boolean),
  contextWindow: Number($('contextWindow').value) || 0,
});
function fill(p) {
  editing = p.id || '';
  for (const k of ['name', 'format', 'baseURL']) $(k).value = p[k] || (k === 'format' ? 'openai' : '');
  $('apiKey').value = '';
  $('apiKey').placeholder = p.hasKey ? 'saved (leave empty to keep)' : 'leave empty for local servers';
  $('headers').value = (p.headers || []).join('\n');
  $('models').value = (p.models || []).join('\n');
  $('contextWindow').value = p.contextWindow || '';
  $('status').textContent = '';
}
async function refresh() {
  const { providers } = await api({ action: 'list' });
  $('list').replaceChildren(...providers.map((p) => {
    const li = document.createElement('li');
    const label = document.createElement('span');
    label.textContent = `${p.name} · ${p.models.length} model(s) · ${p.baseURL}`;
    const edit = document.createElement('button');
    edit.textContent = 'Edit';
    edit.onclick = () => fill(p);
    const del = document.createElement('button');
    del.textContent = 'Delete';
    del.onclick = async () => {
      if (!confirm(`Delete ${p.name} and its key?`)) return;
      await api({ action: 'delete', provider: { id: p.id } });
      if (editing === p.id) fill({});
      refresh();
    };
    li.append(label, edit, del);
    return li;
  }));
}
async function run(action) {
  $('status').textContent = 'Working…';
  try {
    const out = await api({ action, provider: form() });
    if (action === 'models') {
      $('models').value = out.models.join('\n');
      $('status').textContent = `${out.models.length} models. Delete the ones you do not need, then Save.`;
    } else {
      fill({});
      await refresh();
      $('status').textContent = 'Saved. Close this panel and pick the model below the message box.';
    }
  } catch (e) {
    $('status').textContent = e.message;
  }
}
$('preset').append(...presets.map(([name], i) => new Option(name, i)));
$('preset').onchange = () => {
  const [name, format, baseURL] = presets[$('preset').value];
  fill({ name: name === 'Custom' ? '' : name, format, baseURL });
};
$('fetch').onclick = () => run('models');
$('new').onclick = () => { $('preset').value = 0; fill({}); };
$('form').onsubmit = (e) => { e.preventDefault(); run('save'); };
async function mcpRefresh(withConfig) {
  const { config, servers } = await api({ action: 'mcp' });
  if (withConfig) $('mcp').value = config;
  $('mcpList').replaceChildren(...servers.map((s) => {
    const li = document.createElement('li');
    const label = document.createElement('span');
    label.textContent = `${s.name} · ${s.state}${s.state === 'connected' ? ` · ${s.tools} tool(s)` : ''}${s.error ? ` · ${s.error}` : ''}`;
    label.title = s.error || '';
    li.append(label);
    if (s.state === 'sign-in') {
      const button = document.createElement('button');
      button.type = 'button';
      button.textContent = 'Sign in';
      button.onclick = async () => {
        try {
          const { url } = await api({ action: 'mcp-login', name: s.name });
          // A link as well, in case the window does not open one by itself.
          const link = document.createElement('a');
          link.href = url;
          link.target = '_blank';
          link.rel = 'noopener noreferrer';
          link.textContent = 'Open the sign-in page';
          $('mcpStatus').replaceChildren(link);
          link.click();
          const poll = setInterval(async () => {
            const { servers: now } = await api({ action: 'mcp' });
            if (now.find((x) => x.name === s.name)?.state !== 'sign-in') {
              clearInterval(poll);
              mcpRefresh(false);
            }
          }, 2000);
          setTimeout(() => clearInterval(poll), 300000);
        } catch (e) {
          $('mcpStatus').textContent = e.message;
        }
      };
      li.append(' ', button);
    }
    return li;
  }));
  if (servers.some((s) => s.state === 'connecting')) setTimeout(() => mcpRefresh(false), 1500);
}
$('mcpSave').onclick = async () => {
  try {
    await api({ action: 'mcp-save', config: $('mcp').value });
    $('mcpStatus').textContent = 'Saved.';
    mcpRefresh(true);
  } catch (e) {
    $('mcpStatus').textContent = e.message;
  }
};
async function searchRefresh() {
  const { search } = await api({ action: 'search' });
  $('searchService').value = search.service || '';
  $('searchURL').value = search.url || '';
  $('searchKey').value = '';
  $('searchKey').placeholder = search.hasKey ? 'saved (leave empty to keep)' : '';
}
$('searchSave').onclick = async () => {
  try {
    await api({ action: 'search-save', search: { service: $('searchService').value, key: $('searchKey').value, url: $('searchURL').value } });
    $('searchStatus').textContent = 'Saved.';
    searchRefresh();
  } catch (e) {
    $('searchStatus').textContent = e.message;
  }
};
fill({});
refresh();
mcpRefresh(true);
searchRefresh();
