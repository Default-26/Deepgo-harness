# Roadmap

This page summarizes how DeepGo compares with the upstream DeepSeek Harness
feature set. It is a snapshot of current implementation status, not a release
schedule.

## Implemented

| Area | Available features |
|---|---|
| Agent tools | Shell commands and background jobs; file read/write/edit; glob and grep search; web fetch; task lists |
| Models and integrations | OpenAI Chat Completions, OpenAI Responses, and Anthropic Messages APIs; MCP servers over stdio and HTTP, including OAuth sign-in; skills |
| Sessions and workspaces | Workspaces, saved sessions, trajectory view, and session fork, export, and search |
| Agent interaction | Streaming chat, reasoning, approval prompts, permission presets, questions, plan mode, and goals |
| Context handling | Manual `/compact` and automatic summarization near 80% of the context window |
| Delegation | Foreground and background subagents, with messages to running ones |
| Attachments and search | Image, text, PDF, and Office (read-only) attachments; web search through Tavily, Brave, or SearXNG |
| Terminal access | Terminal panel and interactive shell jobs |
| Scheduling | Scheduled prompts while DeepGo is open |
| MCP resources | List and read MCP resources |
| Code tools | Language server queries and git worktrees |

## Planned

The following gaps are known; their order does not indicate a delivery date:

1. Dedicated settings pages (currently, provider and MCP settings are in
   **APIs & MCP**).
2. A subagent panel for viewing and managing subagent activity.
3. Agent teams and direct messaging between agents.
4. Writing Office documents, and `present`.

## Out of scope or dependent on external services

- **Plugins (Cordis):** plugins run inside a Node.js host, which the Go backend
  does not provide. MCP servers and skills cover some related use cases.
- **Computer and browser use:** these capabilities may be available through
  separately configured MCP servers.
- **Chat connectors, remote access, live sharing, voice, and DeepSeek account
  features:** these depend on external services or infrastructure.

See the [README](../README.md) for setup instructions, security details, and
the current list of UI controls that are not yet supported.
