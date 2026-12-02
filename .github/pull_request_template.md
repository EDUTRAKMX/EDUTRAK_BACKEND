<!-- Title in English, Conventional Commits: type(scope): imperative description -->

## Summary
<!-- What changes and why, in 2-4 lines. -->

## Type of change
- [ ] feat (new capability)
- [ ] fix (bug fix)
- [ ] docs
- [ ] test
- [ ] refactor / chore / ci

## Motivation and related requirements
<!-- Requirement, rubric row, issue or Jira ticket (write "none" if there is no ticket; do not invent one). -->
- Requirement / ticket:

## API impact
- [ ] No API change
- [ ] `api/openapi.yaml` updated in this PR (the contract test fails otherwise)
- [ ] Breaking change for the frontend (describe):

## Database impact
- [ ] No schema change
- [ ] New forward-only migration `migrations/00NN_*.sql` (historical migrations are never edited)
- Backfill / lock considerations:

## Security impact
- [ ] No security-relevant change
- [ ] Touches authentication, sessions, MFA, recovery, authorization or input validation (describe controls and tests)
- [ ] No secret, token, personal data or real account in code, logs, fixtures or screenshots
- New environment variables / secrets (names only, never values):

## Tests
**Run** (commands and results):
- [ ] `gofmt -l .` clean
- [ ] `go vet ./...`
- [ ] `go test ./...` (with `TEST_DATABASE_URL` when PostgreSQL is involved)

**Not run, and why:**

## Compatibility, risks and rollback
- Compatibility with the deployed frontend/backend versions:
- Risks:
- Rollback (consider migrations: they are forward-only; describe the data-safe path):

## Review checklist
- [ ] The PR is focused and the title follows Conventional Commits
- [ ] CI is green on the final commit
- [ ] At least one approval from a team member other than the author
- [ ] All review conversations are resolved
- [ ] Docs / README / CHANGELOG updated when behaviour changed
- [ ] Merge with **Squash and merge**
