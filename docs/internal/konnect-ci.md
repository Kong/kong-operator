# Konnect-dependent CI

Konnect-dependent tests are gated by the repository variable
`KONNECT_TESTS_ENABLED`.

- unset or `false`: Konnect-dependent CI does not run.
- `true`: Konnect-dependent CI runs as before.

This switch exists so an outage of the Konnect environment does not block PRs.

## What the switch disables

- the `konnect` suite in integration tests;
- the Konnect golden-output test in Kong integration tests;
- hybrid Gateway tests in E2E;
- the `konnect`, `konnect-private`, `hybridgateway`, `aigateway`, and
  `eventgateway` Chainsaw suites, the `eventgateway-cross-namespace-konnect`
  entry, and the Konnect-only tests inside the `gateway` and
  `conversion-webhook` suites;
- the hybrid legs in conformance tests;
- the hourly Konnect cleanup workflow.

Envtest and CRD validation tests with `konnect` in their names use mocks and
stay enabled, as do all on-prem tests.

## Not covered

The release workflow, the manual conformance-report workflow, and the
Falco-analyzed E2E workflow still use the real Konnect environment. They are
not part of PR checks and are left unchanged.

## Re-enabling

Set the repository variable `KONNECT_TESTS_ENABLED=true` under
Settings -> Secrets and variables -> Actions -> Variables. No code change is
needed. Re-run the affected workflows.
