# Testkit

The framework testkit holds only generic test infrastructure.

## Owns

- a real Redis or Valkey server started on first use, with a key namespace per test, plus a server of its own that a test can restart, pause or disconnect, and a client that loses replies (`pkg/testkit/redistest`)
- a real S3 store started on first use, with a key prefix per test, plus a store of its own that a test can pause or stop (`s3/s3test`)

## Does Not Own

- product fixture repositories
- seeded domain objects
- organization/user/API-key scenario builders
- generated client route calls
- product-specific WireMock stubs

Those stay in `anchor` and `echopoint` test packages so product behavior remains explicit.
