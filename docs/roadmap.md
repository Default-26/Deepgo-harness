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
| Subagents, waiting for the result | |

## Next

| # | Feature | Upstream tools | Note |
|---|---|---|---|
| 1 | Questions to the user | `ask_user_question` | UI card exists |
| 2 | Images and attachments | `read_image` | |
| 3 | Web search | `web_search` | needs a search service; an MCP server works today |
| 4 | Plan mode, goals | `create_goal`, `update_goal`, `get_goal` | |
| 5 | Session fork, export, search | `session_search`, `session_trace` | |
| 6 | Settings pages | | |
| 7 | Background subagents and agent teams | `list_agents`, `wait_agent`, `send_message`, `team_task_*` | |
| 8 | Scheduled tasks | `schedule_*` | |
| 9 | Terminal panel, persistent terminals | `terminal_*` | |
| 10 | Worktrees, language servers | `enter_worktree`, `lsp` | |
| 11 | Office documents, deliverables | `document_*`, `present` | |
| 12 | MCP resources and OAuth | `*_mcp_resource*` | |

## Larger or unlikely

- **Plugins** (Cordis): they are JavaScript and run inside the Node.js host, so a
  Go back end cannot load them. MCP and skills cover much of the same ground.
- **Computer use and browser use**: possible today through MCP servers.
- **Chat connectors** (Lark, QQ, Telegram), remote access, live share, voice,
  DeepSeek account features: depend on outside services.
