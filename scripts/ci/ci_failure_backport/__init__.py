"""CI-failure backporter: auto-label merged CI-failure fixes for backporting.

Shared constants. Kept free of imports so any module can depend on them
without creating import cycles.
"""

# Jira label that marks an issue as a CI failure.
CI_FAILURE_LABEL = "CI_Failure"

# GitHub label put on BACKPORT PRs of CI failures, so they can be filtered
# apart from regular (manual) backports.
MARKER_LABEL = "ci-failure-backport"

# Jira label marking that the manual-backport request for a fork PR was
# already posted on the issue.
FORK_COMMENTED_LABEL = "CI_Backport_Manual_Requested"
