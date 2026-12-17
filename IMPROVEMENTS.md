# RollHook — Open Backlog

Only what is still open. A finished item leaves this file with its change.

## Test gaps

| Gap                                                                      | Where                             |
| ------------------------------------------------------------------------ | --------------------------------- |
| `Validate` image mismatch: the check is gone, no test covers its absence | `internal/jobs/steps/validate.go` |
| E2E: the same image deployed twice concurrently                          | `e2e/tests/`                      |
| E2E: concurrent SSE log streams                                          | `e2e/tests/`                      |
| E2E: re-deploy to the same version                                       | `e2e/tests/`                      |
