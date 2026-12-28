<p align="center"><img src="brand/logo.png" width="300" alt="DeepGo logo"></p>

<h1 align="center">DeepGo</h1>

<p align="center"><b>A coding agent in one binary.</b><br>
The DeepSeek Harness web UI, with the back end rewritten in Go.</p>

<p align="center">
<a href="https://github.com/Default-26/Deepgo-harness/releases"><img alt="Release" src="https://img.shields.io/github/v/release/Default-26/Deepgo-harness"></a>
<img alt="Go" src="https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white">
<img alt="Windows, Linux, macOS" src="https://img.shields.io/badge/platform-Windows_%7C_Linux_%7C_macOS-lightgrey">
<a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue"></a>
</p>

<p align="center"><img src="brand/screenshot.png" width="800" alt="DeepGo web UI"></p>

## Why DeepGo

- **Starts in milliseconds.** No runtime to boot.
- **Small.** One ~20 MB binary, web UI included.
- **Easy to install.** No Node.js, no `npm install`.
- **Any model API.** DeepSeek, or any OpenAI- or Anthropic-compatible address.
- **Familiar.** The same interface as DeepSeek Harness.
- **Readable.** About 3,800 lines of Go.

## Benchmarks

| | DeepGo | DeepSeek Harness 0.4.0-alpha.1 |
|---|---:|---:|
| Time to first page response | **~20 ms** | ~2,300 ms |
| Memory, idle with the UI open (PSS) | **~57 MB** | ~216 MB |
| Installed size | **~20 MB** | ~850 MB, plus Node.js |

Medians of 9 runs after one warm-up run, on Linux x86_64 (2 vCPU Xeon 2.1 GHz,
8 GB RAM), with Node.js 24.24.0 for the original. Memory covers the server's
process tree, not the browser. Size is the binary against `node_modules` after
installing `@deepseek-ai/dsh` from npm.

