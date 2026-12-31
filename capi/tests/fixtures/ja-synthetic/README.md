# ja-synthetic C/C++ ABI fixture

This directory is generated test data, not a language-quality sample. It
contains only three synthetic Japanese tokens:

- `にほんご → 日本語` (cost 10)
- `ほん → 本` (cost 1)
- `がっこう → 学校` (cost 2)

The connection matrix is a 2x2 fixture with cost 1 in every cell. Expected
behaviour includes:

- `nihongo` previews as `にほんご`, with `日本語` as the first candidate;
- `Space` then `Enter` commits `日本語`;
- `hon` whitespace then Enter commits `本` (or `hon` → Space → select page 0).

The files are written by the repository's deterministic fixture generator:

```text
go run ./tools/ja-fixture -out capi/tests/fixtures/ja-synthetic
```

Rebuilding must produce byte-identical files. These files intentionally carry
`License: test-only` in the manifest; they are not the public azooKey data
pack and must not be shipped as user dictionary data.
