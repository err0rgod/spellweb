# Contributing to spellweb

Thanks for helping improve spellweb. Bug reports, documentation fixes, and
focused pull requests are welcome. By participating, you agree to follow the
[Code of Conduct](CODE_OF_CONDUCT.md). For support channels, see
[SUPPORT.md](SUPPORT.md).

## Ground rules

- This project uses plain ASCII only. Do not use emojis or em dashes in code,
  comments, documentation, commit messages, or issues.
- Never commit secrets, real `.env` files, provider API keys, or admin tokens.
- Keep changes small and focused. Read `AGENTS.md` and `docs/design.md` before
  changing server behavior, security controls, or the HTTP contract.
- The `spell` CLI is the single source of truth for spellbook data. spellweb
  must not re-implement search, completion, or cast validation.

## Development

You need Go (see `go.mod`) and, for end-to-end checks, the `spell` CLI on your
`PATH`.

```
gofmt -w .
go test ./...
go vet ./...
```

Run `gofmt -l .` and make sure it prints nothing. Add or update tests for
behavior changes, especially configuration parsing, auth, quotas, provider
handling, and audit logging. Document new environment variables in
`.env.example`, `deploy/spellweb.env.example`, `docs/design.md`, and
`docs/deploy.md`.

## Pull requests

1. Create a feature branch and make commits with clear, descriptive messages.
2. Keep each commit focused on one change and include tests and docs together.
3. Confirm `gofmt -l .` is clean and `go test ./...` passes before opening the
   pull request.
4. Fill in the pull request template and describe how the change was tested.
5. Pull requests are merged into `master` after review.

## Security

Do not report vulnerabilities in public issues or pull requests. Follow
`SECURITY.md` and use GitHub Security Advisories instead.
