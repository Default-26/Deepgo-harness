# Attribution

DeepGo is an independent reimplementation, in Go, of the back end of
[DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness)
(MIT, Copyright (c) 2026 DeepSeek).

- `web/` is the web UI of `@deepseek-ai/dsh@0.4.0-alpha.1`, copied by
  `tools/snapshot` (source map comments removed) and then renamed and
  re-logoed by `tools/brand (then tools/compress)`. Its bundled third-party
  libraries are listed in `THIRD_PARTY_NOTICES.md`.
- `internal/server/fixtures/` holds static replies recorded from the same
  release (settings schema, model catalog, provider lists).

The DeepGo logo includes the Go gopher, designed by
[Renee French](https://reneefrench.blogspot.com/) and licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/); this is an adapted
drawing.

"DeepSeek" is a trademark of its owner and is used here only to name the model
provider and the upstream project. DeepGo is not affiliated with or endorsed by
DeepSeek or the Go project.
