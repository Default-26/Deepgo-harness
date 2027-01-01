<p align="center">
  <img src="brand/logo.png" width="220" alt="DeepGo logo">
</p>

<h1 align="center">DeepGo</h1>

<p align="center">
  <strong>A coding agent in a single Go binary.</strong><br>
  The DeepSeek Harness web interface, powered by a Go backend.
</p>

<p align="center"><a href="README.fa.md">فارسی</a></p>

<p align="center">
  <a href="https://github.com/Default-26/Deepgo-harness/releases"><img alt="Latest release" src="https://img.shields.io/github/v/release/Default-26/Deepgo-harness"></a>
  <img alt="Go 1.27.5+" src="https://img.shields.io/badge/Go-1.27.5+-00ADD8?logo=go&logoColor=white">
  <img alt="Windows, Linux, and macOS" src="https://img.shields.io/badge/platform-Windows%20%7C%20Linux%20%7C%20macOS-lightgrey">
  <a href="LICENSE"><img alt="MIT License" src="https://img.shields.io/badge/license-MIT-blue"></a>
</p>

<p align="center">
  <img src="brand/team.png" width="800" alt="A DeepGo chat with subagents, shared tasks and a presented Word file">
</p>

<p align="center">
  <sub>Agent teamwork, a subagent and a presented file. The replies come from a scripted demo model; the file edits, tests and document are real tool runs.</sub>
</p>

DeepGo packages a coding-agent web interface and its Go backend into one
lightweight application. It runs locally, connects to compatible model APIs,
and does not require Node.js.

## Contents