**Read this before comparing:** DeepSeek Harness does far more than DeepGo (see
[What does not work yet](#what-does-not-work-yet)), and part of the gap comes
from that. These numbers say nothing about model quality or speed of answers,
which depend on the API.

Run it yourself (Linux, needs Python with Playwright and Chrome):

```sh
python3 bench/bench.py ./deepgo /path/to/dsh
```

## Install

Download a binary from [Releases](https://github.com/Default-26/Deepgo-harness/releases),
or build it with Go 1.27+:

```sh
git clone --depth 1 https://github.com/Default-26/Deepgo-harness
cd Deepgo-harness
go build -o deepgo .
```

On Windows, build the windowed app like this:

```powershell
go build -ldflags="-H=windowsgui -X main.guiBuild=1" -o deepgo.exe .
```

## Run

**Windows:** double-click `deepgo.exe`. It opens its own borderless window
(WebView2, built into Windows 11 and recent Windows 10). Closing the window quits.
Without WebView2, or with `-browser`, the web browser is used. Errors are logged
to `~/.deepgo/deepgo.log`. The `bash` tool needs Git for Windows.

**Linux and macOS**, or from a terminal:

```sh
cd /path/to/your/project
export DEEPSEEK_API_KEY=sk-...    # or enter it in Settings → Models
/path/to/deepgo
```

The browser opens on a tokenised `127.0.0.1` URL. Flags: `-port`, `-data`
(default `~/.deepgo`), `-workspace`, `-model`, `-max-steps`, `-context-window`,
`-browser`, `-no-open`.
`DEEPSEEK_BASE_URL` points at another Messages-compatible endpoint.

## Use any API

Press **APIs & MCP**, then pick a preset (OpenAI, Anthropic, OpenRouter, Google Gemini,
Groq, Mistral, xAI, Ollama, LM Studio) or **Custom**. Enter the base URL and key,
press the button that fetches the model list (or type the model names), and save.
The models then appear in the model picker.

- Formats: OpenAI chat completions (`/chat/completions`), OpenAI Responses
  (`/responses`) and Anthropic Messages (`/messages`). Services that only have
  their own private format do not work.
- Extra headers cover gateways with their own authentication. For Azure OpenAI,
  leave the key empty, add `api-key: …` as a header, keep `?api-version=…` in the
  base URL and type the deployment name as the model.
- Replies that are not streamed work too. A model that rejects tools can still
  chat, but cannot read, change or run anything.
- The agent's tools need a model that supports tool calling.
- Keys and header values are stored unencrypted in `~/.deepgo/providers.json` (mode 600 on Linux
  and macOS). Your conversation and the files the agent reads are sent to the
  address you enter, so only add services you trust.
- This has been tested with a mock server, not with the listed services.

## Agent features

| Feature | How |
|---|---|
| MCP servers (stdio and HTTP) | **APIs & MCP** button, paste the usual `mcpServers` JSON |
| Skills | `SKILL.md` folders in `.agents/skills`, `.claude/skills` or `.dsh/skills` (project), `~/.agents/skills`, `~/.claude/skills` |
| Subagents, also in the background | the model starts them |
| Questions to you | the model asks with a card in the chat |
| Images and text files | paste or attach them; the model can also open image files |
| Web search | choose Tavily, Brave or SearXNG in the panel |
| Terminal panel | right sidebar, **New terminal** (Windows 10 1809 or newer) |
| Interactive shells | background commands the model can type into |
| `/plan` | read-only until you approve the plan |
| `/goal <text>` | keeps working until done (at most 20 rounds); the bar above the message box pauses, edits or clears it |
| Scheduled prompts | ask the agent, or use the **Automation tasks** page; they run only while DeepGo is open |
| `/compact`, `/save` | summarise; write the conversation to a Markdown file |
| Fork | the branch button under a reply |

MCP servers are programs running with your rights, so add only ones you trust.
Their calls ask for approval unless the session has Full Access. Settings,
secrets included, are stored unencrypted in `~/.deepgo`.

See [docs/roadmap.md](docs/roadmap.md) for what is still missing.

## What works

- Chat with streaming text and reasoning
- Allow / Reject prompts, and the three permission presets
- Workspaces, folder picker, sessions saved as JSONL, Trajectory view
- Stop button, step limit, model and effort selection, API key from the UI
- Project notes from `AGENTS.md` and `CLAUDE.md`
- Retries with backoff on rate limits, overload and dropped connections
- Long conversations are summarised automatically at 80% of the context window

### Tools

| Tool | What it does |
|---|---|
| `bash` | Shell commands, with background jobs; long output keeps its start and end |
| `job_output`, `job_kill` | Read and stop background jobs |
| `read` | Line-numbered text; refuses binary files, cuts very long lines |
| `write`, `edit` | Atomic writes; a file must have been read, and not changed since |
| `glob`, `grep` | Respect `.gitignore`; `grep` searches on all cores |
| `web_fetch` | Reads a public web page as text; private networks are refused |
| `todo_write` | Task list, shown in the UI |

Neighbouring `read`, `glob` and `grep` calls run in parallel.

## What does not work yet

The UI is the full original one, so it shows controls that DeepGo does not back:
plugins, the subagent panel,
feedback, remote connection, and the settings pages. Using them does
nothing or returns "not supported by DeepGo yet".

## Safety

- With [bubblewrap](https://github.com/containers/bubblewrap) installed (Linux),
  shell commands run with a read-only file system outside the workspace. Network
  access is **not** restricted.
- Without it (including macOS and Windows) every shell command asks for
  approval unless the session is set to Full Access.
- `write` and `edit` are limited to the workspace (unless the session has Full
  Access), symlinks included.
- `web_fetch` asks before each request unless the session has Full Access, and
  never connects to loopback or private addresses. Behind an HTTP proxy the
  address check happens before the request, not on the connection itself.
- Background jobs run until they finish, are killed, or DeepGo exits.
- `read`, `glob`, `grep` and sandboxed commands **can read files outside the
  workspace**, and what they read is sent to the model.
- The state directory (holding the API key) is refused to the file tools, and
  variables named like keys or tokens are removed from the shell environment.
  A command you approve without a sandbox can still read anything you can.
- The server listens on loopback only and checks token, Host and Origin.

## Development

```sh
go test -race ./...
go run ./tools/snapshot -url '<tokenised URL of a running dsh web>' -packages <node_modules>
go run ./tools/brand      # then re-apply the DeepGo name and logo
```

Tests use a fake model endpoint. This version has not been run against the real
DeepSeek API.

## Contributing

Issues and pull requests are welcome, especially for the items in
[What does not work yet](#what-does-not-work-yet).

## Credits

Fork of [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) (MIT);
the original TypeScript source is in this repository's history. The gopher in the
logo is adapted from the Go gopher by Renee French (CC BY 4.0). Built with help
from Claude. Not affiliated with or endorsed by DeepSeek. See [NOTICE.md](NOTICE.md).
