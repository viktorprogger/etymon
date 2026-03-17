## Code analysis changes

Every time something in code analysis changes (anything that makes a collected project index fully or partly outdated) you MUST update the `IndexFormatVersion`.

## Testing rules


- Always run tests after you finished edits batch.
- Tests should always be green.
- Always test all available edge cases with all posisitve and negative scenarios.
- When you find a bug (or a bug was reported), first reproduce it with a test. Then fix the bug.
In case you find more causes for the bug during project analysis, create more tests.