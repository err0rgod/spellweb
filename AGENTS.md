# spellweb engineering rules

1. No emojis and no em dashes anywhere: code, comments, documentation, CLI
   output, templates, and commits. Plain ASCII punctuation.
2. Production-level code: handle errors, validate every request field, use
   context timeouts on every network call and child process, bound body and
   response sizes, never panic on user input, keep paths cross-platform.
3. Document exported identifiers and packages.
4. Commit after every substantial unit with a clear message, on a feature
   branch; merge to master through a pull request.
5. Independent work goes to subagents with non-overlapping file ownership (see
   the ownership table in docs/design.md).
6. Secrets never appear in logs, errors, fixtures, or commits. Provider keys
   and tokens are compared in constant time and stored hashed.
7. The `spell` CLI is the only source of spellbook data. The server must not
   re-implement search, completion, or cast validation.
