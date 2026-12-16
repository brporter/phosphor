# Contributor instructions

## Pull requests and publication

Start from current main on a feature branch. Every change requires a PR.
Use the requesting human’s name and GitHub account in the body, for example
`Responsible: Bryan Porter (@brporter)`. The named person owns the decisions,
review and impact of the change. The PR description may explain which AI
tools were used and how. Reserve authorship, signatures and sign-off for
people. Keep tool names out of the title and commit attribution.

PRs must build the container, pass all unit tests and cover 100% of executable
production lines. Add tests for missed paths. Never lower a threshold or
exclude handwritten code to make CI pass. Wait for **Verify** before merging.
Closing an unmerged PR does not publish anything.

After a verified PR merges into main, CI publishes `ghcr.io/brporter/phosphor-relay` with the merge SHA and `latest` tags. Use the digest in the workflow summary for a reproducible release.
