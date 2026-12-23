# spellweb

The hosted companion server for the [spell](https://github.com/err0rgod/spell)
CLI: a web app for browsing the spellbook, a cast proxy that keeps the LLM
provider key on the server, and the security layer (tokens, quotas, rate
limits, audit log).

`spellweb` treats the `spell` binary as the single source of truth for
spellbook data: search, completion, tool browsing, and cast all come from the
CLI's JSON output. Provider credentials never leave the server.

See [docs/design.md](docs/design.md) for the architecture, the HTTP contract,
the required `spell` JSON surface, and the security requirements.

## Quick start

```
export TOKENHARBOR_API_KEY=...
export SPELLWEB_ADMIN_TOKEN=$(openssl rand -hex 24)
go run ./cmd/spellweb
```

## Status

Live at https://spell.nirbhay.me. The HTTP contract is frozen in
`docs/design.md`; the server, web UI, deployment assets, and the PowerShell
predictive completion support are implemented and released.
