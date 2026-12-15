## Summary

<!-- What does this change and why? Link the issue or PRD section. -->

## Tests run

<!-- Commands and results, e.g. `make check`. Say what you could not test. -->

## Migration impact

<!-- New files in internal/store/migrations? Effect on existing databases? "None" is fine. -->

## Rollback

<!-- How to undo this safely once it is deployed. Note any migration that cannot be reversed. -->

## Manual steps

<!-- Anything a person must do: new environment variables, connector changes, deploy steps. "None" is fine. -->

## Checklist

- [ ] `make check` passes (go vet, go test, go build)
- [ ] New behaviour has tests
- [ ] No secrets, tokens, `.env` files, host names or personal data in the diff
- [ ] Docs updated where behaviour changed (README, docs/, PRD notes)
- [ ] One concern per PR, on a branch, not pushed to `main`
