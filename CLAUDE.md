# Notes for Claude

- tribrach-data is the data pack for Tribrach (github.com/tribrach-dev/tribrach):
  store adapters, operation replay against real stores, and data contracts.
  It is an independent open-source project and must never depend on, name, or
  contain code, data or models from any application (including the
  maintainers' own apps). Requirements from apps arrive in words only.
- It reads only the core formats (tables, manifest, vectors) and passes the
  core conformance suite in tribrach/tests/conformance. It never defines
  formats or rules of its own; format changes go to core first. An adapter
  only translates between a store and the core formats; it makes no decisions.
- Diagnostics use the TRD prefix and name the Lean definition, the reason and
  the fix command.
- Sign off every commit (DCO, no CLA). Agents never sign off as themselves;
  they add Co-Authored-By, and the person who asked for the change signs off.
- CI may only use GitHub-made or verified-creator actions (org policy).
  Databases run as job service containers, not through third-party actions.
