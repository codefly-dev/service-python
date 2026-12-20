# service-python agent instructions

## Upstream first

Reuse public backend APIs, generated clients, module UI kits and host primitives.
Fix shared gaps in the lowest layer that owns the behavior. Test there and
verify through a consumer. Keep domain policy local and explain any duplication.
Module playgrounds compose real services through Codefly and reuse
`PlaygroundShell` and `PlaygroundPanelHeader` from `@codefly-dev/ui/playground`.
Verify the signed-in edge flow and label simulations separately.
