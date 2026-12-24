"""Step summary writer (GitHub Actions conventions)."""

import os


class Summary:
    """Accumulates summary lines, prints them, and appends them to the step summary.

    Lines are appended to $GITHUB_STEP_SUMMARY when it is set (in GitHub
    Actions); they are always printed to stdout so they show up in the logs.
    """

    def __init__(self, path: str | None = None) -> None:
        self._path = path or os.environ.get("GITHUB_STEP_SUMMARY")
        self.lines: list[str] = []

    def add(self, text: str) -> None:
        """Append a line to the summary."""
        self.lines.append(text)
        print(text)
        if self._path:
            with open(self._path, "a", encoding="utf-8") as summary_file:
                summary_file.write(f"{text}\n")
