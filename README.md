<p align="center"><img src="brand/logo.png" width="320" alt="DeepGo logo"></p>

# DeepGo

DeepGo is a fork of [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) with the back end rewritten in Go. The original TypeScript source is in this repository's history. Not affiliated with or endorsed by DeepSeek.


The DeepSeek Harness web UI on a small Go back end: one binary, no Node.js, no
third-party Go modules.

> Early version (v0.1). Not affiliated with DeepSeek. See [NOTICE.md](NOTICE.md).

## Run

```sh
go build -o deepgo .
cd /path/to/your/project
export DEEPSEEK_API_KEY=sk-...    # or enter it in Settings → Models
/path/to/deepgo
```

The browser opens on a tokenised `127.0.0.1` URL. Flags: `-port`, `-data`
(default `~/.deepgo`), `-workspace`, `-model`, `-max-steps`, `-no-open`.
`DEEPSEEK_BASE_URL` points at another Messages-compatible endpoint.

## What works

- Chat with streaming text and reasoning
- Tools: `bash`, `read`, `write`, `edit`, `glob`, `grep`
- Allow / Reject prompts, and the three permission presets
- Workspaces, folder picker, sessions saved as JSONL, Trajectory view
- Stop button, step limit, model and effort selection, API key from the UI

## What does not work yet

The UI is the full original one, so it shows controls that DeepGo does not back:
plugins, automation tasks, subagents, skills, web search and fetch, MCP,
terminal panel, attachments and images, context compaction, session fork,
export, feedback, remote connection, and changing settings other than the API
key. Using them does nothing or returns "not supported by DeepGo yet".

## Safety

- With [bubblewrap](https://github.com/containers/bubblewrap) installed (Linux),
  shell commands run with a read-only file system outside the workspace. Network
  access is **not** restricted.
- Without it (including macOS and Windows) every shell command asks for
  approval unless the session is set to Full Access.
- `write` and `edit` are limited to the workspace, symlinks included.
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
