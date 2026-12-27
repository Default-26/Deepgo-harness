DeepGo: the DeepSeek Harness web UI on a small Go back end.

New since v0.1.0:

- MCP servers (stdio and HTTP), skills, subagents and `/compact`
- Use your own model API with the APIs button: OpenAI chat completions, OpenAI
  Responses or Anthropic Messages, with custom headers
- Non-streaming services, models without tool support and Gemini tool calls
  are handled

- One binary for Linux, macOS and Windows (amd64 and arm64)
- Windows: a borderless app window (WebView2)
- No Node.js; about 20 MB
- Tools: `bash` (with background jobs), `read`, `write`, `edit`, `glob`, `grep`, `web_fetch`, `todo_write`
- Automatic retries and conversation compaction

This is an early version. It has only been tested against mock APIs, not against
any real service, and several controls in the UI are not backed yet. See the
README for the full list.

Not affiliated with or endorsed by DeepSeek.