- [Why DeepGo](#why-deepgo)
- [Highlights](#highlights)
- [Benchmarks](#benchmarks)
- [Install and build](#install-and-build)
- [Run DeepGo](#run-deepgo)
- [Connect a model API](#connect-a-model-api)
- [Agent capabilities](#agent-capabilities)
- [Current limitations](#current-limitations)
- [Security](#security)
- [Development](#development)
- [Contributing](#contributing)
- [Credits and attribution](#credits-and-attribution)

## Why DeepGo

DeepGo is a community fork of DeepSeek Harness. It keeps the web interface and
replaces the backend with Go, so there is one binary to download and no Node.js
to set up. It starts quickly and uses about a quarter of the original's idle
server memory ([measurements below](#benchmarks)).

The trade-off: the original has more features (Cordis plugins, for example, are
not supported), and DeepGo is an early project. Feedback and bug reports are
welcome.

## Highlights

- **Fast startup:** no separate JavaScript runtime to launch.
- **Small footprint:** approximately 22 MB, including the web interface.
- **Simple setup:** no Node.js installation or `npm install` required.
- **Flexible model providers:** DeepSeek and compatible OpenAI- or
  Anthropic-style APIs.
- **Familiar interface:** based on the DeepSeek Harness web UI.
- **Go backend:** approximately 12,000 lines of Go, not counting tests.

## Benchmarks

| Measurement | DeepGo | DeepSeek Harness 0.4.0-alpha.1 |
|---|---:|---:|
| Time to first page response | **~15 ms** | ~1,570 ms |
| Idle memory with the UI open (PSS) | **~53 MB** | ~215 MB |
| Installed size | **~22 MB** | ~750 MB, plus Node.js |

Results are medians of nine runs after one warm-up run on Linux x86_64
(2 vCPU Xeon 2.3 GHz, 8 GB RAM). The original was run with Node.js 24.24.0.
Memory covers the server process tree, not the browser. Installed size compares
the DeepGo binary with `node_modules` after installing `@deepseek-ai/dsh` from
npm, leaving out the Node.js runtime itself. Measured on 2027-01-01 at v0.5.0.

These figures compare startup and footprint only. DeepSeek Harness currently
supports more features than DeepGo; see [Current limitations](#current-limitations).
The benchmark does not measure model quality or response speed, which depend on
the selected API.

To run the benchmark on Linux (requires Python, Playwright, and Chrome):

```sh
python3 bench/bench.py ./deepgo /path/to/dsh
```

## Install and build

Download a prebuilt binary from [GitHub Releases](https://github.com/Default-26/Deepgo-harness/releases),
or build from source with Go 1.27.5 or later:

```sh
git clone --depth 1 https://github.com/Default-26/Deepgo-harness
cd Deepgo-harness
go build -o deepgo .
```

To build the windowed application on Windows:

```powershell
go build -ldflags="-H=windowsgui -X main.guiBuild=1" -o deepgo.exe .
```

## Run DeepGo

On Windows, launch `deepgo.exe` to open the borderless WebView2 window.
WebView2 is included with Windows 11 and recent Windows 10 installations. If it
is unavailable—or if you pass `-browser`—DeepGo opens the system browser
instead. Logs are written to `~/.deepgo/deepgo.log`. The `bash` tool requires
Git for Windows.

On Linux, macOS, or from a terminal, start DeepGo from the project directory
that you want the agent to work in:

```sh
cd /path/to/your/project
export DEEPSEEK_API_KEY=sk-...  # Or configure a key in Settings > Models.
/path/to/deepgo
```

DeepGo opens a browser at a token-protected `127.0.0.1` address.

| Option | Description |
|---|---|
| `-port` | Port for the local server. |
| `-data` | Data directory; defaults to `~/.deepgo`. |
| `-workspace` | Initial workspace directory. |
| `-model` | Model to select at startup. |
| `-max-steps` | Maximum agent steps. |
| `-context-window` | Model context-window size. |
| `-browser` | Open the system browser instead of the Windows app window. |
| `-no-open` | Do not open a browser automatically. |

Set `DEEPSEEK_BASE_URL` to use another Messages-compatible endpoint.

## Connect a model API

Open **APIs & MCP**, choose a provider preset, or select **Custom**. Enter the
base URL and API key, fetch the model list (or enter model names manually), and
save your configuration. Available presets include OpenAI, Anthropic,
OpenRouter, Google Gemini, Groq, Mistral, xAI, Ollama, and LM Studio.

DeepGo supports OpenAI Chat Completions (`/chat/completions`), OpenAI Responses
(`/responses`), and Anthropic Messages (`/messages`) formats. Providers that
only expose a proprietary format are not supported.

Additional notes:

- Custom headers are available for gateways with their own authentication.
  For Azure OpenAI, for example, leave the key field empty, add an `api-key`
  header, keep `?api-version=...` in the base URL, and enter the deployment
  name as the model.
- Non-streaming responses are supported. Models that do not support tools can
  still chat, but cannot read files, make changes, or run commands.
- Agent tools require a model that supports tool calling.
- API keys and header values are stored unencrypted in
  `~/.deepgo/providers.json` (file mode `600` on Linux and macOS).
- Conversations and files read by the agent are sent to the configured
  provider. Use only providers you trust.
- Provider compatibility has been tested with a mock server, not with the
  listed services.

## Agent capabilities

| Capability | How to use it |
|---|---|
| MCP servers (stdio and HTTP) | In **APIs & MCP**, provide the usual `mcpServers` JSON configuration. HTTP servers that use OAuth show a **Sign in** button. |
| Skills | Add `SKILL.md` folders under project `.agents/skills`, `.claude/skills`, or `.dsh/skills`, or under `~/.agents/skills` or `~/.claude/skills`. |
| Subagents | Ask the model to delegate work; subagents can also run in the background, where the agent can send them messages. |
| Agent teams | Turn on **Agent teamwork** in the model menu: the agent and its helpers share a task board (claims, dependencies) and can message each other. Teammates are helpers started by the main agent, not separate long-lived sessions. |
| Questions | The agent can ask questions using a chat card. |
| Images and text files | Paste or attach files; the agent can also open image files (PNG, JPEG, GIF, WebP). |
| PDF and Office files | Attach a PDF, Word, Excel, or PowerPoint file, or let the agent read it. Text only; no layout or scanned pages. |
| Language servers | The agent can query gopls, typescript-language-server, pyright, rust-analyzer, or clangd, if installed. |
| Git worktrees | The agent can work on a branch in its own folder. |
| Web search | Configure Tavily, Brave, or SearXNG in the web-search panel. |
| Terminal | Open the right sidebar and choose **New terminal** (Windows 10 version 1809 or later). |
| Interactive shells | Run background commands and provide input while they are active. |
| Plan mode | Use `/plan`; the agent remains read-only until you approve the plan. |
| Goals | Use `/goal <text>` to let the agent work toward a goal for up to 20 rounds. Pause, edit, or clear it from the goal bar. |
| Scheduled prompts | Ask the agent or use **Automation tasks**. Scheduled runs occur only while DeepGo is open. |
| Conversation tools | Use `/compact` or `/save` to summarize or save a conversation as Markdown; use the branch button beneath a reply to fork a session. |

The available agent tools include `bash`, `job_output`, `job_kill`, `read`,
`write`, `edit`, `glob`, `grep`, `web_fetch`, and `todo_write`. File search
respects `.gitignore`, and neighboring `read`, `glob`, and `grep` calls can run
in parallel.

MCP servers are programs that run with your permissions. Add only servers you
trust. Calls require approval unless the session uses Full Access. Settings,
including secrets and sign-in tokens, are stored unencrypted in `~/.deepgo`.

## Current limitations

The interface includes controls that are not yet backed by DeepGo, including
plugins, feedback, and remote connections. These controls may do nothing or report that they are not supported yet.
The [roadmap](docs/roadmap.md) tracks implemented features and known gaps.

The agent can create simple Word, Excel, and PowerPoint files and present them
as cards under its reply. Opening a card uses the default program for document
and image types; for anything else, DeepGo only shows the containing folder.

Settings are saved in `~/.deepgo/settings.json`. Providers added on the
**Models** settings page work alongside those added in **APIs & MCP**; the
protocol must be OpenAI Chat Completions, OpenAI Responses, or Anthropic
Messages (Google's catalog address is reached through its OpenAI-compatible
route), and each provider needs at least one model. Settings that configure
DeepSeek services DeepGo does not have are saved but have no effect.

## Security

- On Linux, if `bubblewrap` is installed, shell commands run with a read-only
  filesystem outside the workspace. Network access is **not** restricted.
- Without `bubblewrap`—including on macOS and Windows—shell commands require
  approval unless the session is configured for Full Access.
- `write` and `edit` are limited to the workspace unless Full Access is
  enabled; this includes symlinks.
- `web_fetch` requires approval for each request unless Full Access is enabled.
  It refuses private and loopback addresses. When using an HTTP proxy, the
  address check occurs before the request, not against the proxy's connection.
- Background jobs continue until they finish, are stopped, or DeepGo exits.
- `read`, `glob`, `grep`, and sandboxed commands can read files outside the
  workspace. Any content they read may be sent to the model.
- File tools refuse access to the state directory, and key- or token-like
  variables are removed from the shell environment. An approved command
  running without a sandbox can still access files available to your account.
- The server listens only on loopback and validates the token, `Host`, and
  `Origin`.

## Development

Run the test suite with the race detector:

```sh
go test -race ./...
```

Additional development commands:

```sh
go run ./tools/snapshot -url '<tokenised URL of a running dsh web>' -packages <node_modules>
go run ./tools/brand
```

After running the branding tool, reapply the DeepGo name and logo as needed.
Tests use a fake model endpoint. This version has not been tested against the
real DeepSeek API.

## Contributing

Issues and pull requests are welcome, especially for items listed in the
[roadmap](docs/roadmap.md). Please include clear reproduction steps for bug
reports and relevant test coverage with code changes.

## Credits and attribution

DeepGo is an independent Go reimplementation of the backend for
[DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness), whose
web interface is used here under the MIT license. The gopher in the DeepGo
logo is adapted from the Go gopher by Renee French, licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

Much of the Go backend was written with Claude.

DeepGo is not affiliated with or endorsed by DeepSeek or the Go project.
See [NOTICE.md](NOTICE.md) and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)
for attribution and dependency notices.
