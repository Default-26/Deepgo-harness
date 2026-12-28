# Attribution and notices

DeepGo is an independent Go reimplementation of the backend for
[DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness)
(MIT; Copyright (c) 2026 DeepSeek).

## Upstream materials

- `web/` contains the web interface from `@deepseek-ai/dsh@0.4.0-alpha.1`.
  It was copied by `tools/snapshot`, with source-map comments removed, then
  rebranded using `tools/brand` (previously `tools/compress`). Third-party
  bundled libraries are listed in
  [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
- `internal/server/fixtures/` contains static replies recorded from the same
  release, including settings schemas, model catalogs, and provider lists.

## Logo

The DeepGo logo includes an adapted drawing of the Go gopher, designed by
[Renee French](https://reneefrench.blogspot.com/) and licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

## Trademarks and affiliation

“DeepSeek” is a trademark of its owner and is used only to identify the model
provider and upstream project. DeepGo is not affiliated with or endorsed by
DeepSeek or the Go project.
