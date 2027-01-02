"""The hand-written if-rules (CONTROLLER=rules)."""


def rule(m, t):
    """The hand-written rules. t holds three thresholds."""
    if m["waiting"] < t["waiting"]:
        return "none"
    if m["new_sessions_per_s"] < t["new_sessions_per_s"]:
        return "farm"
    return "mint" if m["cookieless_share"] >= t["cookieless_share"] else "walk"
