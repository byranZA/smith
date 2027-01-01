# Validating individual VPS providers

Operators who want to use a new VPS provider can try it with their own provider adapter. Smith leaves that trial to the operator unless there is concrete demand for a worked example or a specific limitation to investigate.

## Why this is out of scope

[ADR-0007](../docs/adr/0007-the-provider-adapter-is-data.md) puts the provider's commands and JSON field extractors in configuration. The [example adapters](../docs/examples/adapters/) show how to describe a provider without changing smith.

Creating a box answers only part of the compatibility question. For exe.dev, a successful create would still leave open whether the operator can reconnect as the smith user after SSH hardening and how the VM handles swap. A trial against one VM would describe that setup alone.

A useful reason to revisit this decision would be an adapter that can create a box but cannot express the SSH destination the provider requires. The adapter and the failing command would give us a concrete case to investigate.

## Prior requests

- [#309](https://github.com/byranZA/smith/issues/309) asked for an exe.dev trial and a worked adapter or a list of blockers.
