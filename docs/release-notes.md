# Release notes

## Updates since v0.2.0

DeepGo has expanded its agent, integration, and desktop capabilities while
keeping its lightweight, single-binary design.

### Agent experience

- Added MCP servers over stdio and HTTP, skills, and foreground or background
  subagents.
- Added user questions, image and text attachments, and web search.
- Added reading of PDF, Word, Excel, and PowerPoint files, and WebP images.
- Added language server and git worktree tools.
- Added OAuth sign-in for HTTP MCP servers and messages to background subagents.
- Settings are now saved, including providers added on the Models page, the
  default permission mode, and shell, agent, and system prompt options.
- Added Agent Teams: a shared task board with owners and dependencies, and
  messages between the main agent and its helpers.
- Added the Subagents panel: each helper is kept as a read-only conversation
  that can be opened and stopped.
- Added `write_document` for Word, Excel, and PowerPoint files (text, tables,
  and slides; no pictures or custom styling), and `present`, which shows
  finished files as cards in the chat.
- Added `/plan`, `/goal`, `/save`, session forking, scheduled prompts, and
  interactive shell jobs.
- Added a terminal panel, including ConPTY support on Windows.
- Added an Automation tasks page with daily, weekly, monthly, cron, and custom
  schedules.
- Added controls to pause, resume, edit, and clear the active goal.

### Platform and runtime

- Distributed as one binary for Linux, macOS, and Windows on amd64 and arm64.
- Added a borderless Windows application window backed by WebView2.
- Runs without Node.js and has an installed size of approximately 20 MB.

### Reliability and tools

- Added automatic retries for transient errors.
- Added automatic conversation compaction.
- Includes `bash` with background jobs, `read`, `write`, `edit`, `glob`,
  `grep`, `web_fetch`, and `todo_write`.

## Compatibility note

DeepGo remains an early-stage project. It has been tested with mock model APIs,
not with production provider services. Some controls in the inherited web
interface are not yet supported; see the [README](../README.md) and
[roadmap](roadmap.md) for details.

DeepGo is not affiliated with or endorsed by DeepSeek.
