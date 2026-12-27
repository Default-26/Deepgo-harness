# Roadmap

What DeepSeek Harness has, and where DeepGo stands. Taken from the upstream
source (its packages and tool registrations).

## Done

| Feature | Upstream tools |
|---|---|
| Shell, background jobs | `bash`, `job_output`, `job_kill` |
| Files and search | `read`, `write`, `edit`, `glob`, `grep` |
| Web pages | `web_fetch` |
| Task list | `todo_write` |
| Permission presets and approvals | |
| Sessions, workspaces, trajectory | |
| Automatic and manual compaction (`/compact`) | |
| Project notes (`AGENTS.md`, `CLAUDE.md`) | |
| Model APIs (more formats than the official build offers in its UI) | |
| MCP tools (stdio and HTTP) | |
| Skills | `skill` |
| Subagents, foreground and background | `subagent`, `agent_output`, `agent_stop` |
| Questions to the user | `ask_user_question` |
| Images and text attachments | `read` on an image |
| Web search (Tavily, Brave, SearXNG) | `web_search` |
| Plan mode | `exit_plan_mode` |
| Goals | `create_goal`, `get_goal`, `update_goal` |
| Interactive shells (pipes, no full terminal) | `job_input` |
| Scheduled prompts, while the app is open | `schedule_*` |
| Session fork, export, search | `session_search` |
| MCP resources | `list_mcp_resources`, `read_mcp_resource` |

## Next

| # | Feature | Note |
|---|---|---|
| 1 | Settings pages of the UI | settings are in the APIs & MCP panel today |
| 2 | Terminal panel | needs a pseudo-terminal, ConPTY on Windows |
| 3 | Automation tasks page, subagent panel, goal banner | the features work; these views are not backed |
| 4 | Agent teams and messages between agents | |
| 5 | Worktree and language server tools | the shell can run `git worktree` |
| 6 | Office documents, `present` | |
| 7 | MCP OAuth, PDF and binary attachments, WebP images | |

## Larger or unlikely

- **Plugins** (Cordis): they are JavaScript and run inside the Node.js host, so a
  Go back end cannot load them. MCP and skills cover much of the same ground.
- **Computer use and browser use**: possible today through MCP servers.
- **Chat connectors** (Lark, QQ, Telegram), remote access, live share, voice,
  DeepSeek account features: depend on outside services.
