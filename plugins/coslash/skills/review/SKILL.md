---
name: review
description: Use when a user wants Claude Code, Codex, OpenCode, Cursor CLI, Pi, or Grok to review a local coSlash session.
---

# coSlash review

Resolve the session's selector as the `sessions` skill describes. If the user did not name a reviewer, ask which one; do not choose one yourself. Antigravity (`agy`) sessions can be reviewed, but `agy` is not a `--with` reviewer. Then run `coslash review <agent>:<session> --with claude|codex|opencode|cursor|pi|grok`.

Check progress with `coslash review status <agent>:<session> --json`. While `status` is `pending`, retry at reasonable intervals if the user wants the outcome. Report `result` when it is `completed` or `error` when it is `failed`. The app must keep running until the review ends. A restart loses the status, so `review not found` does not prove the review failed.

If the app is not running, ask the user to start coSlash. In Codex, retry with escalated execution first if the error mentions the app or `operation not permitted`. Return stdout unchanged; on failure, return stderr and the exit status. Do not build the review prompt or launch the reviewer yourself.
